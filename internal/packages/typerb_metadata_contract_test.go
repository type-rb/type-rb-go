package packages

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/metadata"
	"github.com/type-rb/type-rb-go/internal/project"
)

// This corpus contains source inputs, canonical bytes and checksums rather than
// serialized Go values. Other implementations can consume the same contract.
func TestPackageMetadataContract(t *testing.T) {
	var corpus struct {
		Configs, Manifests, Locks []struct{ Name, Input, Canonical, Checksum string }
		Invalid                   []struct{ Kind, Name, Input, Error string }
	}
	data, err := os.ReadFile("testdata/metadata/contract.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	for _, vector := range corpus.Configs {
		t.Run("config/"+vector.Name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, project.ConfigName)
			if err := os.WriteFile(path, []byte(vector.Input), 0o644); err != nil {
				t.Fatal(err)
			}
			config, err := project.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			canonical, err := metadata.Canonical(map[string]any{"kind": "project-packages", "packages": requirementsModel(config.Packages)})
			if err != nil || string(canonical) != vector.Canonical {
				t.Fatalf("canonical = %s, %v; want %s", canonical, err, vector.Canonical)
			}
			checksum, err := typeRBConfigChecksum(config)
			if err != nil || checksum != vector.Checksum {
				t.Fatalf("checksum = %s, %v; want %s", checksum, err, vector.Checksum)
			}
		})
	}
	for _, vector := range corpus.Manifests {
		t.Run("manifest/"+vector.Name, func(t *testing.T) {
			root := t.TempDir()
			// The corpus may select a Unicode source directory.
			var input TypeRBManifest
			if err := metadata.Decode([]byte(vector.Input), &input, true); err != nil {
				t.Fatal(err)
			}
			if input.SourceDir == "" {
				input.SourceDir = "src"
			}
			if err := os.MkdirAll(filepath.Join(root, input.SourceDir), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, TypeRBManifestName), []byte(vector.Input), 0o644); err != nil {
				t.Fatal(err)
			}
			manifest, err := ReadTypeRBManifest(root)
			if err != nil {
				t.Fatal(err)
			}
			canonical, err := metadata.Canonical(map[string]any{"kind": "package-manifest", "manifest": manifestModel(manifest)})
			if err != nil || string(canonical) != vector.Canonical {
				t.Fatalf("canonical = %s, %v; want %s", canonical, err, vector.Canonical)
			}
			checksum, err := typeRBManifestChecksum(manifest)
			if err != nil || checksum != vector.Checksum {
				t.Fatalf("checksum = %s, %v; want %s", checksum, err, vector.Checksum)
			}
		})
	}
	for _, vector := range corpus.Locks {
		t.Run("lock/"+vector.Name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), TypeRBLockName)
			if err := os.WriteFile(path, []byte(vector.Input), 0o644); err != nil {
				t.Fatal(err)
			}
			lock, err := ReadTypeRBLock(path)
			if err != nil {
				t.Fatal(err)
			}
			canonical, err := metadata.Canonical(lockModel(lock))
			if err != nil || string(canonical) != vector.Canonical {
				t.Fatalf("canonical = %s, %v; want %s", canonical, err, vector.Canonical)
			}
		})
	}
	for _, vector := range corpus.Invalid {
		t.Run(vector.Kind+"/reject/"+vector.Name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "input.json")
			if vector.Kind == "manifest" {
				path = filepath.Join(root, TypeRBManifestName)
				if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, []byte(vector.Input), 0o644); err != nil {
				t.Fatal(err)
			}
			var err error
			switch vector.Kind {
			case "config":
				_, err = project.Load(path)
			case "manifest":
				_, err = ReadTypeRBManifest(root)
			case "lock":
				_, err = ReadTypeRBLock(path)
			default:
				t.Fatalf("unknown fixture kind %q", vector.Kind)
			}
			if err == nil {
				t.Fatal("invalid input accepted")
			}
			if vector.Error != "" && !strings.Contains(err.Error(), vector.Error) {
				t.Fatalf("got %v, want diagnostic containing %q", err, vector.Error)
			}
		})
	}
}
