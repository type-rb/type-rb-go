package compilerservice

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/languageservice"
)

func TestVerifyImportUsesOneUnsavedGeneration(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "main.trb")
	unit := compiler.SourceUnit{Filename: filename, ModulePath: "main", Package: "main", Source: []byte("def main()\nend\n")}
	service := New([]compiler.SourceUnit{unit}, compiler.Options{Mode: "go", GoModule: "example.com/editor"})
	if service.Analyze().HasErrors() {
		t.Fatal("invalid base program")
	}
	source := "def main()\n\tputs(Date.new(2025, 1, 2).year())\n\tmissing()\nend\n"
	unit.Source = []byte(source)
	service.SetDocument(unit)
	snapshot := service.Analyze()
	if !snapshot.Stale || !snapshot.HasErrors() {
		t.Fatalf("expected unresolved names: %+v", snapshot.Diagnostics)
	}
	use := strings.Index(source, "Date")
	edit := languageservice.TextEdit{NewText: "import { Date } from trb/std/time\n"}
	if !service.VerifyImport(snapshot, filename, use, edit) {
		t.Fatalf("unrelated diagnostics should not block a fix: %+v", snapshot.Diagnostics)
	}
	if service.VerifyImport(snapshot, filename, use, languageservice.TextEdit{NewText: "import trb/std/path\n"}) {
		t.Fatal("accepted a change that leaves Date unresolved")
	}
	if service.VerifyImport(snapshot, filename, len(source), edit) || service.VerifyImport(snapshot, "absent.trb", use, edit) {
		t.Fatal("accepted an edit outside the document")
	}
	replacement := edit
	replacement.Range.End = 1
	if service.VerifyImport(snapshot, filename, use, replacement) {
		t.Fatal("accepted an edit that removes existing text")
	}
	after := service.Analyze()
	if content, ok := after.Source(filename); !ok || string(content) != source || service.Generation() != snapshot.Version || len(after.Diagnostics) != len(snapshot.Diagnostics) {
		t.Fatalf("import trial affected the live snapshot: %q, %+v", content, after.Diagnostics)
	}
	unit.Source = []byte(source + "# new overlay\n")
	service.SetDocument(unit)
	if service.VerifyImport(snapshot, filename, use, edit) {
		t.Fatal("accepted a fix for an older generation")
	}
}

func TestInterpolationNavigationCannotPublishAMaskedSource(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "main.trb")
	unit := compiler.SourceUnit{Filename: filename, ModulePath: "main", Package: "main"}
	service := New(nil, compiler.Options{Mode: "go", GoModule: "example.com/editor"})
	const body = "def main()\n\tname := \"Ada\"\n\tputs(\"📚 #{name.}\")\nend\n"
	unit.Source = []byte(body)
	service.SetDocument(unit)
	snapshot := service.Analyze()
	if len(snapshot.Diagnostics) != 1 || snapshot.Diagnostics[0].Code != diagnostic.SyntaxError || snapshot.Stale || len(snapshot.Artifacts) != 0 {
		t.Fatalf("unexpected cold snapshot: %+v", snapshot.Diagnostics)
	}
	if _, ok := snapshot.Context("main"); ok {
		t.Fatal("trial published a checked context")
	}
	if source, ok := snapshot.Source(filename); !ok || string(source) != body {
		t.Fatalf("source changed during navigation: %q", source)
	}
	if hints := snapshot.NavigationContext("main").TypeHints(filename, body); len(hints) != 1 || hints[0].Type != "String" {
		t.Fatalf("missing hint in a new document: %v", hints)
	}

	// Establish a good snapshot, then change the receiver and its location.
	unit.Source = []byte(strings.Replace(body, "name.", "name.upcase()", 1))
	service.SetDocument(unit)
	good := service.Analyze()
	if good.HasErrors() || len(good.Artifacts) == 0 {
		t.Fatalf("could not restore document: %v", good.Diagnostics)
	}
	updated := "\n" + strings.Replace(body, "\"Ada\"", "12", 1)
	unit.Source = []byte(updated)
	service.SetDocument(unit)
	current := service.Analyze()
	if !current.Stale || !current.HasErrors() || len(current.Artifacts) == 0 || current.Artifacts[0] != good.Artifacts[0] {
		t.Fatal("navigation replaced the last good snapshot")
	}
	hints := current.NavigationContext("main").TypeHints(filename, updated)
	if len(hints) != 1 || hints[0].Type != "Integer" || hints[0].Offset != strings.Index(updated, "name :=")+4 {
		t.Fatalf("stale hints after edit: %+v", hints)
	}

	// Deleting the outer closing parenthesis must not publish the
	// temporary parse or change the input held by the editor.
	open := strings.Replace(updated, `")`, `"`, 1)
	unit.Source = []byte(open)
	service.SetDocument(unit)
	current = service.Analyze()
	if !current.Stale || !current.HasErrors() || len(current.Artifacts) == 0 || current.Artifacts[0] != good.Artifacts[0] {
		t.Fatal("navigation replaced the last good snapshot for an open call")
	}
	if source, ok := current.Source(filename); !ok || string(source) != open {
		t.Fatalf("source changed during navigation: %q", source)
	}
	if hints := current.NavigationContext("main").TypeHints(filename, open); len(hints) != 1 || hints[0].Type != "Integer" {
		t.Fatalf("missing current hint in an open call: %v", hints)
	}
}

