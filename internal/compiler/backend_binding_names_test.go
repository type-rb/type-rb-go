package compiler

import (
	"os"
	"strings"
	"testing"
)

func TestGoProjectDebugBindingsKeepSourceNames(t *testing.T) {
	source := []byte(`def describe_text(first_word: String): String
	saved_title := first_word
	read_title := fn(): String
		return saved_title
	end
	return read_title()
end

def main()
	names := ["Ada"]
	names.each do |full_name|
		puts(describe_text(full_name))
	end
end
`)
	units := []SourceUnit{{Filename: "main.trb", ModulePath: "main", Package: "main", Source: source}}
	for _, debug := range []bool{false, true} {
		artifacts, err := CompileProject(units, Options{Mode: "go", GoModule: "example.com/names", GoDebugBindings: debug})
		if err != nil {
			t.Fatal(err)
		}
		out := string(artifacts[0].Output)
		for _, pair := range [][2]string{
			{"firstWord", "first_word"}, {"savedTitle", "saved_title"},
			{"readTitle", "read_title"}, {"fullName", "full_name"},
		} {
			want, avoid := pair[0], pair[1]
			if debug {
				want, avoid = avoid, want
			}
			if !strings.Contains(out, want) || strings.Contains(out, avoid) {
				t.Fatalf("debug=%v: expected %q without %q in\n%s", debug, want, avoid, out)
			}
		}
		if !strings.Contains(out, "DescribeText(") {
			t.Fatalf("debug=%v changed the exported callable name:\n%s", debug, out)
		}
	}
}

func TestGoCompiledLocalsWithSimilarNames(t *testing.T) {
	source := []byte(`def label(saved_title: String): String
	savedTitle := "Grace"
	part_one := saved_title.upcase()
	part__one := savedTitle
	return part_one + "/" + part__one
end

def main()
	puts(label("Ada"))
end
`)
	requireEffectRuntime(t, "go")
	for _, debug := range []bool{false, true} {
		artifact, err := CompileWithOptions("main.trb", source, Options{Mode: "go", Package: "main", GoDebugBindings: debug})
		if err != nil {
			t.Fatal(err)
		}
		if debug && !strings.Contains(string(artifact.Output), "saved_title") {
			t.Fatalf("lost source spelling in debug output:\n%s", artifact.Output)
		}
		if got := strings.TrimSpace(runConcurrentProbeArtifact(t, "go", artifact.Output)); got != "ADA/Grace" {
			t.Fatalf("debug=%v: got %q", debug, got)
		}
	}
}

func TestBackendReservedBindingNamesRunAcrossBackends(t *testing.T) {
	source, err := os.ReadFile("testdata/backend_binding_names.trb")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			runEffectSource(t, mode, "backend_binding_names.trb", source, "6\n23\n11\n14\n4\n3\n4\n3\n11\n7\n8")
		})
	}
}
