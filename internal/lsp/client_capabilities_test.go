package lsp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/compiler"
)

func TestFileURIPathRoundTrip(t *testing.T) {
	if uri := absoluteFileURI("C:/progress 95%/main.trb"); uri != "file:///C:/progress%2095%25/main.trb" {
		t.Errorf("drive letter became a URI authority: %q", uri)
	}
	root := t.TempDir()
	for _, folder := range []string{"space here", "春 🍐", "progress 95%", "a+b", "price#2", "literal %25", "%2F", "%20"} {
		path := filepath.Join(root, folder, "main.trb")
		uri := uriFromPath(path)
		if got, err := pathFromURI(uri); err != nil || got != path {
			t.Errorf("pathFromURI(%q) = %q, %v; want %q", uri, got, err, path)
		}
	}
	if _, err := pathFromURI("file:///bad%escape"); err == nil {
		t.Fatal("accepted a malformed escape")
	}
}

func TestClientDocumentEditsAndDefinitionFallback(t *testing.T) {
	root := filepath.Join(t.TempDir(), "progress 95%+")
	modelPath, mainPath := filepath.Join(root, "models", "user.trb"), filepath.Join(root, "main.trb")
	model := "record User\n\tname: String\nend\n"
	main := "import { User } from models/user\n\ndef label(user: User): String\n\treturn user.name\nend\n"
	// The client can escape a literal plus even though it need not do so.
	uri := strings.ReplaceAll(uriFromPath(mainPath), "+", "%2B")
	doc := textDocumentIdentifier{URI: uri}
	var output bytes.Buffer
	server := New(Options{
		Mode: "go", Output: &output,
		Units: []compiler.SourceUnit{
			{Filename: modelPath, ModulePath: "models/user", Package: "main", Source: []byte(model)},
			{Filename: mainPath, ModulePath: "main", Package: "main", Source: []byte(main)},
		},
		CompilerOptions: compiler.Options{Mode: "go", Package: "main", ModulePath: "main", GoModule: "example.com/lsp"},
	})
	request := func(method string, params any, result any) {
		t.Helper()
		output.Reset()
		if _, err := server.handle(message{ID: json.RawMessage("1"), Method: method, Params: rawParams(t, params)}); err != nil {
			t.Fatal(err)
		}
		frames := decodeFrames(t, output.Bytes())
		if len(frames) != 1 || string(frames[0]["id"]) != "1" {
			t.Fatalf("unexpected response to %s: %s", method, output.String())
		}
		decodeResult(t, frames[0], result)
	}
	request("initialize", json.RawMessage(`{"capabilities":{"workspace":{"workspaceEdit":{"documentChanges":true}}}}`), new(initializeResult))
	if err := server.open(textDocumentItem{URI: uri, Text: main, Version: 0}); err != nil {
		t.Fatal(err)
	}
	// A duplicate version, including zero, must not overwrite the open text.
	if err := server.change(didChangeParams{
		TextDocument:   versionedTextDocumentIdentifier{URI: uri, Version: 0},
		ContentChanges: []contentChange{{Text: ""}},
	}); err != nil {
		t.Fatal(err)
	}
	if got := string(server.documents[mainPath].source); got != main {
		t.Fatalf("duplicate version zero replaced the buffer with %q", got)
	}
	var target location
	request("textDocument/definition", documentPositionParams{TextDocument: doc, Position: position{Character: 23}}, &target)
	if target.URI != uriFromPath(modelPath) {
		t.Fatalf("client did not opt in to definition links: %#v", target)
	}

	// Use the wire representation to distinguish null from a missing version.
	type edit struct {
		Changes   json.RawMessage `json:"changes"`
		Documents []struct {
			Document struct {
				URI     string          `json:"uri"`
				Version json.RawMessage `json:"version"`
			} `json:"textDocument"`
			Edits []textEdit `json:"edits"`
		} `json:"documentChanges"`
	}
	var rename edit
	request("textDocument/rename", renameParams{TextDocument: doc, Position: position{Line: 3, Character: 14}, NewName: "display_name"}, &rename)
	if rename.Changes != nil || len(rename.Documents) != 2 {
		t.Fatalf("expected two versioned document edits: %+v", rename)
	}
	for i, change := range rename.Documents {
		wantURI, wantVersion := uri, "0"
		if i == 1 {
			wantURI, wantVersion = uriFromPath(modelPath), "null"
		}
		if change.Document.URI != wantURI || string(change.Document.Version) != wantVersion || len(change.Edits) != 1 || change.Edits[0].NewText != "display_name" {
			t.Fatalf("document edit %d: %+v", i, change)
		}
	}
	for _, tc := range []struct {
		version         int
		source, newText string
	}{
		{3, "import trb/std/math\n\ndef main()\n\treturn\nend\n", ""},
		{51, "def inspect(out: Date)\nend\n", "import { Date } from trb/std/time\n"},
	} {
		output.Reset()
		if err := server.change(didChangeParams{
			TextDocument:   versionedTextDocumentIdentifier{URI: uri, Version: tc.version},
			ContentChanges: []contentChange{{Text: tc.source}},
		}); err != nil {
			t.Fatal(err)
		}
		diagnosed := false
		for _, frame := range decodeFrames(t, output.Bytes()) {
			var diagnostics publishDiagnosticsParams
			decodeParamsFrame(t, frame, &diagnostics)
			if diagnostics.URI == uri && diagnostics.Version != nil && *diagnostics.Version == tc.version && len(diagnostics.Diagnostics) > 0 {
				diagnosed = true
			}
		}
		if !diagnosed {
			t.Fatalf("no current diagnostics for %q: %s", uri, output.String())
		}
		// A late change from version zero must not roll back diagnostics or edits.
		if err := server.change(didChangeParams{
			TextDocument:   versionedTextDocumentIdentifier{URI: uri, Version: 0},
			ContentChanges: []contentChange{{Text: main}},
		}); err != nil {
			t.Fatal(err)
		}
		var actions []struct {
			Edit edit `json:"edit"`
		}
		request("textDocument/codeAction", codeActionParams{TextDocument: doc, Range: rangeValue{End: position{Character: 22}}}, &actions)
		if len(actions) != 1 || actions[0].Edit.Changes != nil || len(actions[0].Edit.Documents) != 1 {
			t.Fatalf("expected one versioned quick fix: %s", output.String())
		}
		change := actions[0].Edit.Documents[0]
		if change.Document.URI != uri || string(change.Document.Version) != string(rawParams(t, tc.version)) || len(change.Edits) != 1 || change.Edits[0].NewText != tc.newText {
			t.Fatalf("version %d: unexpected quick fix %s", tc.version, output.String())
		}
	}

	output.Reset()
	if err := server.close(uri); err != nil {
		t.Fatal(err)
	}
	for _, frame := range decodeFrames(t, output.Bytes()) {
		var cleared publishDiagnosticsParams
		decodeParamsFrame(t, frame, &cleared)
		if cleared.URI == uri && len(cleared.Diagnostics) == 0 {
			return
		}
	}
	t.Fatalf("did not clear diagnostics for the client's exact URI: %s", output.String())
}