func TestCheckedClassFieldsAndMethodsKeepSeparateReferences(t *testing.T) {
	source := `class Person
	@name: String
	def initialize(name: String)
		@name = name
	end
	def self.name(): String
		return "person"
	end
	def label(): String
		return "🍐 #{@name}" + self.name + Person.name()
	end
end

def main()
	person := Person.new("Ada")
	puts(person.name)
	puts(Person.name())
end
`
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "main.trb")
			unit := compiler.SourceUnit{Filename: filename, ModulePath: "main", Package: "main", Source: []byte(source)}
			service := New([]compiler.SourceUnit{unit}, compiler.Options{Mode: mode, GoModule: "example.com/editor"})
			snapshot := service.Analyze()
			if snapshot.HasErrors() {
				t.Fatalf("unexpected diagnostics: %+v", snapshot.Diagnostics)
			}
			context, _ := snapshot.Context(unit.ModulePath)
			doc := languageservice.SemanticDocument{Path: filename, Source: source, Mode: mode, Context: context}
			for _, uses := range [][]string{
				{"@name:", "@name =", "@name}", "self.name +", "person.name)"},
				{"def self.name()", "+ Person.name()", "puts(Person.name()"},
				{"(name:", "= name"},
			} {
				for _, use := range uses {
					if !strings.Contains(source, use) {
						t.Fatalf("missing test marker %q", use)
					}
					offset := strings.Index(source, use) + strings.Index(use, "name")
					request := languageservice.SemanticRequest{Path: filename, Source: source, Cursor: offset + 1, Mode: mode, Context: context}
					refs, ok := languageservice.References(request, []languageservice.SemanticDocument{doc}, true)
					if !ok || len(refs) != len(uses) {
						t.Fatalf("%q references = %+v, want %v", use, refs, uses)
					}
					for i, ref := range refs {
						want := strings.Index(source, uses[i]) + strings.Index(uses[i], "name")
						if ref.Range.Start != want || ref.Range.End != want+len("name") {
							t.Fatalf("%q reference %d = %+v, want %q at %d", use, i, ref, uses[i], want)
						}
					}
					if use == uses[0] && !service.VerifyRename(snapshot, refs, "display_name") {
						t.Fatalf("could not rename %q independently", use)
					}
				}
			}
		})
	}
}

func TestCheckedInheritedFieldBelongsToItsDeclaringClass(t *testing.T) {
	source := `class Root
	readonly @label: String := "ok"
end
class Middle < Root
end
class Leaf < Middle
	def text(): String
		return self.label
	end
end
class Other
	readonly @label: String := "other"
end

def main()
	puts(Leaf.new().label)
	puts(Other.new().label)
end
`
	filename := filepath.Join(t.TempDir(), "main.trb")
	unit := compiler.SourceUnit{Filename: filename, ModulePath: "main", Package: "main", Source: []byte(source)}
	service := New([]compiler.SourceUnit{unit}, compiler.Options{Mode: "go", GoModule: "example.com/editor"})
	snapshot := service.Analyze()
	if snapshot.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", snapshot.Diagnostics)
	}
	context, _ := snapshot.Context(unit.ModulePath)
	request := languageservice.SemanticRequest{Path: filename, Source: source, Cursor: strings.Index(source, "self.label") + len("self.la"), Mode: "go", Context: context}
	document := languageservice.SemanticDocument{Path: filename, Source: source, Mode: "go", Context: context}
	refs, ok := languageservice.References(request, []languageservice.SemanticDocument{document}, true)
	if !ok || len(refs) != 3 || refs[0].Range.Start != strings.Index(source, "@label")+1 || refs[2].Range.Start != strings.Index(source, "Leaf.new().label")+len("Leaf.new().") || !service.VerifyRename(snapshot, refs, "title") {
		t.Fatalf("expected the inherited field and its two reads, got %+v", refs)
	}
}

