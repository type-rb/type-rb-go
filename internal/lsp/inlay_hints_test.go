package lsp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/compiler"
)

func TestServerInlayHints(t *testing.T) {
	const helper = "def greet(): String\n return \"Ada\"\nend\n"
	const source = `import { greet } from helper

def main()
 name := greet()
 mut count := 0
 label: String := name
 names := ["📚", label].map { |item| item.upcase() }
 names.each do |text|
  count += 1
  puts(text)
 end
 puts(count)
end

def show(entry: Integer | String): String
 case entry
 when String(text)
  return text
 when Integer(_)
  return "integer"
 end
end
`
	root := t.TempDir()
	mainPath, helperPath := filepath.Join(root, "main.trb"), filepath.Join(root, "helper.trb")
	doc := textDocumentIdentifier{URI: uriFromPath(mainPath)}
	var output bytes.Buffer
	s := New(Options{
		Mode: "go", Output: &output,
		Units: []compiler.SourceUnit{
			{Filename: mainPath, ModulePath: "main", Package: "main", Source: []byte(source)},
			{Filename: helperPath, ModulePath: "helper", Package: "main", Source: []byte(helper)},
		},
		CompilerOptions: compiler.Options{Mode: "go", Package: "main", ModulePath: "main", GoModule: "example.com/lsp"},
	})
	send := func(method, id string, params any) []map[string]json.RawMessage {
		t.Helper()
		output.Reset()
		if _, err := s.handle(message{Method: method, ID: json.RawMessage(id), Params: rawParams(t, params)}); err != nil {
			t.Fatal(err)
		}
		return decodeFrames(t, output.Bytes())
	}
	var init initializeParams
	init.Capabilities.Workspace.InlayHint.RefreshSupport = true
	var result initializeResult
	decodeResult(t, send("initialize", "1", init)[0], &result)
	if !result.Capabilities.InlayHintProvider {
		t.Fatal("inlay hint provider missing")
	}
	send("textDocument/didOpen", "", didOpenParams{TextDocument: textDocumentItem{URI: doc.URI, Version: 1, Text: source}})
	if snapshot := s.currentSnapshot(); snapshot.HasErrors() {
		t.Fatalf("invalid source: %v", snapshot.Diagnostics)
	}
	check := func(r rangeValue, want ...inlayHint) {
		t.Helper()
		var hints []inlayHint
		frames := send("textDocument/inlayHint", "2", inlayHintParams{TextDocument: doc, Range: &r})
		decodeResult(t, frames[0], &hints)
		if hints == nil || !slices.Equal(hints, want) {
			t.Fatalf("hints = %+v, want %+v", hints, want)
		}
	}
	all := rangeValue{End: position{Line: 100}}
	item := inlayHint{position{6, 35}, ": String", 1}
	check(all, inlayHint{position{3, 5}, ": String", 1}, inlayHint{position{4, 10}, ": Integer", 1},
		inlayHint{position{6, 6}, ": Array<String>", 1}, item,
		inlayHint{position{7, 20}, ": String", 1}, inlayHint{position{16, 17}, ": String", 1})
	check(rangeValue{Start: item.Position, End: position{7, 20}}, item)
	check(rangeValue{Start: item.Position, End: item.Position})
	for _, invalid := range []any{nil, rangeValue{Start: position{Line: -1}},
		rangeValue{Start: position{Line: 2}, End: position{Line: 1}},
		map[string]any{"end": position{Line: 4}},
		map[string]any{"start": position{}, "end": map[string]int{"line": 4}},
	} {
		var problem responseError
		reply := send("textDocument/inlayHint", "3", map[string]any{"textDocument": doc, "range": invalid})[0]
		if err := json.Unmarshal(reply["error"], &problem); err != nil || problem.Code != -32602 {
			t.Fatalf("invalid range accepted: %s", output.String())
		}
	}

	// A change to an imported function affects the unchanged caller. A
	// type error elsewhere must not bring back the last successful hints.
	edit := func(uri string, version int, source string, wantRefresh bool) {
		t.Helper()
		frames := send("textDocument/didChange", "", didChangeParams{
			TextDocument:   versionedTextDocumentIdentifier{URI: uri, Version: version},
			ContentChanges: []contentChange{{Text: source}},
		})
		var refresh string
		for _, f := range frames {
			if string(f["method"]) == `"workspace/inlayHint/refresh"` {
				if refresh != "" || len(f["id"]) == 0 {
					t.Fatalf("invalid refresh: %s", output.String())
				}
				refresh = string(f["id"])
			}
		}
		if wantRefresh != (refresh != "") {
			t.Fatalf("want refresh=%v, got %s", wantRefresh, output.String())
		}
		if refresh != "" && len(send("", refresh, nil)) != 0 {
			t.Fatal("responded to a client reply")
		}
	}
	uri := uriFromPath(helperPath)
	send("textDocument/didOpen", "", didOpenParams{TextDocument: textDocumentItem{URI: uri, Version: 1, Text: helper}})
	saved := source
	send("textDocument/didSave", "", didSaveParams{TextDocument: doc, Text: &saved})
	edit(uri, 2, "\n"+helper, false)
	edit(uri, 3, "def greet(): Integer\n return 1\nend\n", true)
	check(rangeValue{End: position{Line: 4}}, inlayHint{position{3, 5}, ": Integer", 1})
	edit(uri, 4, helper, true)
	check(rangeValue{End: position{Line: 4}}, inlayHint{position{3, 5}, ": String", 1})
	edit(doc.URI, 2, strings.Replace(source, "name := greet()", "name := missing()", 1), false)
	check(rangeValue{End: position{Line: 4}})
	edit(doc.URI, 3, "def main()\n name := \n", false)
	check(all)
}
