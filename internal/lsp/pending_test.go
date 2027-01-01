package lsp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/compiler"
)

// Hold analysis at the scheduler boundary so navigation, cancellation and
// subsequent keystrokes have a deterministic order without a timer.
func TestRequestsDuringBackgroundAnalysis(t *testing.T) {
	root := t.TempDir()
	entryPath := filepath.Join(root, "main.trb")
	helperPath := filepath.Join(root, "helper.trb")
	entry := "import { greet } from helper\n\ndef main()\n\tputs(greet())\nend\n"
	helper := "def greet(): String\n\treturn \"Hello\"\nend\n"
	doc := textDocumentIdentifier{URI: uriFromPath(entryPath)}
	point := documentPositionParams{TextDocument: doc, Position: positionAt([]byte(entry), strings.LastIndex(entry, "greet")+2)}
	var output bytes.Buffer
	s := New(Options{
		Mode: "go", Output: &output, BackgroundDiagnostics: true,
		Units: []compiler.SourceUnit{
			{Filename: entryPath, ModulePath: "main", Package: "main", Source: []byte(entry)},
			{Filename: helperPath, ModulePath: "helper", Package: "main", Source: []byte(helper)},
		},
		CompilerOptions: compiler.Options{Mode: "go", Package: "main", ModulePath: "main", GoModule: "example.com/lsp"},
	})
	send := func(method, id string, params any) {
		t.Helper()
		if _, err := s.handle(message{Method: method, ID: json.RawMessage(id), Params: rawParams(t, params)}); err != nil {
			t.Fatal(err)
		}
	}
	drain := func(ids ...string) map[string]map[string]json.RawMessage {
		t.Helper()
		got := map[string]map[string]json.RawMessage{}
		for _, frame := range decodeFrames(t, output.Bytes()) {
			if id := string(frame["id"]); id != "" {
				if got[id] != nil {
					t.Fatalf("duplicate response %s", id)
				}
				got[id] = frame
			}
		}
		for _, id := range ids {
			if got[id] == nil {
				t.Fatalf("missing response %s: %s", id, output.String())
			}
		}
		if len(got) != len(ids) {
			t.Fatalf("unexpected response: %s", output.String())
		}
		output.Reset()
		return got
	}
	analysis := func() diagnosticResult {
		t.Helper()
		select {
		case request := <-s.diagnostics.requests:
			return diagnosticResult{request: request, snapshot: s.compiler.Analyze()}
		default:
			t.Fatal("expected a pending analysis")
			return diagnosticResult{}
		}
	}
	send("textDocument/didOpen", "", didOpenParams{TextDocument: textDocumentItem{URI: doc.URI, Version: 1, Text: entry}})
	send("textDocument/definition", "1", point)
	send("textDocument/definition", `"1"`, point)
	send("textDocument/completion", "2", point)
	drain("2")
	send("$/cancelRequest", "", map[string]any{"id": "1"})
	cancelled := drain(`"1"`)
	var problem responseError
	if err := json.Unmarshal(cancelled[`"1"`]["error"], &problem); err != nil || problem.Code != -32800 {
		t.Fatalf("cancellation failed: %+v (%v)", problem, err)
	}
	send("$/cancelRequest", "", map[string]any{"id": "1"})
	if err := s.applyDiagnosticResult(analysis()); err != nil {
		t.Fatal(err)
	}
	var target location
	decodeResult(t, drain("1")["1"], &target)
	if target.URI != uriFromPath(helperPath) || target.Range.Start != (position{Character: 4}) {
		t.Fatalf("initial definition=%+v", target)
	}

	// Move the definition while leaving the requesting buffer unchanged.
	send("textDocument/didOpen", "", didOpenParams{TextDocument: textDocumentItem{URI: target.URI, Version: 2, Text: "\n" + helper}})
	send("textDocument/definition", "3", point)
	send("textDocument/typeDefinition", "8", point)
	send("textDocument/inlayHint", "9", inlayHintParams{TextDocument: doc, Range: &rangeValue{End: position{Line: 6}}})
	send("textDocument/references", "4", referenceParams{TextDocument: doc, Position: point.Position})
	outdated := analysis()
	drain()
	send("textDocument/didChange", "", didChangeParams{
		TextDocument:   versionedTextDocumentIdentifier{URI: target.URI, Version: 3},
		ContentChanges: []contentChange{{Text: "\n\n" + helper}},
	})
	for id, reply := range drain("3", "4", "8", "9") {
		if string(reply["result"]) != "null" {
			t.Fatalf("stale request %s returned %s", id, reply["result"])
		}
	}
	send("textDocument/definition", "5", point)
	send("textDocument/prepareRename", "6", point)
	send("textDocument/rename", "7", renameParams{TextDocument: doc, Position: point.Position, NewName: "welcome"})
	if err := s.applyDiagnosticResult(outdated); err != nil {
		t.Fatal(err)
	}
	drain()
	if err := s.applyDiagnosticResult(analysis()); err != nil {
		t.Fatal(err)
	}
	ready := drain("5", "6", "7")
	decodeResult(t, ready["5"], &target)
	var prepare prepareRenameResult
	decodeResult(t, ready["6"], &prepare)
	var edits workspaceEdit
	decodeResult(t, ready["7"], &edits)
	if target.Range.Start.Line != 2 || prepare.Placeholder != "greet" || len(edits.Changes) != 2 || len(edits.Changes[target.URI]) != 1 || edits.Changes[target.URI][0].Range.Start.Line != 2 {
		t.Fatalf("stale result: %+v %+v %+v", target, prepare, edits)
	}

	send("textDocument/didChange", "", didChangeParams{
		TextDocument:   versionedTextDocumentIdentifier{URI: doc.URI, Version: 4},
		ContentChanges: []contentChange{{Text: "def inspect(out: Date)\nend\n"}},
	})
	action := codeActionParams{TextDocument: doc, Range: rangeValue{End: position{Character: 22}}}
	send("textDocument/codeAction", "8", action)
	drain()
	if err := s.applyDiagnosticResult(analysis()); err != nil {
		t.Fatal(err)
	}
	var actions []codeAction
	decodeResult(t, drain("8")["8"], &actions)
	if len(actions) != 1 || actions[0].Title != "Add import for Date" {
		t.Fatalf("missing quick fix: %+v", actions)
	}
	send("textDocument/didClose", "", didCloseParams{TextDocument: doc})
	send("textDocument/definition", "9", point)
	send("shutdown", "10", nil)
	if got := drain("9", "10"); string(got["9"]["result"]) != "null" {
		t.Fatal("shutdown left a request unresolved")
	}
}