func TestImportedInheritedMembersRetainTheirDeclaringModule(t *testing.T) {
	root := t.TempDir()
	unit := func(module, source string) compiler.SourceUnit {
		return compiler.SourceUnit{Filename: filepath.Join(root, module+".trb"), ModulePath: module, Source: []byte(source), Package: "main"}
	}
	base := func(member string) string {
		return "class Base\n	def " + member + "(): String\n		return \"hello\"\n	end\n	def self.root(): String\n		return \"base\"\n	end\nend\n"
	}
	child := "class Child < Base\nend\n"
	source := `import { Child as One } from first
import { Child as Two } from second

def main()
	one := One.new()
	two := Two.new()
	puts(one.first_text())
	puts(two.other_text())
	puts(One.root())
	puts(Two.root())
end
`
	units := []compiler.SourceUnit{
		unit("main", source), unit("first", base("first_text")+child),
		unit("second", "import { Base as Parent } from parents\n\nclass Child < Parent\nend\n"), unit("parents", base("other_text")),
	}
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			service := New(units, compiler.Options{Mode: mode, ModulePath: "main", Package: "main", GoModule: "example.com/members"})
			snapshot := service.Analyze()
			if snapshot.HasErrors() {
				t.Fatalf("unexpected diagnostics: %+v", snapshot.Diagnostics)
			}
			var documents []languageservice.SemanticDocument
			for _, unit := range units {
				context, _ := snapshot.Context(unit.ModulePath)
				documents = append(documents, languageservice.SemanticDocument{Path: unit.Filename, Source: string(unit.Source), Mode: mode, Context: context})
			}
			context := documents[0].Context
			for _, tc := range []struct{ prefix, name, wrong, owner string }{
				{"one.", "first_text", "other_text", "first"}, {"two.", "other_text", "first_text", "parents"},
				{"One.", "root", "first_text", "first"}, {"Two.", "root", "other_text", "parents"},
			} {
				at := strings.Index(source, tc.prefix+tc.name) + len(tc.prefix)
				items := languageservice.Complete(languageservice.CompletionRequest{Source: source, Cursor: at, Context: context, Mode: mode})
				found := false
				for _, item := range items {
					if item.Label == tc.wrong {
						t.Errorf("unexpected %s%s", tc.prefix, item.Label)
					}
					found = found || item.Label == tc.name
				}
				if !found {
					t.Errorf("missing %s%s", tc.prefix, tc.name)
				}
				request := languageservice.SemanticRequest{Path: units[0].Filename, Source: source, Cursor: at + 1, Context: context, Mode: mode}
				definition, ok := languageservice.Definition(request)
				if !ok || definition.Path != filepath.Join(root, tc.owner+".trb") {
					t.Errorf("%s%s definition = %+v, want %s", tc.prefix, tc.name, definition, tc.owner)
				}
				refs, ok := languageservice.References(request, documents, true)
				if !ok || len(refs) != 2 || !service.VerifyRename(snapshot, refs, "title") {
					t.Errorf("%s%s references = %+v", tc.prefix, tc.name, refs)
				}
			}
		})
	}
}

func TestVerifyRenameUsesOneUnsavedGeneration(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "main.trb")
	unit := compiler.SourceUnit{Filename: filename, ModulePath: "main", Package: "main", Source: []byte("def main()\nend\n")}
	service := New([]compiler.SourceUnit{unit}, compiler.Options{Mode: "go", GoModule: "example.com/editor"})
	source := "def main()\n  city := \"Lisbon\"\n  puts(\"🌍 #{city}\")\nend\n"
	unit.Source = []byte(source)
	service.SetDocument(unit)
	snapshot := service.Analyze()
	if snapshot.Stale || snapshot.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", snapshot.Diagnostics)
	}
	context, _ := snapshot.Context(unit.ModulePath)
	request := languageservice.SemanticRequest{Path: filename, Source: source, Cursor: strings.Index(source, "city"), Mode: "go", Context: context}
	document := languageservice.SemanticDocument{Path: filename, Source: source, Mode: "go", Context: context}
	refs, ok := languageservice.References(request, []languageservice.SemanticDocument{document, document}, true)
	if !ok || len(refs) != 2 || !service.VerifyRename(snapshot, refs, "destination") {
		t.Fatalf("expected two verified unsaved occurrences: %+v", refs)
	}
	if after, ok := service.Analyze().Source(filename); !ok || string(after) != source || service.Generation() != snapshot.Version {
		t.Fatalf("verification changed the live source or generation: %q", after)
	}
	unit.Source = []byte(source + "# changed after the query\n")
	service.SetDocument(unit)
	if service.VerifyRename(snapshot, refs, "destination") {
		t.Fatal("accepted edits from an older overlay generation")
	}
}

func TestServiceKeepsLastGoodContextAcrossInvalidOverlay(t *testing.T) {
	filename := "models/user.trb"
	unit := compiler.SourceUnit{
		Filename: filename, ModulePath: "models/user", Package: "models",
		Source: []byte("record User\n\tname: String\nend\n"),
	}
	service := New([]compiler.SourceUnit{unit}, compiler.Options{Mode: "go", GoModule: "example.com/service"})

	initial := service.Analyze()
	if initial.Version != 1 || initial.HasErrors() || initial.Stale {
		t.Fatalf("unexpected initial snapshot: %#v", initial)
	}
	context, ok := initial.Context("models/user")
	if !ok || !hasCompletion(context, "User") {
		t.Fatalf("initial context does not contain User: %#v", context)
	}
	if cached := service.Analyze(); cached.Version != initial.Version {
		t.Fatalf("cached snapshot version=%d, want %d", cached.Version, initial.Version)
	}

	unit.Source = []byte("record User\n\tname: String\nend\n\ndef broken(): String\n\treturn missing()\nend\n")
	service.SetDocument(unit)
	invalid := service.Analyze()
	if invalid.Version != 2 || !invalid.HasErrors() || !invalid.Stale {
		t.Fatalf("unexpected invalid snapshot: %#v", invalid)
	}
	if len(invalid.Diagnostics) != 1 || invalid.Diagnostics[0].Code != diagnostic.TypeError || invalid.Diagnostics[0].Path == "" {
		t.Fatalf("unexpected invalid diagnostics: %#v", invalid.Diagnostics)
	}
	context, ok = invalid.Context("models/user")
	if !ok || !hasCompletion(context, "User") {
		t.Fatal("invalid overlay discarded the last good language context")
	}

	service.CloseDocument(filename)
	restored := service.Analyze()
	if restored.Version != 3 || restored.HasErrors() || restored.Stale {
		t.Fatalf("unexpected restored snapshot: %#v", restored)
	}
}

