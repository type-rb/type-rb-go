package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/project"
)

func TestCopyFilesPatterns(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	config := project.New(root, "ruby")
	config.SourceDir = "src"
	put := func(name, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name, want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("build", name))
		if err != nil || string(b) != want {
			t.Fatalf("%s: %q (%v), want %q", name, b, err, want)
		}
	}
	absent := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join("build", name)); !os.IsNotExist(err) {
				t.Fatalf("expected %s absent: %v", name, err)
			}
		}
	}
	build := func(wantError string, args ...string) {
		t.Helper()
		if err := config.Save(); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		c := CLI{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}
		status := c.Run(append([]string{"build"}, args...))
		if (status == 0) != (wantError == "") || !strings.Contains(stderr.String(), wantError) {
			t.Fatalf("args=%v, patterns=%v: status=%d stderr=%s", args, config.CopyFiles, status, stderr.String())
		}
	}
	put("src/a.trb", "def a(): Integer\n\treturn 1\nend\n")
	put("src/b.trb", "def b(): Integer\n\treturn 2\nend\n")
	put("public/base.css", "base")
	put("public/deep.css/theme.css", "\x00\xff")
	put("public/.hidden.css", "secret")
	put("public/.nested/theme.css", "secret")
	put("public/node_modules/theme.css", "ignored")
	put(".visible", "selected")
	put("note", "initial")
	build("")
	absent("public", "note", ".visible")
	config.CopyFiles = []string{"public/**/*.css", "public/*.css", "note", ".visible"}
	build("")
	read("public/base.css", "base")
	read("public/deep.css/theme.css", "\x00\xff")
	read(".visible", "selected")
	absent("public/.hidden.css", "public/.nested", "public/node_modules")
	put("note", "second")
	put("b.rb", "collision")
	for _, pattern := range []string{"missing", "public", "src/a.trb", "b.rb", "build/**"} {
		config.CopyFiles = []string{"note", pattern}
		build("copyFiles", "src/a.trb")
		read("note", "initial")
	}
	config.CopyFiles = []string{"note"}
	build("", "src/a.trb")
	read("note", "second")
	read("public/base.css", "base")
	put("build/public/base.css", "edited")
	if err := os.Chmod("build/.visible", 0600); err != nil {
		t.Fatal(err)
	}
	build("", "--no-copy", "src/a.trb")
	read("note", "second")
	build("", "--no-copy")
	read("public/base.css", "edited")
	read(".visible", "selected")
	absent("note", "public/deep.css/theme.css")
	for _, option := range []string{"--no-copy=true", "--no-copy=false", "--no-copy="} {
		build("--no-copy takes no value", option)
	}
	build("", "--out-dir", filepath.Join(t.TempDir(), "elsewhere"))
}

func TestCopyFilesValidation(t *testing.T) {
	for _, value := range []string{"42", `"public/**"`, "true", "null", "{}", "[null]", "[2]"} {
		var patterns project.CopyPatterns
		err := json.Unmarshal([]byte(value), &patterns)
		if err == nil || err.Error() != "copyFiles must be an array of strings" {
			t.Fatalf("expected copyFiles type error for %s: %v", value, err)
		}
	}
	c := project.New(t.TempDir(), "ruby")
	for _, bad := range []string{"", ".", "/a", "C:/x", "..", "a/../b", "a//b", "x/", "a**", "!a", "a?", "[a]", "node_modules/**", ".trb/**", ".git/a"} {
		c.CopyFiles = []string{bad}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "copyFiles") {
			t.Fatalf("expected invalid pattern %q: %v", bad, err)
		}
	}
}
