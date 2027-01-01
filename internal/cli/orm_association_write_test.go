package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/project"
)

func TestRunORMImportedModelDefaultsAcrossBackends(t *testing.T) {
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			requireORMApplicationRuntime(t, mode, "sqlite")
			config := ormAssociationWriteProject(t, mode, `import awards/badge
import { DbResult } from trb/orm

def exercise(): DbResult<Integer>
	badge := try Badge.where(id: 11).preload(:member).first()
	if badge == nil
		return DbResult<Integer>::Ok(0)
	end
	member := try badge.member
	mentor := try member.mentor
	if mentor == nil
		return DbResult<Integer>::Ok(0)
	end
	badges := try mentor.badges
	return DbResult<Integer>::Ok(badges[0].id)
end

def main()
	case exercise()
	when DbResult::Ok(value)
		puts(value)
	when DbResult::Err(error)
		puts(error.message)
	end
end
`)
			writeTRBModeFile(t, filepath.Join(config.SourcePath(), "awards/badge.trb"), `import people/member as Owner
import { Model, belongs_to } from trb/orm

class Badge < Model
	belongs_to(Owner)
end
`)
			writeTRBModeFile(t, filepath.Join(config.SourcePath(), "people/member.trb"), `import awards/badge as Award
import { Model, belongs_to, has_many } from trb/orm

class Member < Model
	has_many(Award)
	belongs_to(Member, name: :mentor, foreign_key: :mentor_id)
end
`)
			var stdout, stderr bytes.Buffer
			command := &CLI{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}
			if status := command.Run([]string{"run", "--config", config.Path}); status != 0 || stdout.String() != "10\n" {
				t.Fatalf("run status=%d stdout=%s stderr=%s", status, stdout.String(), stderr.String())
			}
		})
	}
}

// Every target must agree on absent association keys and on the rows that a
// relation write may touch.
func TestRunORMNullableAssociationsAndRelationWritesAcrossBackends(t *testing.T) {
	for _, mode := range []string{"go", "ruby", "typescript"} {
		mode := mode
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			requireORMApplicationRuntime(t, mode, "sqlite")
			config := ormAssociationWriteProject(t, mode, ormAssociationWriteSource)
			var stdout, stderr bytes.Buffer
			command := &CLI{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}
			if status := command.Run([]string{"run", "--config", config.Path}); status != 0 {
				t.Fatalf("run status=%d stderr=%s", status, stderr.String())
			}
			if stdout.String() != ormAssociationWriteOutput {
				t.Fatalf("unexpected %s output\nwant:\n%s\ngot:\n%s\nstderr:\n%s", mode, ormAssociationWriteOutput, stdout.String(), stderr.String())
			}
		})
	}
}

// A discarded modifier would silently select more rows than the caller wrote.
func TestRunORMOrRejectsModifiedQueriesAcrossBackends(t *testing.T) {
	for _, mode := range []string{"go", "ruby", "typescript"} {
		mode := mode
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			requireORMApplicationRuntime(t, mode, "sqlite")
			config := ormAssociationWriteProject(t, mode, ormModifiedOrSource)
			var stdout, stderr bytes.Buffer
			command := &CLI{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}
			status := command.Run([]string{"run", "--config", config.Path})
			if status == 0 || !strings.Contains(stderr.String(), "ORM or requires unmodified predicate queries") {
				t.Fatalf("status=%d stdout=%s stderr=%s", status, stdout.String(), stderr.String())
			}
			database, err := sql.Open("sqlite", filepath.Join(config.Root, "application.sqlite3"))
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			var count int
			if err := database.QueryRow("SELECT COUNT(*) FROM members").Scan(&count); err != nil || count != 4 {
				t.Fatalf("members=%d error=%v", count, err)
			}
		})
	}
}