func TestServiceAddsAndRemovesNewDocumentOverlays(t *testing.T) {
	service := New(nil, compiler.Options{Mode: "typescript"})
	unit := compiler.SourceUnit{Filename: "new.trb", ModulePath: "new", Source: []byte("def greeting(): String\n\treturn \"hello\"\nend\n")}
	service.SetDocument(unit)
	added := service.Analyze()
	context, ok := added.Context("new")
	if added.HasErrors() || !ok || !hasCompletion(context, "greeting") {
		t.Fatalf("new overlay was not analyzed: %#v", added)
	}

	service.CloseDocument(unit.Filename)
	removed := service.Analyze()
	if removed.HasErrors() || len(removed.Artifacts) != 0 {
		t.Fatalf("closed new overlay remains in snapshot: %#v", removed)
	}
}

func TestServiceDoesNotInvalidateWhenOpeningAnUnchangedWorkspaceDocument(t *testing.T) {
	unit := compiler.SourceUnit{
		Filename: "main.trb", ModulePath: "main", Package: "main",
		Source: []byte("def main()\n\treturn\nend\n"),
	}
	service := New([]compiler.SourceUnit{unit}, compiler.Options{Mode: "go", GoModule: "example.com/service"})
	initial := service.Analyze()
	service.SetDocument(unit)
	unchanged := service.Analyze()
	if unchanged.Version != initial.Version {
		t.Fatalf("opening unchanged document advanced snapshot version from %d to %d", initial.Version, unchanged.Version)
	}
}

func TestServiceBuildsSemanticSnapshotsWithoutBackendOutput(t *testing.T) {
	unit := compiler.SourceUnit{
		Filename: "main.trb", ModulePath: "main", Package: "main",
		Source: []byte("def value(): Integer\n\treturn 1\nend\n"),
	}
	snapshot := New([]compiler.SourceUnit{unit}, compiler.Options{Mode: "go", GoModule: "example.com/service"}).Analyze()
	if snapshot.HasErrors() || len(snapshot.Artifacts) != 1 {
		t.Fatalf("unexpected semantic snapshot: %#v", snapshot)
	}
	artifact := snapshot.Artifacts[0]
	if artifact.AST == nil || artifact.IR == nil {
		t.Fatalf("semantic snapshot is missing AST or typed IR: %#v", artifact)
	}
	if len(artifact.Output) != 0 || artifact.SourceMap.Version != 0 || len(artifact.SourceMap.Mappings) != 0 {
		t.Fatalf("semantic snapshot generated backend output: %#v", artifact)
	}
}

func TestServiceTracksWorkspaceDocumentsBeneathOpenOverlays(t *testing.T) {
	filename := "models/user.trb"
	base := compiler.SourceUnit{
		Filename: filename, ModulePath: "models/user", Package: "models",
		Source: []byte("record User\n\tname: String\nend\n"),
	}
	service := New([]compiler.SourceUnit{base}, compiler.Options{Mode: "go", GoModule: "example.com/service"})
	overlay := base
	overlay.Source = []byte("record EditingUser\n\tname: String\nend\n")
	service.SetDocument(overlay)

	saved := base
	saved.Source = []byte("record SavedUser\n\tname: String\nend\n")
	service.SetWorkspaceDocument(saved)
	withOverlay := service.Analyze()
	context, ok := withOverlay.Context("models/user")
	if !ok || !hasCompletion(context, "EditingUser") || hasCompletion(context, "SavedUser") {
		t.Fatalf("workspace update replaced the open overlay: %#v", context)
	}

	service.CloseDocument(filename)
	restored := service.Analyze()
	context, ok = restored.Context("models/user")
	if !ok || !hasCompletion(context, "SavedUser") || hasCompletion(context, "EditingUser") {
		t.Fatalf("closing overlay did not restore the saved workspace unit: %#v", context)
	}

	service.RemoveWorkspaceDocument(filename)
	removed := service.Analyze()
	if removed.HasErrors() || len(removed.Artifacts) != 0 {
		t.Fatalf("removed workspace unit remains in snapshot: %#v", removed)
	}
}

func TestServiceAtomicallyReplacesWorkspaceDocuments(t *testing.T) {
	first := compiler.SourceUnit{
		Filename: "first.trb", ModulePath: "first", Package: "main",
		Source: []byte("def first(): Integer\n\treturn 1\nend\n"),
	}
	service := New([]compiler.SourceUnit{first}, compiler.Options{Mode: "go", GoModule: "example.com/service"})
	initial := service.Analyze()

	second := compiler.SourceUnit{
		Filename: "second.trb", ModulePath: "second", Package: "main",
		Source: []byte("def second(): Integer\n\treturn 2\nend\n"),
	}
	service.ReplaceWorkspaceDocuments([]compiler.SourceUnit{second})
	replaced := service.Analyze()
	if replaced.Version != initial.Version+1 || replaced.HasErrors() || len(replaced.Artifacts) != 1 || replaced.Artifacts[0].Filename != cleanPath(second.Filename) {
		t.Fatalf("unexpected replaced snapshot: %#v", replaced)
	}

	service.ReplaceWorkspaceDocuments([]compiler.SourceUnit{second})
	unchanged := service.Analyze()
	if unchanged.Version != replaced.Version {
		t.Fatalf("equal replacement advanced snapshot version from %d to %d", replaced.Version, unchanged.Version)
	}
}

