package lsp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
)

func TestServerTypeDefinition(t *testing.T) {
	const helper = `record User
	name: String
end

record Author
	signature: String
end
`
	const source = `import { User as Author, Author as Byline } from people

record User
	id: Integer
end

record Post
	author: Author
end

def post(person: Author): Post
	return Post.new(author: person)
end

def main()
	author := Author.new(name: "Ada")
	user := User.new(id: 1)
	entry := post(author)
	puts("📚 #{entry.author.name}")
	[entry].each do |item|
		puts(item.author.name)
	end
	puts(user.id)
end

interface Named
	title(): String
end

class Badge implements Named
	@owner: Author
	def initialize(owner: Author)
		@owner = owner
	end
	def title(): String
		return @owner.name
	end
	def person(): Author
		return @owner
	end
end

enum ResultRow<T>
	Found(value: T)
	Missing(reason: String)
end

def show(view: Named, badge: Badge, row: ResultRow<Author>): String
	case row
	when ResultRow::Found(person)
		return view.title() + person.name + badge.person().name
	when ResultRow::Missing(reason)
		return badge.title() + reason
	end
end

newtype UserId = Integer

def lookup(uid: UserId): Integer
	return uid.value()
end

def read(items: Array<Post>): String
	return items[0].author.name
end

def credit(line: Byline): String
	return line.signature
end

def group_name(): String
	group := [Author.new(name: "Ada")]
	member := group[0]
	puts("📚 #{group.map { |writer| writer.name }[0]}")
	return member.name
end
`
	root := filepath.Join(t.TempDir(), "a+b %20")
	entry := filepath.Join(root, "main.trb")
	people := filepath.Join(root, "people.trb")
	uri := uriFromPath(entry)
	for _, tc := range []struct {
		mode  string
		links bool
	}{{"go", true}, {"go", false}, {"ruby", true}, {"typescript", false}} {
		t.Run(tc.mode, func(t *testing.T) {
			links := tc.links
			options := compiler.Options{Mode: tc.mode, ModulePath: "main"}
			if tc.mode == "go" {
				options.Package, options.GoModule = "main", "example.com/navigation"
			}
			var output bytes.Buffer
			server := New(Options{
				Mode: tc.mode, Output: &output,
				Units: []compiler.SourceUnit{
					{Filename: people, ModulePath: "people", Package: "main", Source: []byte(helper)},
					{Filename: entry, ModulePath: "main", Package: "main", Source: []byte(source)},
				},
				CompilerOptions: options,
			})
			request := func(method string, params any) json.RawMessage {
				t.Helper()
				output.Reset()
				if _, err := server.handle(message{JSONRPC: "2.0", Method: method, ID: json.RawMessage("1"), Params: rawParams(t, params)}); err != nil {
					t.Fatal(err)
				}
				frames := decodeFrames(t, output.Bytes())
				if len(frames) != 1 || frames[0]["result"] == nil {
					t.Fatalf("%s: %s", method, output.String())
				}
				return frames[0]["result"]
			}
			var init initializeParams
			init.Capabilities.TextDocument.Definition.LinkSupport = !links
			init.Capabilities.TextDocument.TypeDefinition.LinkSupport = links
			var result initializeResult
			if err := json.Unmarshal(request("initialize", init), &result); err != nil || !result.Capabilities.TypeDefinitionProvider {
				t.Fatalf("typeDefinition capability: %+v, %v", result, err)
			}
			open := func(path, text string) {
				t.Helper()
				if err := server.open(textDocumentItem{URI: uriFromPath(path), LanguageID: "trb", Version: 1, Text: text}); err != nil {
					t.Fatal(err)
				}
			}
			open(entry, source)
			if snapshot := server.currentSnapshot(); snapshot.HasErrors() {
				t.Fatalf("invalid fixture: %v", snapshot.Diagnostics)
			}

			active := source
			checkTarget := func(method string, links bool, needle, name, target string, line, col int, want string) {
				t.Helper()
				base := strings.Index(active, needle)
				i := strings.Index(needle, name)
				if base < 0 || i < 0 {
					t.Fatal(needle, name)
				}
				start := base + i
				raw := request(method, documentPositionParams{
					TextDocument: textDocumentIdentifier{URI: uri}, Position: positionAt([]byte(active), start+1),
				})
				if target == "" {
					if string(raw) != "null" {
						t.Errorf("%s: expected no location, got %s", needle, raw)
					}
					return
				}
				dest := rangeValue{Start: position{Line: line, Character: col}, End: position{Line: line, Character: col + len(want)}}
				if links {
					var got []locationLink
					origin := offsetRange([]byte(active), start, start+len(name))
					if err := json.Unmarshal(raw, &got); err != nil || len(got) != 1 || got[0].OriginSelectionRange != origin ||
						got[0].TargetURI != uriFromPath(target) || got[0].TargetSelectionRange != dest || got[0].TargetRange != dest {
						t.Errorf("%s: link %s, want %v -> %s %v", needle, raw, origin, filepath.Base(target), dest)
					}
				} else {
					var got location
					if err := json.Unmarshal(raw, &got); err != nil || got.URI != uriFromPath(target) || got.Range != dest {
						t.Errorf("%s: location %s, want %s %v", needle, raw, filepath.Base(target), dest)
					}
				}
			}
			check := func(needle, name, target string, line, col int, want string) {
				t.Helper()
				checkTarget("textDocument/typeDefinition", links, needle, name, target, line, col, want)
			}
			// The same spelling can denote both a local record and the
			// original name of an import. Keep aliases through containers.
			doc := textDocumentIdentifier{URI: uri}
			var hints []inlayHint
			rawHints := request("textDocument/inlayHint", inlayHintParams{
				TextDocument: doc, Range: &rangeValue{End: positionAt([]byte(source), len(source))},
			})
			if err := json.Unmarshal(rawHints, &hints); err != nil {
				t.Fatal(err)
			}
			for needle, want := range map[string]string{
				"author := Author": "Author", "user := User": "User",
				"group := [Author": "Array<Author>", "member := group": "Author",
				"Found(person": "Author", "|writer": "Author",
			} {
				end := strings.Index(source, needle) + len(strings.SplitN(needle, " ", 2)[0])
				p := positionAt([]byte(source), end)
				if !slices.Contains(hints, inlayHint{p, ": " + want, 1}) {
					t.Errorf("missing %s for %s: %s", want, needle, rawHints)
				}
			}
			member := strings.LastIndex(source, "member.name")
			query := documentPositionParams{TextDocument: doc, Position: positionAt([]byte(source), member+1)}
			var hover hoverResult
			if err := json.Unmarshal(request("textDocument/hover", query), &hover); err != nil || !strings.Contains(hover.Contents.Value, "member: Author") {
				t.Errorf("inferred alias hover: %+v (%v)", hover, err)
			}
			query.Position = positionAt([]byte(source), member+len("member."))
			var list completionList
			if err := json.Unmarshal(request("textDocument/completion", query), &list); err != nil {
				t.Fatal(err)
			}
			foundName := false
			for _, item := range list.Items {
				if item.Label == "id" || item.Label == "signature" {
					t.Errorf("leaked member of a different record: %s", item.Label)
				}
				foundName = foundName || item.Label == "name"
			}
			if !foundName {
				t.Error("missing member of the imported record")
			}

			check("|writer|", "writer", people, 0, 7, "User")
			check("writer.name", "writer", people, 0, 7, "User")
			check("person: Author", "person", people, 0, 7, "User")
			check("person: Author", "Author", people, 0, 7, "User")
			check("author: person", "person", people, 0, 7, "User")
			check("author: Author", "author", people, 0, 7, "User")
			check("author := Author", "author", people, 0, 7, "User")
			check("author := Author", "Author", people, 0, 7, "User")
			check("Author.new", "new", people, 0, 7, "User")
			check("User.new", "User", entry, 2, 7, "User")
			check("user.id", "id", "", 0, 0, "")
			check("post(person", "post", entry, 6, 7, "Post")
			check("post(author)", "post", entry, 6, 7, "Post")
			check("entry := post", "entry", entry, 6, 7, "Post")
			check("entry.author", "entry", entry, 6, 7, "Post")
			check("entry.author", "author", people, 0, 7, "User")
			check("user.id", "user", entry, 2, 7, "User")
			check("|item|", "item", entry, 6, 7, "Post")
			check("item.author", "item", entry, 6, 7, "Post")
			check("entry.author.name", "name", "", 0, 0, "")
			check("Ada", "Ada", "", 0, 0, "")
			check("User as Author", "User", people, 0, 7, "User")
			check("User as Author", "Author", people, 0, 7, "User")
			check("Author as Byline", "Author", people, 4, 7, "Author")
			check("Author as Byline", "Byline", people, 4, 7, "Author")
			check("line.signature", "line", people, 4, 7, "Author")
			check("Post.new(author", "author", people, 0, 7, "User")
			check("view.title", "view", entry, 25, 10, "Named")
			check("badge.title", "badge", entry, 29, 6, "Badge")
			check("badge.title", "title", "", 0, 0, "")
			check("badge.person", "person", people, 0, 7, "User")
			check("@owner: Author", "owner", people, 0, 7, "User")
			check("@owner.name", "owner", people, 0, 7, "User")
			check("case row", "row", entry, 42, 5, "ResultRow")
			check("::Found(person)", "person", people, 0, 7, "User")
			check("person.name", "person", people, 0, 7, "User")
			check("uid.value", "uid", entry, 56, 8, "UserId")
			check("items: Array<Post>", "Post", entry, 6, 7, "Post")
			check("items[0]", "items", "", 0, 0, "")
			check("items[0].author", "author", people, 0, 7, "User")

			// The current project still knows the array element type while
			// the imported field is being completed inside an interpolation.
			version := 1
			changeCaller := func(text string) {
				t.Helper()
				version++
				active = text
				if err := server.change(didChangeParams{
					TextDocument:   versionedTextDocumentIdentifier{URI: uri, Version: version},
					ContentChanges: []contentChange{{Text: text}},
				}); err != nil {
					t.Fatal(err)
				}
			}
			for _, field := range []string{"writer.na", "writer."} {
				partial := strings.Replace(source, "writer.name", field, 1)
				changeCaller(partial)
				at := strings.Index(partial, field)
				check(field, "writer", people, 0, 7, "User")
				query.Position = positionAt([]byte(partial), at+1)
				var info hoverResult
				if err := json.Unmarshal(request("textDocument/hover", query), &info); err != nil || !strings.Contains(info.Contents.Value, "writer: Author") {
					t.Errorf("%s: block hover: %+v (%v)", field, info, err)
				}
				query.Position = positionAt([]byte(partial), at+len(field))
				var suggestions completionList
				if err := json.Unmarshal(request("textDocument/completion", query), &suggestions); err != nil {
					t.Fatal(err)
				}
				if !slices.ContainsFunc(suggestions.Items, func(item completionItem) bool { return item.Label == "name" && item.Detail == "String" }) {
					t.Errorf("%s: missing field of imported record: %v", field, suggestions.Items)
				}
			}
			// A qualified member is not the same-named block binding.
			changeCaller(strings.Replace(source, "writer.name", "member.writer.", 1))
			check("member.writer.", "writer", "", 0, 0, "")
			// A Symbol is not the same-named record, even during recovery.
			changeCaller(strings.Replace(source, "writer.name", ":writer.", 1))
			check(":writer.", "writer", "", 0, 0, "")
			// The receiver can also be in the string and the block outside it.
			// A bare dot leaves no parsed string expression.
			for _, field := range []string{"writer.na", "writer.", "writer.name"} {
				line := `group.each { |writer| puts("📚 #{` + field + `} / #{writer.name}") }`
				text := strings.Replace(source, `puts("📚 #{group.map { |writer| writer.name }[0]}")`, line, 1)
				changeCaller(text)
				if snapshot := server.currentSnapshot(); snapshot.HasErrors() != (field != "writer.name") {
					t.Fatalf("%s: unexpected diagnostics: %v", field, snapshot.Diagnostics)
				}
				check("writer.", "writer", people, 0, 7, "User")
				var want []location
				for _, start := range []int{strings.Index(text, "writer|"), strings.Index(text, "writer."), strings.LastIndex(text, "writer.")} {
					want = append(want, location{uri, offsetRange([]byte(text), start, start+len("writer"))})
				}
				for _, site := range want {
					var got []location
					raw := request("textDocument/references", referenceParams{doc, site.Range.Start, referenceContext{IncludeDeclaration: true}})
					if err := json.Unmarshal(raw, &got); err != nil || !slices.Equal(got, want) {
						t.Fatalf("%s: references at %+v: %s, want %+v", field, site, raw, want)
					}
				}
				raw := request("textDocument/inlayHint", inlayHintParams{TextDocument: doc, Range: &rangeValue{End: positionAt([]byte(text), len(text))}})
				if err := json.Unmarshal(raw, &hints); err != nil || !slices.Contains(hints, inlayHint{want[0].Range.End, ": Author", 1}) {
					t.Errorf("%s: missing block hint: %s", field, raw)
				}
				rename := request("textDocument/rename", renameParams{doc, want[1].Range.Start, "reader"})
				if (string(rename) == "null") != (field != "writer.name") {
					t.Errorf("%s: unexpected rename: %s", field, rename)
				}
			}
			// A missing field name leaves the initializer unresolved. The
			// receiver is still an Author, but the new local may not be.
			for _, value := range []string{
				"group[0].", "group[0]&.", "(group[0].)", "group[0]. # field", "group[0].na",
				`Author.new(name: "Grace").`, `Author.new(name: "Grace").na`, `Author.new(name: "Grace").name.`,
			} {
				text := strings.Replace(source, "member := group[0]", "member := "+value, 1)
				changeCaller(text)
				if snapshot := server.currentSnapshot(); !snapshot.HasErrors() {
					t.Fatalf("missing diagnostic for %s", value)
				}
				check("member.name", "member", "", 0, 0, "")
				check("writer.name", "writer", people, 0, 7, "User")
				use := strings.LastIndex(text, "member.name")
				query.Position = positionAt([]byte(text), use+1)
				if got := request("textDocument/hover", query); bytes.Contains(got, []byte("member: ")) {
					t.Errorf("%s: unexpected receiver hover %s", value, got)
				}
				query.Position = positionAt([]byte(text), use+len("member."))
				if got := request("textDocument/definition", query); string(got) != "null" {
					t.Errorf("%s: followed field of the receiver: %s", value, got)
				}
				var suggestions completionList
				if err := json.Unmarshal(request("textDocument/completion", query), &suggestions); err != nil {
					t.Fatal(err)
				}
				if containsCompletion(suggestions.Items, "name") {
					t.Errorf("%s: offered field of the receiver", value)
				}
				raw := request("textDocument/inlayHint", inlayHintParams{TextDocument: doc, Range: &rangeValue{End: positionAt([]byte(text), len(text))}})
				at := positionAt([]byte(text), strings.Index(text, "member :=")+len("member"))
				if err := json.Unmarshal(raw, &hints); err != nil || slices.ContainsFunc(hints, func(h inlayHint) bool { return h.Position == at }) {
					t.Errorf("%s: unexpected binding hint %s", value, raw)
				}
			}
			for _, value := range []string{
				"[author.][0]", "{by: author.}[\"by\"]", "{by: author.name.}[\"by\"]",
				"{one: author, two: author.}[\"two\"]", "(author\n .)", "(author # by\r\n .)",
			} {
				text := strings.Replace(source, "entry := post(author)", "entry := "+value, 1)
				changeCaller(text)
				check(value, "author", people, 0, 7, "User")
				check("entry.author", "entry", "", 0, 0, "")
			}
			changeCaller(strings.Replace(source, "member := group[0]", "member: Author := group[0].", 1))
			check("member.name", "member", people, 0, 7, "User")
			changeCaller(source)
			check("member.name", "member", people, 0, 7, "User")

			for _, expr := range []string{"author\n .", "author # by\r\n ."} {
				text := strings.Replace(source, "entry.author.name}", expr+"}", 1)
				changeCaller(text)
				check(expr, "author", people, 0, 7, "User")
			}
			// A broken suffix can follow a checked field on the next line.
			// Keep the original field target through hashes and interpolation.
			for _, expr := range []string{
				"puts(\"📚 #{entry. # field\r\n author.na}\")",
				"by := {key: entry.\n author.na}; puts(by[\"key\"])",
			} {
				text := strings.Replace(source, `puts("📚 #{entry.author.name}")`, expr, 1)
				changeCaller(text)
				check(expr, "author", people, 0, 7, "User")
				checkTarget("textDocument/definition", false, expr, "author", entry, 7, 1, "author")
				complete := strings.Replace(expr, "author.na", "author.name", 1)
				changeCaller(strings.Replace(text, expr, complete, 1))
				checkTarget("textDocument/definition", false, complete, "author", entry, 7, 1, "author")
			}

			// Keep the checked part of a chain while editing an argument.
			// The local Post and the aliased field type have distinct targets.
			for _, edit := range []struct {
				call string
				code diagnostic.Code
			}{
				{"puts(item.author.name)", ""},
				{"puts(item.author.na)", diagnostic.TypeError},
				{"puts(item.author.na", diagnostic.SyntaxError},
				{"puts(item.author.na # )", diagnostic.SyntaxError},
				{"puts(item.author.", diagnostic.SyntaxError},
				{"puts(item.author.)", diagnostic.TypeError},
				{"puts( item.author. )", diagnostic.TypeError},
				{"puts(item.author. # field\n\t\t)", diagnostic.TypeError},
				{"puts(\n\t\t\titem.author.na", diagnostic.SyntaxError},
				{"puts((item.author.na", diagnostic.SyntaxError},
				{"puts((item.author.na)", diagnostic.SyntaxError},
				{"puts((item.author.na\n\t\t)", diagnostic.SyntaxError},
				{"puts( # outer\n\t\t\tpost(\n\t\t\t\t(item.author.na)\n\t\t\t)", diagnostic.SyntaxError},
				{"puts([item.author.na][0]", diagnostic.SyntaxError},
				{"puts([item.author.][0]", diagnostic.SyntaxError},
				{"puts(item.author.name[0]", diagnostic.SyntaxError},
				{`puts("📚 #{"駅 #{item.author.}"}"`, diagnostic.SyntaxError},
				{"puts( # outer\n\t\t\t(item.author.na", diagnostic.SyntaxError},
				{"puts(\n\t\t\tpost(item.author.", diagnostic.SyntaxError},
				{"puts((item.author. # )\n\t\t)", diagnostic.SyntaxError},
				{"puts(((item.author.)) # )", diagnostic.SyntaxError},
				{"puts(\n\t\t\t(item.author.na)", diagnostic.SyntaxError},
				{"puts(post(item.author.na)", diagnostic.SyntaxError},
				{"puts((item.author.na); puts(user.id)", diagnostic.SyntaxError},
				{"puts([entry].map { |item| item.author. }[0]", diagnostic.SyntaxError},
				{"puts([entry].map { |item| item.author.na }[0]", diagnostic.SyntaxError},
				{"puts([entry].map { |item| item.author.na }", diagnostic.SyntaxError},
				{"puts(item.author.name.upcase()", diagnostic.SyntaxError},
				{`puts("📚 #{item.author.}"`, diagnostic.SyntaxError},
				{`puts(["📚 #{item.author.}"]`, diagnostic.SyntaxError},
				{`puts({by: item.author.}["by"]`, diagnostic.SyntaxError},
				{`puts("📚 #{item.author.} / #{item.author.name}"`, diagnostic.SyntaxError},
				{`puts("📚 #{item.author.na}"`, diagnostic.SyntaxError},
				{"puts(item.author.name", diagnostic.SyntaxError},
				{"puts(item.author.name)", ""},
			} {
				call := edit.call
				text := strings.Replace(source, "puts(item.author.name)", call, 1)
				changeCaller(text)
				snapshot := server.currentSnapshot()
				if edit.code == "" && snapshot.HasErrors() || edit.code != "" && !slices.ContainsFunc(snapshot.Diagnostics, func(d diagnostic.Diagnostic) bool {
					return d.Code == edit.code && d.Severity == diagnostic.Error
				}) {
					t.Fatalf("%s: expected %q, got %v", call, edit.code, snapshot.Diagnostics)
				}
				check(call, "item", entry, 6, 7, "Post")
				check(call, "author", people, 0, 7, "User")
				check("user.id", "user", entry, 2, 7, "User")
				if strings.Contains(call, ".na") && !strings.Contains(call, ".name") {
					check(call, "na", "", 0, 0, "")
					query.Position = positionAt([]byte(text), strings.Index(text, "item.author.na")+len("item.author.n"))
					if got := request("textDocument/definition", query); string(got) != "null" {
						t.Errorf("%s: incomplete field resolved to %s", call, got)
					}
				}
				if edit.code != "" {
					at := positionAt([]byte(text), strings.Index(text, "item.author")+1)
					if got := request("textDocument/rename", renameParams{doc, at, "other"}); string(got) != "null" {
						t.Errorf("%s: unexpected rename: %s", call, got)
					}
				}
			}

			open(people, "\n\n"+helper)
			check("entry.author", "author", people, 2, 7, "User")
			changeCaller(strings.Replace(source, "item.author.name)", "item.author.na", 1))
			check("item.author", "author", people, 2, 7, "User")
			if err := server.change(didChangeParams{
				TextDocument:   versionedTextDocumentIdentifier{URI: uriFromPath(people), Version: 2},
				ContentChanges: []contentChange{{Text: "record User\n"}},
			}); err != nil {
				t.Fatal(err)
			}
			check("item.author", "author", "", 0, 0, "")
			changeCaller(source)
			check("entry.author", "author", "", 0, 0, "")
		})
	}
}
