package cli

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunORMThroughPreloadPreservesTargetRows(t *testing.T) {
	const source = `import { DbErrorKind, DbResult, Model, belongs_to, has_many, has_one } from trb/orm

class Team < Model
	has_many(Member, foreign_key: :team_code, references: :code)
	has_many(Team, name: :linked_teams, through: :members, source: :team)
	has_many(Badge, through: :members) do |badges|
		badges.order(id: :desc)
	end
end

class Member < Model
	belongs_to(Team, foreign_key: :team_code, references: :code)
	belongs_to(Member, name: :mentor, foreign_key: :mentor_id)
	has_many(Badge)
	has_one(Badge, name: :mentor_badge, through: :mentor, source: :badges)
end

class Badge < Model
end

def groups(teams: Array<Team>): DbResult<String>
	mut result: Array<String> := []
	teams.each do |team|
		badges := try team.badges
		mut ids: Array<String> := []
		badges.each { |badge| ids.push(badge.id.to_s()) }
		result.push(ids.join(","))
	end
	return DbResult<String>::Ok(result.join("/"))
end

def exercise(): DbResult<String>
	teams := Team.order(id: :asc)
	puts(try groups(try teams.all()))
	puts(try groups(try teams.preload(:badges).all()))
	repeated := try Team.where(id: 1).preload(:linked_teams).first()
	unique := try Team.where(id: 1).preload(:linked_teams, Team.distinct()).first()
	if repeated == nil || unique == nil
		return DbResult<String>::Ok("missing")
	end
	repeated_links := try repeated.linked_teams
	unique_links := try unique.linked_teams
	puts(repeated_links.size())
	puts(unique_links.size())
	member := try Member.find(2)
	case member.mentor_badge
	when DbResult::Ok(_value)
		puts("unexpected single row")
	when DbResult::Err(error)
		puts(error.kind == DbErrorKind::InvalidData)
	end
	case Member.where(id: 2).preload(:mentor_badge).all()
	when DbResult::Ok(_members)
		puts("unexpected preloaded row")
	when DbResult::Err(error)
		puts(error.kind == DbErrorKind::InvalidData)
	end
	return DbResult<String>::Ok("done")
end

def main()
	case exercise()
	when DbResult::Ok(value)
		puts(value)
	when DbResult::Err(error)
		puts(error.message)
	end
end
`
	const want = "14,13,11,10/15/\n14,13,11,10/15/\n2\n1\ntrue\ntrue\ndone\n"
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			requireORMApplicationRuntime(t, mode, "sqlite")
			config := ormAssociationWriteProject(t, mode, source)
			db, err := sql.Open("sqlite", filepath.Join(config.Root, "application.sqlite3"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(`INSERT INTO members VALUES (5, 'y', NULL, 1);
				INSERT INTO badges VALUES (13, 1), (14, 2), (15, 5)`); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			command := &CLI{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}
			if status := command.Run([]string{"run", "--config", config.Path}); status != 0 || stdout.String() != want {
				t.Fatalf("run status=%d expected=%q stdout=%q stderr=%s", status, want, stdout.String(), stderr.String())
			}
		})
	}
}