func TestServiceInvalidatesForEveryCompilerSignificantUnitChange(t *testing.T) {
	base := compiler.SourceUnit{
		Filename: "main.trb", Source: []byte("def main()\n\treturn\nend\n"), ModulePath: "main", Package: "main",
		PackageAliases: map[string]string{"shared": "example.com/shared"},
	}
	changes := map[string]func(*compiler.SourceUnit){
		"source":              func(unit *compiler.SourceUnit) { unit.Source = []byte("def changed()\n\treturn\nend\n") },
		"module path":         func(unit *compiler.SourceUnit) { unit.ModulePath = "changed" },
		"package":             func(unit *compiler.SourceUnit) { unit.Package = "changed" },
		"package alias":       func(unit *compiler.SourceUnit) { unit.PackageAliases["shared"] = "example.com/changed" },
		"nil package aliases": func(unit *compiler.SourceUnit) { unit.PackageAliases = nil },
		"compiler owned":      func(unit *compiler.SourceUnit) { unit.CompilerOwned = true },
		"official":            func(unit *compiler.SourceUnit) { unit.Official = true },
		"external package":    func(unit *compiler.SourceUnit) { unit.ExternalPackage = true },
		"test registration":   func(unit *compiler.SourceUnit) { unit.TestRegistration = "register_tests" },
		"main replacement":    func(unit *compiler.SourceUnit) { unit.MainReplacement = "test_main" },
	}
	operations := map[string]func(*Service, compiler.SourceUnit){
		"document overlay":   func(service *Service, unit compiler.SourceUnit) { service.SetDocument(unit) },
		"workspace document": func(service *Service, unit compiler.SourceUnit) { service.SetWorkspaceDocument(unit) },
		"workspace replacement": func(service *Service, unit compiler.SourceUnit) {
			service.ReplaceWorkspaceDocuments([]compiler.SourceUnit{unit})
		},
	}
	for changeName, change := range changes {
		for operationName, operation := range operations {
			t.Run(changeName+"/"+operationName, func(t *testing.T) {
				service := New([]compiler.SourceUnit{base}, compiler.Options{Mode: "go", GoModule: "example.com/service"})
				changed := cloneUnit(base)
				change(&changed)
				operation(service, changed)
				if generation := service.Generation(); generation != 2 {
					t.Fatalf("generation=%d, want 2 after compiler-significant change", generation)
				}
			})
		}
	}
}

func TestServiceDoesNotInvalidateForEquivalentPackageAliasMaps(t *testing.T) {
	base := compiler.SourceUnit{
		Filename: "main.trb", Source: []byte("def main()\n\treturn\nend\n"), ModulePath: "main", Package: "main",
		PackageAliases: map[string]string{"first": "example.com/first", "second": "example.com/second"},
	}
	equivalent := cloneUnit(base)
	equivalent.PackageAliases = map[string]string{"second": "example.com/second", "first": "example.com/first"}
	for name, operation := range map[string]func(*Service){
		"document overlay":      func(service *Service) { service.SetDocument(equivalent) },
		"workspace document":    func(service *Service) { service.SetWorkspaceDocument(equivalent) },
		"workspace replacement": func(service *Service) { service.ReplaceWorkspaceDocuments([]compiler.SourceUnit{equivalent}) },
	} {
		t.Run(name, func(t *testing.T) {
			service := New([]compiler.SourceUnit{base}, compiler.Options{Mode: "go", GoModule: "example.com/service"})
			operation(service)
			if generation := service.Generation(); generation != 1 {
				t.Fatalf("generation=%d, want 1 for equivalent aliases", generation)
			}
		})
	}
}

func TestServiceDistinguishesDefaultAndExplicitlyEmptyPackageAliases(t *testing.T) {
	base := compiler.SourceUnit{
		Filename: "main.trb", Source: []byte("def main()\n\treturn\nend\n"), ModulePath: "main", Package: "main",
	}
	service := New([]compiler.SourceUnit{base}, compiler.Options{Mode: "go", GoModule: "example.com/service"})
	explicitlyEmpty := cloneUnit(base)
	explicitlyEmpty.PackageAliases = map[string]string{}
	service.SetWorkspaceDocument(explicitlyEmpty)
	if generation := service.Generation(); generation != 2 {
		t.Fatalf("generation=%d, want 2 when explicit aliases replace inherited defaults", generation)
	}
}

func TestEquivalentPackageAliasesRequireTheSameKeys(t *testing.T) {
	if equalStrings(map[string]string{"left": ""}, map[string]string{"right": ""}) {
		t.Fatal("package alias maps with different blank-valued keys were equal")
	}
}

func TestServiceAnalyzeOnceRejectsObsoleteGeneration(t *testing.T) {
	filename := "main.trb"
	unit := compiler.SourceUnit{
		Filename: filename, ModulePath: "main", Package: "main",
		Source: []byte("def value(): Integer\n\treturn 1\nend\n"),
	}
	service := New([]compiler.SourceUnit{unit}, compiler.Options{Mode: "go", GoModule: "example.com/service"})
	originalAnalyze := service.analyze
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	service.analyze = func(units []compiler.SourceUnit, options compiler.Options) (compiler.CheckedProject, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return originalAnalyze(units, options)
	}

	type analysisResult struct {
		snapshot Snapshot
		current  bool
	}
	result := make(chan analysisResult, 1)
	go func() {
		snapshot, current := service.AnalyzeOnce()
		result <- analysisResult{snapshot: snapshot, current: current}
	}()
	<-started
	unit.Source = []byte("def value(): Integer\n\treturn 2\nend\n")
	service.SetDocument(unit)
	generation := service.Generation()
	close(release)
	if generation != 2 {
		t.Fatalf("generation=%d, want 2", generation)
	}
	obsolete := <-result
	if obsolete.current {
		t.Fatalf("obsolete analysis was committed: %#v", obsolete.snapshot)
	}

	current, committed := service.AnalyzeOnce()
	if !committed || current.Version != 2 {
		t.Fatalf("current analysis=(%#v, %t), want generation 2", current, committed)
	}
	source, ok := current.Source(filename)
	if !ok || string(source) != string(unit.Source) {
		t.Fatalf("current source=(%q, %t), want %q", source, ok, unit.Source)
	}
}