func TestServerIgnoresNonFileNotifications(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.trb")
	var output bytes.Buffer
	s := New(Options{
		Mode: "go", Output: &output,
		Units:           []compiler.SourceUnit{{Filename: path, ModulePath: "main", Package: "main", Source: []byte("def main()\nend\n")}},
		CompilerOptions: compiler.Options{Mode: "go", GoModule: "example.com/lsp"},
	})
	for _, uri := range []string{"untitled:hello.trb", "file:///bad%escape"} {
		doc := textDocumentIdentifier{URI: uri}
		for _, event := range []message{
			{Method: "textDocument/didOpen", Params: rawParams(t, didOpenParams{TextDocument: textDocumentItem{URI: uri, Version: 1}})},
			{Method: "textDocument/didChange", Params: rawParams(t, didChangeParams{TextDocument: versionedTextDocumentIdentifier{URI: uri, Version: 2}})},
			{Method: "textDocument/didSave", Params: rawParams(t, didSaveParams{TextDocument: doc})},
			{Method: "textDocument/didClose", Params: rawParams(t, didCloseParams{TextDocument: doc})},
		} {
			if exit, err := s.handle(event); exit || err != nil {
				t.Fatalf("%s(%q) stopped the server: %v", event.Method, uri, err)
			}
		}
	}
	if len(s.documents) != 0 || output.Len() != 0 {
		t.Fatalf("unexpected document or notification: %v / %s", s.documents, output.String())
	}
	if err := s.changeWorkspaceFiles(didChangeWatchedFilesParams{Changes: []fileEvent{
		{URI: "untitled:hello.trb", Type: fileChangeCreated},
		{URI: uriFromPath(path), Type: fileChangeDeleted},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.base[path]; ok {
		t.Fatal("the non-file event hid a valid file change in the same batch")
	}
}