// A join or existence check reads only conditions from its target query.
func TestRunORMAssociationTargetsRejectModifiedQueriesAcrossBackends(t *testing.T) {
	for _, mode := range []string{"go", "ruby", "typescript"} {
		for _, query := range []string{
			"Team.join(:widened, Member.limit(0))",
			"Team.join(:members, Member.order(id: :desc))",
			"Team.where_exists(:widened, Member.distinct())",
		} {
			t.Run(mode+" "+query, func(t *testing.T) {
				t.Parallel()
				requireORMApplicationRuntime(t, mode, "sqlite")
				source := ormAssociationWriteModels + "\ndef main()\n\tcount := " + query + ".count() catch |error|\n\t\tputs(error.message)\n\t\treturn\n\tend\n\tputs(\"counted \" + count.to_s())\nend\n"
				config := ormAssociationWriteProject(t, mode, source)
				var stdout, stderr bytes.Buffer
				command := &CLI{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}
				command.Run([]string{"run", "--config", config.Path})
				output := stdout.String() + stderr.String()
				if strings.Contains(output, "counted") || !strings.Contains(output, "ORM association predicate query accepts only where, not, and or") {
					t.Fatalf("%s accepted a modified target query: %s", mode, output)
				}
			})
		}
	}
}

func TestReplORMNullableAssociationsDoNotMatchNullKeys(t *testing.T) {
	config := ormAssociationWriteProject(t, "go", ormAssociationWriteModels)
	input := `empty := Team.find(3) catch |error|; puts(error.message); nil; end
empty.members
empty.members_query().count()
empty.badges
empty.widened
empty.destroy()
Member.where(team_code: nil).count()
first := Team.find(1) catch |error|; puts(error.message); nil; end
first.widened_query().count()
first.chosen_badges
Team.join(:widened, Member.where(id: 999)).count()
Team.join(:widened, Member.where(id: 2)).count()
Team.where_exists(:widened, Member.where(id: 999)).count()
Team.join(:chosen_badges, Badge.where(id: 11)).count()
:quit
`
	var stdout, stderr bytes.Buffer
	command := &CLI{Stdin: strings.NewReader(input), Stdout: &stdout, Stderr: &stderr}
	if status := command.Run([]string{"repl", "--config", config.Path}); status != 0 {
		t.Fatalf("repl status=%d stderr=%s", status, stderr.String())
	}
	want := `#<Team code: nil, id: 3> : Team?
DbResult::Ok(value: []) : DbResult<Array<Member>>
DbResult::Ok(value: 0) : DbResult<Integer>
DbResult::Ok(value: []) : DbResult<Array<Badge>>
DbResult::Ok(value: []) : DbResult<Array<Member>>
DbResult::Ok(value: true) : DbResult<Boolean>
DbResult::Ok(value: 2) : DbResult<Integer>
#<Team code: "x", id: 1> : Team?
DbResult::Ok(value: 2) : DbResult<Integer>
DbResult::Ok(value: [#<Badge id: 10, member_id: 1>]) : DbResult<Array<Badge>>
DbResult::Ok(value: 0) : DbResult<Integer>
DbResult::Ok(value: 1) : DbResult<Integer>
DbResult::Ok(value: 0) : DbResult<Integer>
DbResult::Ok(value: 0) : DbResult<Integer>
`
	if stdout.String() != want || stderr.Len() != 0 {
		t.Fatalf("unexpected REPL output\nwant:\n%s\ngot:\n%s\nstderr:\n%s", want, stdout.String(), stderr.String())
	}
}