func TestSnapshotSourceIsNormalizedImmutableAndCached(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "nested", "..", "main.trb")
	original := []byte("def value(): Integer\n\treturn 1\nend\n")
	unit := compiler.SourceUnit{
		Filename: filename, ModulePath: "main", Package: "main", Source: original,
	}
	service := New([]compiler.SourceUnit{unit}, compiler.Options{Mode: "go", GoModule: "example.com/service"})
	original[0] = 'x'

	snapshot, current := service.AnalyzeOnce()
	if !current {
		t.Fatal("initial analysis was unexpectedly obsolete")
	}
	normalized := filepath.Join(root, "main.trb")
	source, ok := snapshot.Source(normalized)
	if !ok || string(source) != "def value(): Integer\n\treturn 1\nend\n" {
		t.Fatalf("snapshot source=(%q, %t)", source, ok)
	}
	source[0] = 'x'
	again, ok := snapshot.Source(filename)
	if !ok || string(again) != "def value(): Integer\n\treturn 1\nend\n" {
		t.Fatalf("mutating returned source changed snapshot: (%q, %t)", again, ok)
	}

	cached, current := service.AnalyzeOnce()
	if !current || cached.Version != snapshot.Version {
		t.Fatalf("cached analysis=(%#v, %t), want version %d", cached, current, snapshot.Version)
	}
	cachedSource, ok := cached.Source(normalized)
	if !ok || string(cachedSource) != string(again) {
		t.Fatalf("cached source=(%q, %t), want %q", cachedSource, ok, again)
	}
	if missing, found := cached.Source(filepath.Join(root, "missing.trb")); found || missing != nil {
		t.Fatalf("missing source=(%q, %t), want (nil, false)", missing, found)
	}

	unit.Source = []byte("def value(): Integer\n\treturn 2\nend\n")
	service.SetDocument(unit)
	oldSource, ok := snapshot.Source(normalized)
	if !ok || string(oldSource) != string(again) {
		t.Fatalf("later input mutation changed old snapshot: (%q, %t)", oldSource, ok)
	}
}

func TestSnapshotImportCandidatesStayLastGoodAndCached(t *testing.T) {
	units := []compiler.SourceUnit{
		{
			Filename: "app/main.trb", ModulePath: "app/main",
			Source: []byte("def value(): Integer\n\treturn 1\nend\n"),
		},
		{
			Filename: "models/user.trb", ModulePath: "models/user",
			Source: []byte("record User\n\tname: String\nend\n\nrecord Unique\n\tid: Integer\nend\n"),
		},
	}
	service := New(units, compiler.Options{Mode: "typescript"})
	initial := service.Analyze()
	if initial.HasErrors() || initial.Stale {
		t.Fatalf("unexpected initial snapshot: %#v", initial)
	}
	if !hasImportCandidate(initial.ImportCandidates("app/main"), "Unique", "models/user") {
		t.Fatal("initial snapshot is missing the unambiguous Unique import")
	}
	if hasImportCandidate(initial.ImportCandidates("models/user"), "Unique", "") {
		t.Fatal("initial snapshot contains a same-module Unique import")
	}

	cached, current := service.AnalyzeOnce()
	if !current || cached.Version != initial.Version || !hasImportCandidate(cached.ImportCandidates("app/main"), "Unique", "models/user") {
		t.Fatalf("cached import candidates were not retained: current=%t snapshot=%#v", current, cached)
	}

	invalid := units[0]
	invalid.Source = []byte("def broken(): Missing\n\treturn missing\nend\n")
	service.SetDocument(invalid)
	stale := service.Analyze()
	if !stale.HasErrors() || !stale.Stale {
		t.Fatalf("unexpected invalid snapshot: %#v", stale)
	}
	if !hasImportCandidate(stale.ImportCandidates("app/main"), "Unique", "models/user") {
		t.Fatal("stale snapshot discarded last-good import candidates")
	}
}

