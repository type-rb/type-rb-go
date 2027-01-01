package golang

import (
	"strings"
	"testing"
)

func TestAnalyzeGoBindingNamesRenamesOnlyImportCollisions(t *testing.T) {
	names := analyzeGoBindingNames(
		map[string]bool{"message": true, "strings": true},
		map[string]string{"strings": ""}, false,
	)
	if names["message"] != "" {
		t.Fatalf("ordinary binding was renamed to %q", names["message"])
	}
	if target := names["strings"]; !strings.HasPrefix(target, "__trbBinding_") {
		t.Fatalf("colliding binding target=%q", target)
	}
}

func TestAnalyzeGoBindingNamesUsesExplicitImportAliases(t *testing.T) {
	names := analyzeGoBindingNames(
		map[string]bool{"http": true, "nethttp": true, "sqlite": true},
		map[string]string{
			"net/http":           "nethttp",
			"modernc.org/sqlite": "_",
		}, false,
	)
	if names["http"] != "" {
		t.Fatalf("unused package base renamed binding to %q", names["http"])
	}
	if names["nethttp"] == "" {
		t.Fatal("explicit import alias did not reserve its generated identifier")
	}
	if names["sqlite"] != "" {
		t.Fatalf("blank import renamed binding to %q", names["sqlite"])
	}
}

func TestAnalyzeGoBindingNamesReservesPredeclaredGoIdentifiers(t *testing.T) {
	names := analyzeGoBindingNames(
		map[string]bool{"string": true, "len": true, "append": true, "message": true},
		nil, false,
	)
	for _, source := range []string{"string", "len", "append"} {
		if target := names[source]; !strings.HasPrefix(target, "__trbBinding_") {
			t.Errorf("binding %q has target %q", source, target)
		}
	}
	if names["message"] != "" {
		t.Fatalf("ordinary binding was renamed to %q", names["message"])
	}
}

func TestDebugGoBindingsPreserveFreeSourceIdentifiers(t *testing.T) {
	sources := map[string]bool{
		"saved_title": true, "料金": true,
		"strings": true, "len": true, "type": true, "predicate?": true, "_unused_name": true,
	}
	imports := map[string]string{"strings": ""}
	normal := analyzeGoBindingNames(sources, imports, false)
	debug := analyzeGoBindingNames(sources, imports, true)
	for _, name := range []string{"saved_title", "料金"} {
		if normal[name] != "" || debug[name] != name {
			t.Errorf("%q names in normal and debug output = %q, %q", name, normal[name], debug[name])
		}
	}
	for _, name := range []string{"strings", "len", "type", "predicate?", "_unused_name"} {
		if debug[name] != normal[name] {
			t.Errorf("unexpected debug name for %s: %q, normal mapping %q", name, debug[name], normal[name])
		}
	}
	// A legal spelling can also be an encoded target of another binding.
	unicodeTarget := goBindingIdentifier("料金")
	sources[unicodeTarget] = true
	if target := analyzeGoBindingNames(sources, imports, true)[unicodeTarget]; target == unicodeTarget {
		t.Errorf("reused an occupied identifier %q", target)
	}
}

func TestGoBindingNamesSeparateNormalizedCollisions(t *testing.T) {
	sources := map[string]bool{"saved_title": true, "savedTitle": true, "part__one": true, "part_one": true}
	for _, debug := range []bool{false, true} {
		names := analyzeGoBindingNames(sources, nil, debug)
		seen := map[string]string{}
		for source := range sources {
			target := names[source]
			if target == "" {
				target = goBindingIdentifier(source)
			}
			if other := seen[target]; other != "" {
				t.Fatalf("debug=%v: %q and %q both map to %q", debug, source, other, target)
			}
			seen[target] = source
			if (debug || source == "savedTitle") && target != source {
				t.Fatalf("debug=%v: expected %q, got %q", debug, source, target)
			}
		}
	}
}

func TestRequireSourceImportSeparatesEqualPackageBasenames(t *testing.T) {
	g := &generator{imports: map[string]string{}}
	first := g.requireSourceImport("example.com/application/jobs", "jobs")
	second := g.requireSourceImport("example.com/application/trb/jobs", "jobs")
	if first != "jobs" {
		t.Fatalf("first import alias=%q, want jobs", first)
	}
	if !strings.HasPrefix(second, "__trb_import_") || second == first {
		t.Fatalf("colliding import alias=%q", second)
	}
	if repeated := g.requireSourceImport("example.com/application/trb/jobs", "jobs"); repeated != second {
		t.Fatalf("resolved import alias changed from %q to %q", second, repeated)
	}
}