// A null reply retires an old range, but an unchanged caller will not
// request hints again until the server asks the editor to refresh them.
func TestSupersededInlayHintsRefreshUnchangedCallers(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.trb")
	helper := filepath.Join(root, "helper.trb")
	doc := textDocumentIdentifier{URI: uriFromPath(path)}
	source := "import { price } from helper\n\ndef main()\n\tvalue := price()\n\tputs(value)\nend\n"
	for _, scenario := range []string{"changed helper", "same type", "changed caller", "version only", "closed", "cancelled", "unsupported"} {
		t.Run(scenario, func(t *testing.T) {
			var output bytes.Buffer
			s := New(Options{
				Mode: "go", Output: &output, BackgroundDiagnostics: true,
				Units: []compiler.SourceUnit{
					{Filename: path, ModulePath: "main", Package: "main", Source: []byte(source)},
					{Filename: helper, ModulePath: "helper", Package: "main", Source: []byte("def price(): Integer\n return 1\nend\n")},
				},
				CompilerOptions: compiler.Options{Mode: "go", Package: "main", ModulePath: "main", GoModule: "example.com/lsp"},
			})
			s.refreshHints = scenario != "unsupported"
			send := func(method, id string, params any) {
				t.Helper()
				if _, err := s.handle(message{Method: method, ID: json.RawMessage(id), Params: rawParams(t, params)}); err != nil {
					t.Fatal(err)
				}
			}
			send("textDocument/didOpen", "", didOpenParams{TextDocument: textDocumentItem{URI: doc.URI, Version: 1, Text: source}})
			hints := inlayHintParams{TextDocument: doc, Range: &rangeValue{End: position{Line: 6}}}
			send("textDocument/inlayHint", "1", hints)
			if scenario == "cancelled" {
				send("$/cancelRequest", "", map[string]any{"id": 1})
			}
			text := "def price(): String\n return \"Ada\"\nend\n"
			if scenario == "same type" {
				text = "def price(): Integer\n return 2\nend\n"
			}
			send("textDocument/didOpen", "", didOpenParams{TextDocument: textDocumentItem{URI: uriFromPath(helper), Version: 1, Text: text}})
			frames := decodeFrames(t, output.Bytes())
			if len(frames) != 1 || string(frames[0]["id"]) != "1" {
				t.Fatalf("expected exactly one reply: %s", output.String())
			}
			if scenario == "cancelled" {
				if len(frames[0]["error"]) == 0 {
					t.Fatal("expected cancellation")
				}
			} else if string(frames[0]["result"]) != "null" {
				t.Fatalf("answered a stale request: %s", output.String())
			}
			output.Reset()
			if scenario == "closed" {
				send("textDocument/didClose", "", didCloseParams{TextDocument: doc})
			} else if scenario == "version only" {
				send("textDocument/didChange", "", didChangeParams{TextDocument: versionedTextDocumentIdentifier{URI: doc.URI, Version: 2}})
			} else if scenario == "changed caller" {
				send("textDocument/didChange", "", didChangeParams{
					TextDocument:   versionedTextDocumentIdentifier{URI: doc.URI, Version: 2},
					ContentChanges: []contentChange{{Text: "\n" + source}},
				})
			}
			if scenario == "changed helper" || scenario == "same type" {
				// Coalesce another helper change before delivering the analysis.
				send("textDocument/didChange", "", didChangeParams{
					TextDocument:   versionedTextDocumentIdentifier{URI: uriFromPath(helper), Version: 2},
					ContentChanges: []contentChange{{Text: "\n" + text}},
				})
			}
			select {
			case request := <-s.diagnostics.requests:
				if err := s.applyDiagnosticResult(diagnosticResult{request: request, snapshot: s.compiler.Analyze()}); err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatal("missing diagnostic request")
			}
			var want int
			if scenario == "changed helper" || scenario == "same type" {
				want = 1
			}
			if countMethod(decodeFrames(t, output.Bytes()), "workspace/inlayHint/refresh") != want {
				t.Fatalf("expected %d refreshes: %s", want, output.String())
			}
		})
	}
}