func TestImportCandidatesTrackCurrentExportsDuringErrors(t *testing.T) {
	main := compiler.SourceUnit{Filename: "main.trb", ModulePath: "main", Source: []byte("def inspect(value: Missing)\nend\n")}
	helper := compiler.SourceUnit{Filename: "lib/index.trb", ModulePath: "lib/index", Source: []byte("record Greeting\n\ttext: String\nend\n")}
	service := New([]compiler.SourceUnit{main, helper}, compiler.Options{Mode: "typescript"})
	first := service.Analyze()
	if !first.HasErrors() || first.Stale || !hasImportCandidate(first.ImportCandidates("main"), "Greeting", "lib") {
		t.Fatalf("missing initial export in an invalid project: %+v", first.Diagnostics)
	}
	if _, ok := first.Context("lib/index"); ok || hasImportCandidate(first.ImportCandidates("lib/index"), "Greeting", "") {
		t.Fatal("a source export became a checked context or a self-import")
	}
	helper.Source = []byte("record Message\n\tbody: String\nend\n\ndef _hidden()\nend\n")
	service.SetDocument(helper)
	next := service.Analyze().ImportCandidates("main")
	if !hasImportCandidate(next, "Message", "lib") || hasImportCandidate(next, "Greeting", "") || hasImportCandidate(next, "_hidden", "") {
		t.Fatalf("wrong unsaved exports: %+v", next.Symbols)
	}
	if !hasImportCandidate(first.ImportCandidates("main"), "Greeting", "lib") {
		t.Fatal("refresh mutated the earlier snapshot")
	}
	service.SetDocument(compiler.SourceUnit{Filename: "other.trb", ModulePath: "other", Source: []byte("record Public\nend\n")})
	unit := compiler.SourceUnit{Filename: "lib.trb", ModulePath: "lib", Source: []byte("record Other\nend\n")}
	service.SetDocument(unit)
	shadowed := service.Analyze().ImportCandidates("main")
	if !hasImportCandidate(shadowed, "Public", "other") || hasImportCandidate(shadowed, "Message", "") || hasImportCandidate(shadowed, "Other", "") || len(shadowed.ExplicitImports) != 0 {
		t.Fatalf("import candidates for conflicting module roots: %+v", shadowed)
	}
	service.CloseDocument(unit.Filename)
	recovered := service.Analyze().ImportCandidates("main")
	if !hasImportCandidate(recovered, "Message", "lib") || hasImportCandidate(recovered, "Other", "") {
		t.Fatalf("missing unchanged index after resolving conflict: %+v", recovered.Symbols)
	}
	service.CloseDocument(helper.Filename)
	restored := service.Analyze().ImportCandidates("main")
	if !hasImportCandidate(restored, "Greeting", "lib") || hasImportCandidate(restored, "Message", "") || hasImportCandidate(restored, "Other", "") {
		t.Fatalf("stale exports after closing overlays: %+v", restored.Symbols)
	}
	service.RemoveWorkspaceDocument(helper.Filename)
	if hasImportCandidate(service.Analyze().ImportCandidates("main"), "Greeting", "") {
		t.Fatal("removed module retained its exports")
	}
}

func TestMemberImportsUseCurrentProjectTypesAndAliases(t *testing.T) {
	helper := compiler.SourceUnit{Filename: "models/index.trb", ModulePath: "models/index", Source: []byte("record Person\n name: String\nend\n")}
	main := compiler.SourceUnit{Filename: "main.trb", ModulePath: "main", Source: []byte("def main()\nend\n")}
	service := New([]compiler.SourceUnit{main, helper}, compiler.Options{Mode: "typescript"})
	if checked := service.Analyze(); checked.HasErrors() {
		t.Fatal(checked.Diagnostics)
	}
	const personImport = "import { Person } from models\n"
	check := func(source, want, reject, extra string) {
		t.Helper()
		before, after, _ := strings.Cut(source, "^")
		main.Source = []byte(before + after)
		service.SetDocument(main)
		snapshot := service.Analyze()
		current, _ := snapshot.Context("main")
		items := languageservice.Complete(languageservice.CompletionRequest{
			Source: string(main.Source), Cursor: len(before), Mode: "typescript", RepairImports: true,
			Context: current, Candidates: snapshot.ImportCandidates("main"),
		})
		var found int
		for _, item := range items {
			if item.Label == reject {
				t.Errorf("%q: stale field %s", source, item.Label)
			}
			if item.Label != want {
				continue
			}
			found++
			if extra == "" {
				if len(item.AdditionalEdits) != 0 {
					t.Errorf("%q: unexpected import %v", source, item.AdditionalEdits)
				}
			} else if len(item.AdditionalEdits) != 1 || item.AdditionalEdits[0] != (languageservice.TextEdit{NewText: extra}) {
				t.Errorf("%q: imports %v, want %q", source, item.AdditionalEdits, extra)
			}
		}
		if want != "" && found != 1 {
			t.Errorf("%q: got %d matches for %s", source, found, want)
		}
	}
	parameter := "def display(row: Person)\n puts(row.^)\nend\n"
	renamed := "import { Person as Local } from models\ndef display(row: Local)\n puts(row.^)\nend\n"
	check(parameter, "name", "age", personImport)
	check(renamed, "name", "age", "")
	check("def main()\n row := Person.new(name: \"Ada\")\n puts(row.^)\nend\n", "name", "age", personImport)
	main.Source = []byte(strings.Replace(renamed, "^", "name", 1))
	service.SetDocument(main)
	if checked := service.Analyze(); checked.HasErrors() {
		t.Fatal(checked.Diagnostics)
	}
	helper.Source = []byte("record Person\n age: Integer\nend\n")
	service.SetDocument(helper)
	check(parameter, "age", "name", personImport)
	check(renamed, "age", "name", "")
	check("import { Person as Local } from models\n"+parameter, "", "age", "")
	service.SetDocument(compiler.SourceUnit{Filename: "other.trb", ModulePath: "other", Source: []byte("record Person\n email: String\nend\n")})
	check(parameter, "", "age", "")
	check(parameter, "", "email", "")
	check("import { Person } from other\n"+parameter, "email", "age", "")
	check(renamed, "age", "email", "")
}