func ormAssociationWriteProject(t *testing.T, mode, source string) *project.Config {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "application.sqlite3")
	database, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, statement := range []string{
		"CREATE TABLE teams (id INTEGER PRIMARY KEY, code TEXT UNIQUE)",
		"CREATE TABLE members (id INTEGER PRIMARY KEY, team_code TEXT REFERENCES teams(code), mentor_id INTEGER REFERENCES members(id), active BOOLEAN NOT NULL)",
		"CREATE TABLE badges (id INTEGER PRIMARY KEY, member_id INTEGER NOT NULL REFERENCES members(id))",
		"CREATE TABLE clubs (id INTEGER PRIMARY KEY, code TEXT UNIQUE)",
		"CREATE TABLE players (id INTEGER PRIMARY KEY, club_code TEXT REFERENCES clubs(code))",
		"CREATE TABLE fans (id INTEGER PRIMARY KEY, club_code TEXT REFERENCES clubs(code))",
		"CREATE TABLE coaches (id INTEGER PRIMARY KEY, club_code TEXT REFERENCES clubs(code))",
		"CREATE TABLE notes (kind TEXT NOT NULL)",
		"INSERT INTO notes VALUES ('a'), ('a'), ('b')",
		"INSERT INTO clubs VALUES (1, 'a'), (2, NULL), (3, 'c')",
		"INSERT INTO players VALUES (1, 'a'), (2, NULL), (3, 'c')",
		"INSERT INTO fans VALUES (1, 'a'), (2, NULL)",
		"INSERT INTO coaches VALUES (1, NULL), (2, 'c')",
		"INSERT INTO teams VALUES (1, 'x'), (2, 'y'), (3, NULL)",
		"INSERT INTO members VALUES (1, 'x', NULL, 1), (2, 'x', 1, 1), (3, NULL, 2, 1), (4, NULL, NULL, 0)",
		"INSERT INTO badges VALUES (10, 1), (11, 2), (12, 4)",
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	config := project.New(root, mode)
	config.SourceDir = "src"
	config.OutDir = "build"
	if config.Go != nil {
		config.Go.Module = "example.com/type-rb/orm-association-writes"
	}
	if config.TypeScript != nil {
		config.TypeScript.Runtime = project.TypeScriptRuntimeBun
		config.TypeScript.PackageManager = "bun"
	}
	config.PackageOptions["trb/orm"] = json.RawMessage(fmt.Sprintf(`{"adapter":"sqlite","database":%q}`, path))
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(config.SourcePath(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.SourcePath(), "main.trb"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	return config
}

const ormAssociationWriteModels = `import { Database, DbError, DbErrorKind, DbResult, Model, belongs_to, has_many, has_one } from trb/orm

class Team < Model
	has_many(Member, foreign_key: :team_code, references: :code, dependent: :delete)
	has_one(Member, name: :captain, foreign_key: :team_code, references: :code) do |members|
		members.where(mentor_id: nil)
	end
	has_many(Member, name: :widened, foreign_key: :team_code, references: :code) do |members|
		members.where(active: true).or(Member.where(mentor_id: nil))
	end
	has_many(Badge, through: :members)
	has_many(Badge, name: :chosen_badges, through: :members, source: :badge) do |_badges|
		Badge.where(id: [10, 12])
	end
end

class Member < Model
	belongs_to(Team, foreign_key: :team_code, references: :code)
	belongs_to(Member, name: :mentor, foreign_key: :mentor_id, references: :id)
	has_one(Badge)
end

class Badge < Model
	belongs_to(Member)
	has_one(Team, through: :member)
end
`

const ormAssociationWriteSource = ormAssociationWriteModels + `
class Note < Model
end
class Club < Model
	has_many(Player, foreign_key: :club_code, references: :code, dependent: :nullify)
	has_many(Fan, foreign_key: :club_code, references: :code, dependent: :destroy) do |_fans|
		Fan.where("id", ">", 0)
	end
	has_many(Coach, foreign_key: :club_code, references: :code, dependent: :restrict)
end

class Player < Model
	belongs_to(Club, foreign_key: :club_code, references: :code)
end

class Fan < Model
	belongs_to(Club, foreign_key: :club_code, references: :code)
end

class Coach < Model
	belongs_to(Club, foreign_key: :club_code, references: :code)
end

def show(label: String, result: DbResult<String>)
	text := result catch |error|
		error.kind == DbErrorKind::InvalidData ? "invalid" : (error.kind == DbErrorKind::Constraint ? "constraint" : "failed: " + error.message)
	end
	puts(label + " " + text)
end

def member_id(member: Member?): String
	return member == nil ? "-" : member.id.to_s()
end

def team_id(team: Team?): String
	return team == nil ? "-" : team.id.to_s()
end

def describe_teams(teams: Array<Team>): DbResult<String>
	mut parts: Array<String> := []
	teams.each do |team|
		members := try team.members
		badges := try team.badges
		captain := try team.captain
		parts.push(members.size().to_s() + badges.size().to_s() + member_id(captain))
	end
	return DbResult<String>::Ok(parts.join(","))
end

def describe_members(members: Array<Member>): DbResult<String>
	mut parts: Array<String> := []
	members.each do |member|
		team := try member.team
		mentor := try member.mentor
		badge := try member.badge
		parts.push(team_id(team) + member_id(mentor) + (badge == nil ? "-" : "b"))
	end
	return DbResult<String>::Ok(parts.join(","))
end

def lazy_teams(): DbResult<String>
	return describe_teams(try Team.order(id: :asc).all())
end

def preloaded_teams(): DbResult<String>
	return describe_teams(try Team.order(id: :asc).preload(:members).preload(:badges).preload(:captain).all())
end

def lazy_members(): DbResult<String>
	return describe_members(try Member.order(id: :asc).all())
end

def preloaded_members(): DbResult<String>
	return describe_members(try Member.order(id: :asc).preload(:team).preload(:mentor).preload(:badge).all())
end

def describe_badges(badges: Array<Badge>): DbResult<String>
	mut parts: Array<String> := []
	badges.each do |badge|
		team := try badge.team
		parts.push(team_id(team))
	end
	return DbResult<String>::Ok(parts.join(","))
end

def lazy_badges(): DbResult<String>
	return describe_badges(try Badge.order(id: :asc).all())
end

def preloaded_badges(): DbResult<String>
	return describe_badges(try Badge.order(id: :asc).preload(:team).all())
end

def unmatched_member(): DbResult<String>
	return describe_members(try Member.where(id: 4).preload(:team).preload(:mentor).all())
end

def count_text(count: Integer): DbResult<String>
	return DbResult<String>::Ok(count.to_s())
end

def limited_delete(): DbResult<String>
	return count_text(try Badge.limit(1).delete_all())
end

def ordered_delete(): DbResult<String>
	return count_text(try Member.order(id: :asc).delete_all())
end

def offset_update(): DbResult<String>
	return count_text(try Member.offset(1).update_all(active: false))
end

def distinct_update(): DbResult<String>
	return count_text(try Member.distinct().update_all(active: false))
end

def preload_update(): DbResult<String>
	return count_text(try Member.preload(:team).update_all(active: false))
end

def joined_delete(): DbResult<String>
	return count_text(try Badge.join(:member).delete_all())
end

def remaining(): DbResult<String>
	active := try Member.where(active: true).count()
	badges := try Badge.count()
	return DbResult<String>::Ok(active.to_s() + "," + badges.to_s())
end

def destroy_unkeyed_team(): DbResult<String>
	team := try Team.find(3)
	if team == nil
		return DbResult<String>::Ok("missing")
	end
	destroyed := try team.destroy()
	members := try Member.count()
	return DbResult<String>::Ok(destroyed.to_s() + "," + members.to_s())
end

# A scope that starts another query still belongs to its owner, its join and its
# transaction.
def scoped_sizes(teams: Array<Team>): DbResult<String>
	mut parts: Array<String> := []
	teams.each do |team|
		members := try team.widened
		badges := try team.chosen_badges
		parts.push(members.size().to_s() + badges.size().to_s())
	end
	return DbResult<String>::Ok(parts.join(","))
end

def lazy_scopes(): DbResult<String>
	return scoped_sizes(try Team.order(id: :asc).all())
end

def preloaded_scopes(): DbResult<String>
	return scoped_sizes(try Team.order(id: :asc).preload(:widened).preload(:chosen_badges).all())
end

def transaction_scopes(): DbResult<String>
	return Database.transaction() do |transaction|
		try scoped_sizes(try Team.using(transaction).order(id: :asc).all())
	end
end

def joined_scope(): DbResult<String>
	return count_text(try Team.join(:widened).count())
end

# Conditions supplied by the caller also hold when the scope starts another query.
def supplied_targets(): DbResult<String>
	missing := Member.where(id: 999)
	present := Member.where(id: 2)
	counts := [
		try Team.join(:widened, missing).count(),
		try Team.join(:widened, present).count(),
		try Team.where_exists(:widened, missing).count(),
		try Team.where_exists(:widened, present).count(),
		try Team.join(:chosen_badges, Badge.where(id: 11)).count(),
		try Team.join(:chosen_badges, Badge.where(id: 10)).count(),
	]
	teams := try Team.order(id: :asc).preload(:widened, present).preload(:chosen_badges, Badge.where(id: 11)).all()
	return DbResult<String>::Ok(counts.map { |count| count.to_s() }.join(",") + " " + (try scoped_sizes(teams)))
end

# A preload keeps the supplied order and rejects a page of all owners' rows.
def preload_modifiers(): DbResult<String>
	teams := try Team.order(id: :asc).preload(:members, Member.order(id: :desc)).preload(:widened, Member.order(id: :desc)).limit(1).all()
	mut ids: Array<String> := []
	teams.each do |team|
		members := try team.members
		members.each { |member| ids.push(member.id.to_s()) }
		widened := try team.widened
		widened.each { |member| ids.push(member.id.to_s()) }
	end
	return DbResult<String>::Ok(ids.join(","))
end

# A repeated declaration replaces the earlier one before it is checked.
def replaced_preload(): DbResult<String>
	paged := Team.order(id: :asc).preload(:members, Member.limit(0)).preload(:members, Member.where(id: 2))
	filtered := Team.order(id: :asc).preload(:members, Member.where(id: 1)).preload(:members, Member.where(id: 2))
	mut ids: Array<String> := []
	[try paged.limit(1).all(), try filtered.limit(1).all()].each do |teams|
		teams.each do |team|
			members := try team.members
			ids.push(members.map { |member| member.id.to_s() }.join("+"))
		end
	end
	return DbResult<String>::Ok(ids.join(","))
end

def paged_preload(): DbResult<String>
	teams := try Team.preload(:widened, Member.limit(0)).all()
	return DbResult<String>::Ok(teams.size().to_s())
end

def paged_unscoped_preload(): DbResult<String>
	teams := try Team.where(id: 999).preload(:members, Member.offset(1)).all()
	return DbResult<String>::Ok(teams.size().to_s())
end

def chosen_delete(): DbResult<String>
	team := try Team.find(1)
	if team == nil
		return DbResult<String>::Ok("missing")
	end
	return count_text(try team.chosen_badges_query().delete_all())
end

def abandoned_destroy(): DbResult<Boolean>
	return Database.transaction() do |transaction|
		club := try Club.using(transaction).find(1)
		if club != nil
			_destroyed := try club.destroy()
		end
		try DbResult<Boolean>::Err(DbError.new(kind: DbErrorKind::Constraint, message: "stop"))
	end
end

def rolled_back_destroy(): DbResult<String>
	message := abandoned_destroy() catch |error|
		puts("abandoned " + error.message)
		false
	end
	return DbResult<String>::Ok(message.to_s() + "," + (try Fan.count()).to_s())
end

def transaction_through(): DbResult<String>
	return Database.transaction() do |transaction|
		mut parts: Array<String> := []
		teams := try Team.using(transaction).order(id: :asc).all()
		teams.each do |team|
			badges := try team.badges
			parts.push(badges.size().to_s())
		end
		parts.join(",")
	end
end

def destroy_club(id: Integer): DbResult<String>
	club := try Club.find(id)
	if club == nil
		return DbResult<String>::Ok("missing")
	end
	destroyed := try club.destroy()
	keyless := try Player.where(club_code: nil).count()
	players := try Player.count()
	fans := try Fan.count()
	return DbResult<String>::Ok(destroyed.to_s() + "," + keyless.to_s() + "/" + players.to_s() + "," + fans.to_s())
end

def delete_changed_model(): DbResult<String>
	member := try Member.where(active: true).order(id: :desc).first()
	if member == nil
		return DbResult<String>::Ok("missing")
	end
	changed := try member.update(active: false)
	deleted := try changed.delete()
	return DbResult<String>::Ok(member.id.to_s() + "," + deleted.to_s())
end

# Two distinct rows leave nothing after an offset of two.
def distinct_pages(): DbResult<String>
	second := try Note.distinct().offset(1).exists?()
	third := try Note.distinct().offset(2).exists?()
	count := try Note.distinct().count()
	return DbResult<String>::Ok(count.to_s() + "," + second.to_s() + "," + third.to_s())
end

def delete_selected_model(): DbResult<String>
	badge := try Badge.order(id: :asc).limit(1).first()
	if badge == nil
		return DbResult<String>::Ok("missing")
	end
	deleted := try badge.delete()
	return DbResult<String>::Ok(deleted.to_s())
end

def main()
	show("lazy teams", lazy_teams())
	show("preloaded teams", preloaded_teams())
	show("lazy members", lazy_members())
	show("preloaded members", preloaded_members())
	show("lazy badges", lazy_badges())
	show("preloaded badges", preloaded_badges())
	show("unmatched", unmatched_member())
	show("lazy scopes", lazy_scopes())
	show("preloaded scopes", preloaded_scopes())
	show("transaction scopes", transaction_scopes())
	show("joined scope", joined_scope())
	show("supplied targets", supplied_targets())
	show("preload modifiers", preload_modifiers())
	show("replaced preload", replaced_preload())
	show("paged preload", paged_preload())
	show("paged unscoped preload", paged_unscoped_preload())
	show("chosen delete", chosen_delete())
	show("rolled back destroy", rolled_back_destroy())
	show("transaction", transaction_through())
	show("limit", limited_delete())
	show("order", ordered_delete())
	show("offset", offset_update())
	show("distinct", distinct_update())
	show("preload", preload_update())
	show("joins", joined_delete())
	show("remaining", remaining())
	show("distinct pages", distinct_pages())
	show("destroy", destroy_unkeyed_team())
	show("delete", delete_selected_model())
	show("changed", delete_changed_model())
	show("keyless club", destroy_club(2))
	show("club", destroy_club(1))
	show("restricted club", destroy_club(3))
end
`

const ormAssociationWriteOutput = `lazy teams 221,00-,00-
preloaded teams 221,00-,00-
lazy members 1-b,11b,-2-,--b
preloaded members 1-b,11b,-2-,--b
lazy badges 1,1,-
preloaded badges 1,1,-
unmatched --b
lazy scopes 21,00,00
preloaded scopes 21,00,00
transaction scopes 21,00,00
joined scope 2
supplied targets 0,1,0,1,0,1 10,00,00
preload modifiers 2,1,2,1
replaced preload 2,2
paged preload invalid
paged unscoped preload invalid
chosen delete invalid
abandoned stop
rolled back destroy false,2
transaction 2,0,0
limit invalid
order invalid
offset invalid
distinct invalid
preload invalid
joins invalid
remaining 3,3
distinct pages 2,true,false
destroy true,4
delete true
changed 3,true
keyless club true,1/3,2
club true,2/3,1
restricted club constraint
`

const ormModifiedOrSource = `import { DbResult, Model } from trb/orm

class Member < Model
end

def remove(): DbResult<Integer>
	return Member.where(id: 1).or(Member.where(active: true).limit(1)).delete_all()
end

def main()
	count := remove() catch |error|
		puts(error.message)
		return
	end
	puts("deleted " + count.to_s())
end
`
