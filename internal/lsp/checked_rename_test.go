package lsp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/repl"
)

const renameProgram = `MAX := 2
record Entry
	title: String
end

def build(): Entry
	return Entry.new(title: "sample")
end

def total(n: Integer, *, offset: Integer): Integer
	return n + offset
end

class Counter
	@n: Integer
	def initialize(n: Integer)
		@n = n
	end
	def sum(): Integer
		return self.count() + count()
	end
	def count(): Integer
		return @n
	end
end

def count(): Integer
	return 8
end

def main()
	item := build()
	entries := [item]
	puts("📦 item #{item.title}")
	puts(entries[0].title)
	flag := [1].size() == 1
	puts(flag ? MAX : 0)
	puts(total(1, offset: 3))
	puts(Counter.new(4).sum() + count())
end
`

func renameAt(t *testing.T, units []compiler.SourceUnit, filename string, cursor int, newName string) ([]location, prepareRenameResult, workspaceEdit) {
	t.Helper()
	var source []byte
	for _, unit := range units {
		if unit.Filename == filename {
			source = unit.Source
		}
	}
	doc := textDocumentIdentifier{URI: uriFromPath(filename)}
	pos := positionAt(source, cursor)
	input := framedMessages(t,
		message{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "initialize", Params: json.RawMessage(`{}`)},
		message{JSONRPC: "2.0", Method: "textDocument/didOpen", Params: rawParams(t, didOpenParams{TextDocument: textDocumentItem{URI: doc.URI, Version: 1, LanguageID: "trb", Text: string(source)}})},
		message{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: "textDocument/references", Params: rawParams(t, referenceParams{TextDocument: doc, Position: pos, Context: referenceContext{IncludeDeclaration: true}})},
		message{JSONRPC: "2.0", ID: json.RawMessage("3"), Method: "textDocument/prepareRename", Params: rawParams(t, documentPositionParams{TextDocument: doc, Position: pos})},
		message{JSONRPC: "2.0", ID: json.RawMessage("4"), Method: "textDocument/rename", Params: rawParams(t, renameParams{TextDocument: doc, Position: pos, NewName: newName})},
		message{JSONRPC: "2.0", ID: json.RawMessage("5"), Method: "shutdown", Params: json.RawMessage(`null`)},
		message{JSONRPC: "2.0", Method: "exit"},
	)
	var out bytes.Buffer
	server := New(Options{Input: bytes.NewReader(input), Output: &out, Mode: "go", Units: units,
		CompilerOptions: compiler.Options{Mode: "go", Package: "main", ModulePath: "main", GoModule: "example.com/rename"}})
	if err := server.Run(); err != nil {
		t.Fatal(err)
	}
	var refs []location
	var prepare prepareRenameResult
	var edits workspaceEdit
	responses := 0
	for _, frame := range decodeFrames(t, out.Bytes()) {
		switch string(frame["id"]) {
		case "2":
			decodeResult(t, frame, &refs)
		case "3":
			decodeResult(t, frame, &prepare)
		case "4":
			decodeResult(t, frame, &edits)
		default:
			continue
		}
		responses++
	}
	if responses != 3 {
		t.Fatalf("lost rename request: %s", out.String())
	}
	return refs, prepare, edits
}

func applyRename(t *testing.T, units []compiler.SourceUnit, workspace workspaceEdit) []compiler.SourceUnit {
	t.Helper()
	updated := append([]compiler.SourceUnit(nil), units...)
	for i, unit := range updated {
		edits := workspace.Changes[uriFromPath(unit.Filename)]
		offset := func(p position) int { return offsetAt(unit.Source, p) }
		sort.Slice(edits, func(i, j int) bool { return offset(edits[i].Range.Start) > offset(edits[j].Range.Start) })
		text := string(unit.Source)
		for _, edit := range edits {
			text = text[:offset(edit.Range.Start)] + edit.NewText + text[offset(edit.Range.End):]
		}
		updated[i].Source = []byte(text)
	}
	if _, err := compiler.AnalyzeProject(updated, compiler.Options{Mode: "go", Package: "main", ModulePath: "main", GoModule: "example.com/rename"}); err != nil {
		t.Fatalf("renamed files failed checking: %v", err)
	}
	return updated
}

func renameOutput(t *testing.T, unit compiler.SourceUnit) string {
	t.Helper()
	unit.Source = []byte(string(unit.Source) + "\nmain()\n")
	artifacts, err := compiler.AnalyzeProject([]compiler.SourceUnit{unit}, compiler.Options{Mode: "go", GoModule: "example.com/rename", InteractiveModule: unit.ModulePath})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	eval := repl.NewEvaluator(&out, "go")
	defer eval.Close()
	var programs []*ir.Program
	var session *ir.Program
	for _, artifact := range artifacts {
		programs = append(programs, artifact.IR)
		if artifact.IR.ModulePath == unit.ModulePath {
			session = artifact.IR
		}
	}
	if err := eval.LoadProject(programs, unit.ModulePath); err != nil {
		t.Fatal(err)
	}
	eval.LoadDefinitions(session)
	if _, err := eval.Evaluate(session.Statements, unit.ModulePath); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestRenameCheckedOccurrencesPreservesBehavior(t *testing.T) {
	unit := compiler.SourceUnit{Filename: filepath.Join(t.TempDir(), "main.trb"), ModulePath: "main", Package: "main", Source: []byte(renameProgram)}
	before := renameOutput(t, unit)
	for _, tc := range []struct {
		name, from, to, at string
		count              int
	}{
		{"instance field", "n", "value", "n: Integer\n\tdef initialize", 3},
		{"local", "item", "row", "item :=", 3},
		{"from interpolation", "item", "row", "item.title", 3},
		{"field", "title", "label", "title: String", 4},
		{"from index", "title", "label", "title)", 4},
		{"constant", "MAX", "LIMIT", "MAX :=", 2},
		{"named parameter", "offset", "extra", "offset: Integer", 3},
		{"from call label", "offset", "extra", "offset: 3", 3},
		{"function", "count", "number", "count(): Integer\n\treturn 8", 2},
		{"method", "count", "value", "count(): Integer\n\t\treturn @n", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := strings.Index(renameProgram, tc.at)
			if start < 0 {
				t.Fatal("missing cursor")
			}
			units := []compiler.SourceUnit{unit}
			refs, prepare, changes := renameAt(t, units, unit.Filename, start+1, tc.to)
			edits := changes.Changes[uriFromPath(unit.Filename)]
			if len(refs) != tc.count || len(edits) != tc.count || prepare.Placeholder != tc.from || prepare.Range != offsetRange(unit.Source, start, start+len(tc.from)) {
				t.Fatalf("references %v, prepare %+v, edits %v, want %d matched occurrences", refs, prepare, edits, tc.count)
			}
			for i, edit := range edits {
				if edit.NewText != tc.to || edit.Range != refs[i].Range || refs[i].URI != uriFromPath(unit.Filename) {
					t.Fatalf("edit %+v does not match reference %+v", edit, refs[i])
				}
			}
			updated := applyRename(t, units, changes)[0]
			if got := renameOutput(t, updated); got != before {
				t.Fatalf("output changed from %q to %q", before, got)
			}
		})
	}
}

