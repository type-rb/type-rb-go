package packages

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/metadata"
	"github.com/type-rb/type-rb-go/internal/project"
)

func TestMetadataInstallPreservesLockOnInvalidInput(t *testing.T) {
	root := t.TempDir()
	packageRoot := filepath.Join(root, "package")
	writeTestPackage(t, packageRoot, TypeRBManifest{Name: "github.com/acme/contracts", Version: "1.0.0"}, "record Message\nend\n")
	config := project.New(filepath.Join(root, "app"), "trb")
	config.Packages["acme/contracts"] = project.PackageRequirement{Path: "../package"}
	if _, err := ResolveTypeRBPackages(config, TypeRBResolveOptions{Offline: true}); err != nil {
		t.Fatal(err)
	}
	lockPath := TypeRBLockPath(config)
	original, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(packageRoot, TypeRBManifestName)
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, options := range []TypeRBResolveOptions{{}, {Offline: true}, {Frozen: true}} {
		if err := os.WriteFile(manifestPath, append(manifest, []byte(" null")...), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveTypeRBPackages(config, options); err == nil {
			t.Fatal("install accepted invalid manifest")
		}
		if got, err := os.ReadFile(lockPath); err != nil || !bytes.Equal(got, original) {
			t.Fatal("failed install replaced lock")
		}
	}
	if err := os.WriteFile(manifestPath, manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	invalid := bytes.Replace(original, []byte(`"formatVersion": 1`), []byte(`"formatVersion": 1, "unknown": true`), 1)
	if err := os.WriteFile(lockPath, invalid, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, options := range []TypeRBResolveOptions{{}, {Offline: true}, {Frozen: true}, {Update: true}} {
		if _, err := ResolveTypeRBPackages(config, options); err == nil {
			t.Fatalf("install accepted invalid lock with %+v", options)
		}
		if got, err := os.ReadFile(lockPath); err != nil || !bytes.Equal(got, invalid) {
			t.Fatal("failed install replaced invalid lock")
		}
	}
	config.Packages = nil
	if _, err := ResolveTypeRBPackages(config, TypeRBResolveOptions{}); err == nil {
		t.Fatal("install ignored invalid lock without direct dependencies")
	}
}

func TestManifestCommentsPreserveLocalLockButChangeGitContent(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "a&b")
	writeTestPackage(t, dir, TypeRBManifest{Name: "acme/contracts", Version: "1.0.0"}, "record Message\nend\n")
	config := project.New(filepath.Join(root, "app"), "trb")
	config.Packages["acme/contracts"] = project.PackageRequirement{Path: "../a&b"}
	if _, err := ResolveTypeRBPackages(config, TypeRBResolveOptions{}); err != nil {
		t.Fatal(err)
	}
	lock, err := os.ReadFile(TypeRBLockPath(config))
	if err != nil {
		t.Fatal(err)
	}
	content, err := directoryChecksum(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, TypeRBManifestName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append([]byte("// package\n"), data...), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := directoryChecksum(dir); err != nil || got == content {
		t.Fatalf("directory checksum after a comment edit = %q, %v", got, err)
	}
	for _, options := range []TypeRBResolveOptions{{Frozen: true, Offline: true}, {Update: true}} {
		if _, err := ResolveTypeRBPackages(config, options); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(TypeRBLockPath(config)); err != nil || !bytes.Equal(got, lock) {
			t.Fatalf("local lock changed after a comment edit with %+v: %s, %v", options, got, err)
		}
	}
}

func readMetadataManifest(t *testing.T, extra string) *TypeRBManifest {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := `{"formatVersion":1,"name":"github.com/acme/contracts","version":"1.0.0"` + extra + `}`
	if err := os.WriteFile(filepath.Join(root, TypeRBManifestName), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest, err := ReadTypeRBManifest(root)
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestManifestChecksumUsesAuthoredMeaning(t *testing.T) {
	omitted := readMetadataManifest(t, "")
	before, err := typeRBManifestChecksum(omitted)
	if err != nil {
		t.Fatal(err)
	}
	// Runtime target expansion is deliberately outside the authored model.
	omitted.Modes = append(omitted.Modes, "future")
	after, _ := typeRBManifestChecksum(omitted)
	if before != after {
		t.Fatal("runtime mode registry changed the manifest checksum")
	}
	defaults := readMetadataManifest(t, `,"sourceDir":"src","packages":{},"nativeDependencies":{"go":{}},"adapterTests":{}`)
	same, _ := typeRBManifestChecksum(defaults)
	if same != before {
		t.Fatal("stable defaults and empty maps changed the checksum")
	}
	a := readMetadataManifest(t, `,"modes":["go","ruby"]`)
	b := readMetadataManifest(t, `,"modes":["ruby","go"]`)
	aHash, _ := typeRBManifestChecksum(a)
	bHash, _ := typeRBManifestChecksum(b)
	if aHash != bHash || aHash == before {
		t.Fatal("explicit mode sets must ignore order and remain distinct from omission")
	}
	data, err := metadata.Canonical(map[string]any{"kind": "package-manifest", "manifest": manifestModel(defaults)})
	if err != nil || strings.Contains(string(data), `"modes"`) || !strings.Contains(string(data), `"nativeDependencies":{}`) {
		t.Fatalf("unexpected manifest model: %s, %v", data, err)
	}
}

func TestConfigChecksumNormalizesRequirements(t *testing.T) {
	a := &project.Config{Packages: map[string]project.PackageRequirement{"acme/contracts": {Version: "1.0.0"}}}
	b := &project.Config{Mode: "ruby", Root: "/different", Packages: map[string]project.PackageRequirement{}}
	var requirement project.PackageRequirement
	if err := metadata.Decode([]byte(`{"version":"1.0.0"}`), &requirement, false); err != nil {
		t.Fatal(err)
	}
	b.Packages["acme/contracts"] = requirement
	x, err := typeRBConfigChecksum(a)
	if err != nil {
		t.Fatal(err)
	}
	y, _ := typeRBConfigChecksum(b)
	if x != y {
		t.Fatal("equivalent requirement syntax or project environment changed the checksum")
	}
	data, _ := metadata.Canonical(map[string]any{"kind": "project-packages", "packages": requirementsModel(a.Packages)})
	if string(data) != `{"kind":"project-packages","packages":{"acme/contracts":{"version":"1.0.0"}}}` {
		t.Fatalf("unexpected normalized requirement: %s", data)
	}
	nilHash, _ := typeRBConfigChecksum(&project.Config{})
	emptyHash, _ := typeRBConfigChecksum(&project.Config{Packages: map[string]project.PackageRequirement{}})
	if nilHash != emptyHash {
		t.Fatal("omitted and empty package maps must have the same checksum")
	}
}

func TestLockWriterUsesCanonicalKeysAndEscaping(t *testing.T) {
	checksum := "sha256:" + strings.Repeat("a", 64)
	lock := &TypeRBLock{
		FormatVersion: 1, ConfigChecksum: checksum,
		Imports: map[string]string{"acme/contracts": "github.com/acme/contracts"},
		Packages: map[string]TypeRBLockedPackage{"github.com/acme/contracts": {
			Version: "1.0.0", Path: "vendor/<>&\u2028", ManifestChecksum: checksum,
		}},
	}
	path := filepath.Join(t.TempDir(), TypeRBLockName)
	if err := WriteTypeRBLock(path, lock); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "{\n  \"configChecksum\":") || !strings.Contains(string(data), "vendor/<>&\u2028") || !strings.HasSuffix(string(data), "}\n") {
		t.Fatalf("unexpected lock formatting: %s", data)
	}
	if _, err := ReadTypeRBLock(path); err != nil {
		t.Fatal(err)
	}
	if err := WriteTypeRBLock(path, lock); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(path)
	if string(data) != string(again) {
		t.Fatal("lock writing is not deterministic")
	}
}
