package lsp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/compiler"
)

func TestEditorReadsCurrentProjectSignatures(t *testing.T) {
	const valid = "def greet(name: String): String\n\treturn name\nend\n"
	const changed = "def greet(number: Integer, title: String): Integer\n\treturn missing(number)\nend\n"
	for _, tc := range []struct{ path, module, binding, name string }{
		{"helper", "helper", "greet", "greet"},
		{"./helper.trb", "helper", "greet as welcome", "welcome"},
		{"helper", "helper/index", "greet", "greet"},
		{"helper/index.trb", "helper/index", "greet as welcome", "welcome"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			root := t.TempDir()
			entry := filepath.Join(root, "main.trb")
			helper := filepath.Join(root, filepath.FromSlash(tc.module)+".trb")
			source := "import { " + tc.binding + " } from \"" + tc.path + "\"\n\ndef main()\n\tlabel := " + tc.name + "(\"Ada\")\n\tputs(label.upcase())\nend\n"
			var output bytes.Buffer
			s := New(Options{
				Mode: "go", Output: &output, BackgroundDiagnostics: true,
				Units: []compiler.SourceUnit{
					{Filename: entry, ModulePath: "main", Package: "main", Source: []byte(source)},
					{Filename: helper, ModulePath: tc.module, Package: "main", Source: []byte(valid)},
					{Filename: filepath.Join(root, "other.trb"), ModulePath: "other", Package: "main", Source: []byte("def greet(flag: Boolean): Boolean\n\treturn flag\nend\n")},
				},
				CompilerOptions: compiler.Options{Mode: "go", Package: "main", ModulePath: "main", GoModule: "example.com/editor"},
			})
			// Deliver the scheduled result only after testing the still-pending edit.
			analyze := func() {
				t.Helper()
				select {
				case request := <-s.diagnostics.requests:
					if err := s.applyDiagnosticResult(diagnosticResult{request: request, snapshot: s.compiler.Analyze()}); err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatal("missing analysis request")
				}
			}
			if err := s.open(textDocumentItem{URI: uriFromPath(entry), Version: 1, Text: source}); err != nil {
				t.Fatal(err)
			}
			analyze()
			if snapshot := s.currentSnapshot(); snapshot.HasErrors() {
				t.Fatal(snapshot.Diagnostics)
			}
			query := func(method string, offset int, result any) {
				t.Helper()
				output.Reset()
				point := documentPositionParams{TextDocument: textDocumentIdentifier{URI: uriFromPath(entry)}, Position: positionAt([]byte(source), offset)}
				if _, err := s.handle(message{Method: "textDocument/" + method, ID: json.RawMessage("1"), Params: rawParams(t, point)}); err != nil {
					t.Fatal(err)
				}
				frames := decodeFrames(t, output.Bytes())
				if len(frames) != 1 {
					t.Fatal(output.String())
				}
				decodeResult(t, frames[0], result)
			}
			check := func(stage, want, typ string) {
				t.Helper()
				start := strings.LastIndex(source, tc.name+"(")
				var hover, variable hoverResult
				var help signatureHelpResult
				var list, members completionList
				query("hover", start+1, &hover)
				query("signatureHelp", start+len(tc.name)+1, &help)
				query("completion", start+3, &list)
				query("hover", strings.Index(source, "label.up")+1, &variable)
				query("completion", strings.Index(source, "upcase")+3, &members)
				var tip, detail string
				if len(help.Signatures) > 0 {
					tip = help.Signatures[0].Label
				}
				for _, item := range list.Items {
					if item.Label == tc.name {
						detail = item.Detail
						if len(item.AdditionalTextEdits) > 0 {
							t.Errorf("%s: offered a new import for %s", stage, tc.name)
						}
					}
				}
				if want != "" {
					if !strings.Contains(hover.Contents.Value, want) || tip != want || detail != want {
						t.Errorf("%s: hover=%q, signature=%q, completion=%q, want %q", stage, hover.Contents.Value, tip, detail, want)
					}
					if !strings.Contains(variable.Contents.Value, "label: "+typ) {
						t.Errorf("%s: result binding %q, want %s", stage, variable.Contents.Value, typ)
					}
				} else if tip != "" || strings.Contains(hover.Contents.Value, "greet(") || strings.Contains(detail, "greet(") {
					t.Errorf("%s: stale function %q %q %q", stage, hover.Contents.Value, tip, detail)
				}
				hasUpper := false
				for _, item := range members.Items {
					if item.Label == "upcase" {
						hasUpper = true
					}
				}
				if hasUpper != (typ == "String") {
					t.Errorf("%s: upcase offered=%v for %s", stage, hasUpper, typ)
				}
			}
			const original = "greet(name: String): String"
			const modified = "greet(number: Integer, title: String): Integer"
			check("initial", original, "String")
			if err := s.open(textDocumentItem{URI: uriFromPath(helper), Version: 1, Text: changed}); err != nil {
				t.Fatal(err)
			}
			check("pending", modified, "Integer")
			analyze()
			check("changed", modified, "Integer")
			for index, text := range []string{strings.Replace(changed, "greet", "other", 1), changed + valid, valid} {
				if err := s.change(didChangeParams{TextDocument: versionedTextDocumentIdentifier{URI: uriFromPath(helper), Version: index + 2}, ContentChanges: []contentChange{{Text: text}}}); err != nil {
					t.Fatal(err)
				}
				if index < 2 {
					stage := []string{"removed", "ambiguous"}[index]
					check("pending "+stage, "", "")
					analyze()
					check(stage, "", "")
				} else {
					check("restoring", original, "String")
					analyze()
					check("restored", original, "String")
				}
			}
			// The caller changes its binding while both potential providers
			// remain unchanged. Its old typed local must not escape the edit.
			source = strings.Replace(source, "\""+tc.path+"\"", "\"other\"", 1)
			if err := s.change(didChangeParams{TextDocument: versionedTextDocumentIdentifier{URI: uriFromPath(entry), Version: 2}, ContentChanges: []contentChange{{Text: source}}}); err != nil {
				t.Fatal(err)
			}
			check("switching import", "greet(flag: Boolean): Boolean", "Boolean")
			analyze()
			check("different import", "greet(flag: Boolean): Boolean", "Boolean")
		})
	}
}