func TestPendingImportsFollowRequestingModuleAndRootConflicts(t *testing.T) {
	main := compiler.SourceUnit{Filename: "main.trb", ModulePath: "main", Source: []byte("record First\nend\n")}
	lib := compiler.SourceUnit{Filename: "lib/index.trb", ModulePath: "lib/index", Source: []byte("record Library\nend\n")}
	peer := compiler.SourceUnit{Filename: "other.trb", ModulePath: "other", Source: []byte("record Peer\nend\n")}
	s := New([]compiler.SourceUnit{main, lib, peer}, compiler.Options{Mode: "go"})
	initial := s.CurrentImportCandidates("main")
	if !hasImportCandidate(initial, "Library", "lib") || hasImportCandidate(initial, "First", "") {
		t.Fatalf("initial candidates: %+v", initial.Symbols)
	}
	main.Source = []byte("record Second\nend\n")
	s.SetDocument(main)
	s.CurrentImportCandidates("main")
	fromLib := s.CurrentImportCandidates("lib/index")
	if !hasImportCandidate(fromLib, "Second", "main") || hasImportCandidate(fromLib, "First", "") || hasImportCandidate(fromLib, "Library", "") {
		t.Fatalf("deferred exports: %+v", fromLib.Symbols)
	}
	s.SetDocument(compiler.SourceUnit{Filename: "lib.trb", ModulePath: "lib", Source: []byte("record Alias\nend\n")})
	conflict := s.CurrentImportCandidates("main")
	if !hasImportCandidate(conflict, "Peer", "other") || hasImportCandidate(conflict, "Library", "") || hasImportCandidate(conflict, "Alias", "") {
		t.Fatalf("conflicting roots: %+v", conflict.Symbols)
	}
	s.CloseDocument("lib.trb")
	if !hasImportCandidate(s.CurrentImportCandidates("main"), "Library", "lib") || !hasImportCandidate(initial, "Library", "lib") {
		t.Fatal("conflict recovery lost the original export")
	}
	if s.snapshot != nil || len(s.contexts) > 0 {
		t.Fatal("candidate discovery published a checked context")
	}
}

func TestIncompleteProjectExcludesNonProjectAndTestSources(t *testing.T) {
	units := []compiler.SourceUnit{
		{Filename: "main.trb", ModulePath: "main", Source: []byte("def inspect(value: Missing)\nend\n")},
		{Filename: "public.trb", ModulePath: "public", Source: []byte("record Public\nend\n")},
		{Filename: "generated.trb", ModulePath: "generated", CompilerOwned: true, Source: []byte("record Generated\nend\n")},
		{Filename: "official.trb", ModulePath: "official", Official: true, Source: []byte("record Official\nend\n")},
		{Filename: "external.trb", ModulePath: "external", ExternalPackage: true, Source: []byte("record External\nend\n")},
		{Filename: "public_test.trb", ModulePath: "public_test", Source: []byte("record TestHelper\nend\n")},
	}
	snapshot := New(units, compiler.Options{Mode: "typescript"}).Analyze()
	candidates := snapshot.ImportCandidates("main")
	if !snapshot.HasErrors() || !hasImportCandidate(candidates, "Public", "public") {
		t.Fatalf("missing ordinary export in invalid project: %+v", snapshot.Diagnostics)
	}
	for _, name := range []string{"Generated", "Official", "External", "TestHelper"} {
		if hasImportCandidate(candidates, name, "") {
			t.Fatalf("unexpected import candidate %s", name)
		}
	}
}

func TestProjectImportCandidatesExcludeNonProjectArtifacts(t *testing.T) {
	artifact := func(modulePath, name string, flags ...string) *compiler.Artifact {
		result := &compiler.Artifact{IR: &ir.Program{ModulePath: modulePath, Statements: []ir.Statement{&ir.Record{Name: name}}}}
		for _, flag := range flags {
			switch flag {
			case "compiler-owned":
				result.CompilerOwned = true
			case "official":
				result.Official = true
			case "external":
				result.ExternalPackage = true
			}
		}
		return result
	}
	candidates := buildProjectImportCandidates([]*compiler.Artifact{
		artifact("models/visible", "Visible"),
		artifact("runtime/internal", "CompilerInternal", "compiler-owned"),
		artifact("official/package", "OfficialType", "official"),
		artifact("vendor/package", "ExternalType", "external"),
	}).ForModule("app/main")
	if !hasImportCandidate(candidates, "Visible", "models/visible") {
		t.Fatal("project import candidates omitted Visible")
	}
	for _, name := range []string{"CompilerInternal", "OfficialType", "ExternalType"} {
		if hasImportCandidate(candidates, name, "") {
			t.Fatalf("project import candidates contain excluded %s", name)
		}
	}
}

func hasCompletion(context languageservice.Context, name string) bool {
	items := languageservice.Complete(languageservice.CompletionRequest{Source: name[:1], Cursor: 1, Mode: "go", Context: context})
	for _, item := range items {
		if item.Label == name {
			return true
		}
	}
	return false
}

func hasImportCandidate(context languageservice.Context, name, path string) bool {
	for _, symbol := range context.Symbols {
		if symbol.Name == name && symbol.Import != nil && (path == "" || symbol.Import.Path == path) {
			return true
		}
	}
	return false
}
