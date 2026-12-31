package declarationadapterhost

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/packageextension"
)

func TestReadUsesStrictVersionedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "declarations.json")
	data := fmt.Sprintf(`{"protocolVersion":%d,"modules":{"ui":{"exports":{"Button":{"kind":"component","type":{"kind":"named","name":"ReactNode"}}}}}}`, packageextension.DeclarationAdapterProtocolVersion)
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	catalog, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Modules["ui"].Exports["Button"].Kind != "component" {
		t.Fatalf("unexpected declaration adapter catalog: %#v", catalog)
	}

	if err := os.WriteFile(path, []byte(data+` {}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil || !strings.Contains(err.Error(), "trailing JSON content") {
		t.Fatalf("expected trailing content diagnostic, got %v", err)
	}

	unknown := fmt.Sprintf(`{"protocolVersion":%d,"modules":{},"extraField":{}}`, packageextension.DeclarationAdapterProtocolVersion)
	if err := os.WriteFile(path, []byte(unknown), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil || !strings.Contains(err.Error(), `unknown field "extraField"`) {
		t.Fatalf("expected strict unknown-field diagnostic, got %v", err)
	}
}

func TestChecksumsIncludeModeIdentity(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "declarations.json")
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	checksums, err := Checksums([]Source{{Package: "github.com/acme/ui", Mode: "typescript", Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(checksums["github.com/acme/ui#typescript"], "sha256:") {
		t.Fatalf("unexpected declaration adapter checksums: %#v", checksums)
	}
}

func TestChecksumsRejectsIncompleteSourceIdentity(t *testing.T) {
	if _, err := Checksums([]Source{{Package: "provider"}}); err == nil || !strings.Contains(err.Error(), "requires a package, mode, and path") {
		t.Fatalf("expected incomplete source diagnostic, got %v", err)
	}
}
