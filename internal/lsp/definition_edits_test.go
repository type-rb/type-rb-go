package lsp

import (
	"bytes"
	"cmp"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/compiler"
)

// A project with errors can still have a checked snapshot for the caller.
// All locations must address declarations in the current text.
func TestDefinitionAcrossBrokenEdits(t *testing.T) {
	const entry = "import { greet } from \"./helper.trb\"\n\ndef main()\n\tputs(greet())\nend\n"
	const helper = "def greet(): String\n\treturn \"Hello\"\nend\n"
	const broken = "def greet(): String\n\treturn missing()\nend\n"
	const moved = "# 📚\r\n# The declaration now begins beyond its previous end.\r\n" + broken
	const renderer = "interface View\n\ttitle(): String\nend\n\nclass Page implements View\n\tdef title(): String\n\t\treturn \"Hello\"\n\tend\nend\n"
	const person = "record User\n\tname: String\nend\n"
	const callerWithField = "import { User as Person } from helper\n\nrecord User\n\tid: Integer\nend\n\ndef main()\n\tperson := Person.new(name: \"Ada\")\n\tputs(person.name.upcase())\nend\n"
	const movedPerson = "# 📚\r\nrecord User\n\tname: Integer\nend\n"
	unfinished := strings.Replace(callerWithField, ".upcase()", ".upc", 1)
	unclosed := strings.Replace(unfinished, "person.name.upc)", "person.name.upc", 1)
	grouped := strings.Replace(unfinished, "puts(person", "puts((person", 1)
	interpolated := strings.Replace(unfinished, "person.name.upc", `"📚 #{person.name.upc}"`, 1)
	for _, tc := range []struct {
		name, caller, edit, word                 string
		cold, implementation, local, references  bool
		localRefs, typeDefinition                bool
		initialHelper, initialCaller, targetName string
		line, character                          int
	}{
		{name: "unfinished receiver", caller: unfinished, initialCaller: callerWithField, edit: person, initialHelper: person, word: "name", targetName: "name", line: 1, character: 1},
		{name: "interpolated field", caller: interpolated, initialCaller: callerWithField, edit: person, initialHelper: person, word: "name", targetName: "name", line: 1, character: 1},
		{name: "interpolated local", caller: interpolated, edit: person, cold: true, local: true, word: "person", targetName: "person", line: 7, character: 1},
		{name: "interpolated function", caller: strings.Replace(entry, "greet()", `"📚 #{greet()}"`, 1), edit: moved, cold: true, line: 2, character: 4},
		{name: "literal after interpolation", caller: strings.Replace(entry, "greet()", `"#{1} greet()"`, 1), edit: moved, cold: true, line: -1},
		{name: "first open inside unclosed call", caller: unclosed, edit: person, cold: true, word: "name", targetName: "name", line: 1, character: 1},
		{name: "moved field in unclosed call", caller: unclosed, edit: movedPerson, cold: true, word: "name", targetName: "name", line: 2, character: 1},
		{name: "removed field in unclosed call", caller: unclosed, edit: strings.Replace(person, "name", "title", 1), cold: true, word: "name", line: -1},
		{name: "moved field inside parentheses", caller: grouped, edit: movedPerson, cold: true, word: "name", targetName: "name", line: 2, character: 1},
		{name: "removed field inside parentheses", caller: grouped, edit: strings.Replace(person, "name", "title", 1), cold: true, word: "name", line: -1},
		{name: "two malformed interpolations", caller: strings.Replace(unclosed, "person.name.upc", `"#{person.name.} / #{person.name.}"`, 1), edit: person, cold: true, word: "name", line: -1},
		{name: "unfinished range inside parentheses", caller: strings.Replace(grouped, ".upc", "..", 1), edit: person, cold: true, word: "name", line: -1},
		{name: "separate unclosed calls", caller: strings.Replace(unclosed, "puts(person", "puts(person.name.upc\n\tputs(person", 1), edit: person, cold: true, word: "name", line: -1},
		{name: "unclosed range", caller: strings.Replace(unclosed, ".upc", "..", 1), edit: person, cold: true, word: "name", line: -1},
		{name: "cold field", caller: unfinished, edit: person, cold: true, word: "name", targetName: "name", line: 1, character: 1},
		{name: "moved field", caller: callerWithField, edit: movedPerson, initialHelper: person, word: "name", targetName: "name", line: 2, character: 1},
		{name: "moved type", caller: callerWithField, edit: movedPerson, initialHelper: person, word: "person", typeDefinition: true, targetName: "User", line: 1, character: 7},
		{name: "removed field", caller: callerWithField, edit: strings.Replace(person, "name", "title", 1), initialHelper: person, word: "name", line: -1},
		{name: "duplicate field", caller: callerWithField, edit: strings.Replace(person, "end", "\tname: Integer\nend", 1), initialHelper: person, word: "name", line: -1},
		{name: "moved", edit: moved, line: 2, character: 4},
		{name: "first open", cold: true, edit: moved, line: 2, character: 4},
		{name: "alias", caller: strings.ReplaceAll(strings.Replace(entry, "{ greet }", "{ greet as hello }", 1), "greet()", "hello()"), word: "hello", edit: moved, line: 2, character: 4},
		{name: "renamed", edit: strings.Replace(helper, "greet", "other", 1), line: -1},
		{name: "deleted", edit: "gre\n", line: -1},
		{name: "unrelated use", edit: "def other(): String\n\treturn greet()\nend\n", line: -1},
		{name: "unrelated member", edit: "class Card\n\tdef greet(): String\n\t\treturn missing()\n\tend\nend\n", line: -1},
		{name: "duplicate import", caller: "import { greet } from helper\n" + entry, cold: true, edit: broken, line: -1},
		{name: "receiver", caller: strings.Replace(entry, "greet()", "card.greet()", 1), cold: true, edit: broken, line: -1},
		{name: "implicit receiver", caller: strings.Replace(entry, "def main()", "class Card\n\tdef label()", 1) + "end\n", cold: true, edit: broken, line: -1},
		{name: "duplicate", edit: helper + broken, line: -1},
		{name: "references after rename", references: true, edit: strings.Replace(helper, "greet", "other", 1), line: -1},
		{name: "local references", caller: strings.Replace(entry, "puts(greet())", "label := greet()\n\tputs(label)", 1), word: "label", localRefs: true, edit: broken},
		{name: "call in same file", caller: helper + "def main()\n\tputs(greet())\nend\n", local: true, cold: true, edit: broken, character: 4},
		{name: "shadow", local: true, caller: strings.Replace(entry, "puts(greet())", "greet := \"Hello\"\n\tputs(greet)", 1), cold: true, edit: broken, line: 3, character: 1},
		{name: "implementation", caller: renderer, edit: strings.Split(renderer, "class")[0] + "bad()\n", word: "title", implementation: true, line: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller, word := cmp.Or(tc.caller, entry), cmp.Or(tc.word, "greet")
			before := cmp.Or(tc.initialHelper, helper)
			initialCaller := cmp.Or(tc.initialCaller, caller)
			if tc.cold {
				before = tc.edit
			}
			root := t.TempDir()
			mainPath, helperPath := filepath.Join(root, "main.trb"), filepath.Join(root, "helper.trb")
			units := []compiler.SourceUnit{
				{Filename: mainPath, ModulePath: "main", Package: "main", Source: []byte(initialCaller)},
				{Filename: helperPath, ModulePath: "helper", Package: "main", Source: []byte(before)},
			}
			offset := strings.LastIndex(caller, word)
			if offset < 0 {
				t.Fatalf("missing use of %s", word)
			}
			method := "textDocument/definition"
			if tc.typeDefinition {
				method = "textDocument/typeDefinition"
			}
			if tc.references || tc.localRefs {
				method = "textDocument/references"
			}
			if tc.implementation {
				units = units[:1]
				helperPath = mainPath
				offset = strings.Index(caller, word)
				method = "textDocument/implementation"
			}
			var output bytes.Buffer
			s := New(Options{
				Mode: "go", Output: &output, Units: units,
				CompilerOptions: compiler.Options{Mode: "go", Package: "main", ModulePath: "main", GoModule: "example.com/edit"},
			})
			if err := s.open(textDocumentItem{URI: uriFromPath(mainPath), Version: 1, Text: initialCaller}); err != nil {
				t.Fatal(err)
			}
			if !tc.cold {
				if snapshot := s.currentSnapshot(); snapshot.HasErrors() {
					t.Fatalf("bad initial project: %v", snapshot.Diagnostics)
				}
				if tc.initialCaller != "" {
					if err := s.change(didChangeParams{TextDocument: versionedTextDocumentIdentifier{URI: uriFromPath(mainPath), Version: 2}, ContentChanges: []contentChange{{Text: caller}}}); err != nil {
						t.Fatal(err)
					}
				} else if err := s.open(textDocumentItem{URI: uriFromPath(helperPath), Version: 2, Text: tc.edit}); err != nil {
					t.Fatal(err)
				}
			}
			if snapshot := s.currentSnapshot(); !snapshot.HasErrors() || snapshot.Stale == tc.cold {
				t.Fatalf("expected project errors, stale=%v: %v", snapshot.Stale, snapshot.Diagnostics)
			}
			output.Reset()
			point := documentPositionParams{TextDocument: textDocumentIdentifier{URI: uriFromPath(mainPath)}, Position: positionAt([]byte(caller), offset+1)}
			var params any = point
			if tc.references || tc.localRefs {
				params = referenceParams{TextDocument: point.TextDocument, Position: point.Position, Context: referenceContext{IncludeDeclaration: true}}
			}
			if _, err := s.handle(message{Method: method, ID: json.RawMessage("1"), Params: rawParams(t, params)}); err != nil {
				t.Fatal(err)
			}
			frames := decodeFrames(t, output.Bytes())
			if len(frames) != 1 || frames[0]["result"] == nil {
				t.Fatal(output.String())
			}
			if tc.localRefs {
				var got []location
				decodeResult(t, frames[0], &got)
				if len(got) != 2 || got[0].URI != point.TextDocument.URI || got[1].URI != point.TextDocument.URI || got[0].Range.Start != (position{Line: 3, Character: 1}) || got[1].Range.Start != (position{Line: 4, Character: 6}) {
					t.Fatalf("local references during errors: %+v", got)
				}
				return
			}
			if tc.line < 0 {
				want := "null"
				if tc.implementation || tc.references {
					want = "[]"
				}
				if got := string(frames[0]["result"]); got != want {
					t.Fatalf("got %s, want %s", got, want)
				}
				return
			}
			target := helperPath
			if tc.local {
				target = mainPath
			}
			var got location
			decodeResult(t, frames[0], &got)
			want := location{URI: uriFromPath(target), Range: rangeValue{Start: position{Line: tc.line, Character: tc.character}, End: position{Line: tc.line, Character: tc.character + len(cmp.Or(tc.targetName, "greet"))}}}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}