func TestRenameSeparatesConstructorLabelFieldAndReader(t *testing.T) {
	const source = `class Entry
	@title: String
	def initialize(*, title: String)
		@title = title
	end
	def title(): String
		return @title
	end
end

def main()
	row := Entry.new(title: "Ada")
	puts(row.title())
end
`
	unit := compiler.SourceUnit{Filename: filepath.Join(t.TempDir(), "main.trb"), ModulePath: "main", Package: "main", Source: []byte(source)}
	units := []compiler.SourceUnit{unit}
	before := renameOutput(t, unit)
	for _, tc := range []struct {
		at   string
		want int
	}{
		{`title: "Ada"`, 3},
		{"@title: String", 3},
		{"title(): String", 2},
	} {
		t.Run(tc.at, func(t *testing.T) {
			cursor := strings.Index(source, tc.at)
			refs, prepare, edit := renameAt(t, units, unit.Filename, cursor, "label")
			if len(refs) != tc.want || len(edit.Changes[uriFromPath(unit.Filename)]) != tc.want || prepare.Placeholder != "title" {
				t.Fatalf("references %v, prepare %+v, edits %v", refs, prepare, edit)
			}
			if got := renameOutput(t, applyRename(t, units, edit)[0]); got != before {
				t.Fatalf("output changed from %q to %q", before, got)
			}
		})
	}
}

func TestRenameRejectsInvalidOrCapturingEdits(t *testing.T) {
	for _, tc := range []struct{ name, source, at, replacement string }{
		{"duplicate binding", "def main()\n x := 1\n y := 2\n puts(x + y)\nend\n", "x :=", "y"},
		{"capture by block", "def main()\n outer := 1\n [2].each { |inner| puts(outer + inner) }\nend\n", "outer :=", "inner"},
		{"capture by new name", "def main()\n outer := 1\n [2].each { |inner| puts(outer + inner) }\nend\n", "inner|", "outer"},
		{"broken buffer", "def main()\n item := 4\n puts(item + )\nend\n", "item :=", "result"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unit := compiler.SourceUnit{Filename: filepath.Join(t.TempDir(), "main.trb"), ModulePath: "main", Package: "main", Source: []byte(tc.source)}
			_, _, edit := renameAt(t, []compiler.SourceUnit{unit}, unit.Filename, strings.Index(tc.source, tc.at)+1, tc.replacement)
			if len(edit.Changes) != 0 {
				t.Fatalf("unexpected edits: %+v", edit.Changes)
			}
		})
	}
}

func TestRenameUsesImportedParameterAndRecordIdentity(t *testing.T) {
	root := t.TempDir()
	model := compiler.SourceUnit{Filename: filepath.Join(root, "model.trb"), ModulePath: "model", Package: "main", Source: []byte(`record Entry
	title: String
end

def build(*, label: String): Entry
	return Entry.new(title: label)
end
`)}
	main := compiler.SourceUnit{Filename: filepath.Join(root, "main.trb"), ModulePath: "main", Package: "main", Source: []byte(`import { Entry, build } from model

record Other
	title: String
end

def show(*, label: String)
	puts(label)
end

def main()
	row: Entry := build(label: "Ada")
	other := Other.new(title: "Grace")
	puts("#{row.title} / #{other.title}")
	show(label: other.title)
end
`)}
	units := []compiler.SourceUnit{model, main}
	for _, tc := range []struct {
		name, at, replacement string
		expected              int
	}{
		{"keyword", "label: \"Ada\"", "text", 3},
		{"member", "title} /", "name", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor := strings.Index(string(main.Source), tc.at)
			if cursor < 0 {
				t.Fatal("missing token")
			}
			refs, _, edit := renameAt(t, units, main.Filename, cursor+1, tc.replacement)
			if len(refs) != tc.expected || len(edit.Changes[uriFromPath(model.Filename)]) != 2 || len(edit.Changes[uriFromPath(main.Filename)]) != 1 {
				t.Fatalf("expected %d references to imported declaration: %v, edits %v", tc.expected, refs, edit.Changes)
			}
			updated := applyRename(t, units, edit)
			if !strings.Contains(string(updated[1].Source), "show(label: other.title)") {
				t.Fatalf("edited unrelated member or label: %s", updated[1].Source)
			}
		})
	}
}
