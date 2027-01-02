package languageservice_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/languageservice"
)

const semanticProgram = `record User
	name: String
	age: Integer
end

def greet(name: String, suffix: String): String
	return "Hello, " + name + suffix
end

def main()
	user := User.new(name: "Ada", age: 37)
	puts(greet(user.name, "!"))
	return
end
`

func TestSemanticHoverUsesCheckedSymbolsAcrossModes(t *testing.T) {
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			artifact := compile(t, mode, semanticProgram)
			service := languageservice.New(mode)
			service.Update([]*ir.Program{artifact.IR}, "repl")

			for _, test := range []struct {
				needle string
				cursor int
				want   string
			}{
				{needle: "greet(user", cursor: len("gr"), want: "greet(name: String, suffix: String): String"},
				{needle: "user.name", cursor: len("user.na"), want: "name: String"},
				{needle: "user := User", cursor: len("us"), want: "user: User"},
				{needle: "User.new", cursor: len("Us"), want: "record User"},
			} {
				start := strings.LastIndex(semanticProgram, test.needle)
				if start < 0 {
					t.Fatalf("missing test source %q", test.needle)
				}
				hover, ok := service.Hover(semanticProgram, start+test.cursor)
				if !ok || hover.Detail != test.want {
					t.Fatalf("Hover(%q)=(%#v, %v), want %q", test.needle, hover, ok, test.want)
				}
			}
		})
	}
}

func TestLiteralNamesInUncheckedSource(t *testing.T) {
	const source = `def main()
	name := 2
	puts(:end)
	puts(:name)
	puts(:"#{name}")
	puts({(name): name})
	puts("#{name}")
end
`
	checkLiteralNavigation(t, source)

	for _, prefix := range []string{"pending := [\n\t", "puts(; "} {
		t.Run(prefix, func(t *testing.T) {
			checkLiteralNavigation(t, `def main()
	name := 2
	puts(:end)
	`+prefix+`tag := :name
	text := :"#{name}"
	labels := ({(name): name})
	puts("#{name}")
end
`)
		})
	}
}

func checkLiteralNavigation(t *testing.T, source string) {
	t.Helper()
	req := languageservice.SemanticRequest{Source: source, Mode: "go", Path: "main.trb"}
	docs := []languageservice.SemanticDocument{{Path: req.Path, Source: source, Mode: req.Mode}}
	lookup := func(string) (languageservice.SemanticDocument, bool) {
		return languageservice.SemanticDocument{}, false
	}
	for _, needle := range []string{":name", `:"#{name}`, "(name):"} {
		req.Cursor = strings.Index(source, needle) + strings.Index(needle, "name") + 1
		if got, ok := languageservice.Hover(req); !ok || got.Detail != "String" {
			t.Errorf("%s: hover = %+v, want String", needle, got)
		}
		if got, found := languageservice.Definition(req); found {
			t.Errorf("%s: unexpected definition %+v", needle, got)
		}
		if got, found := languageservice.RecoverDefinition(req, lookup); found {
			t.Errorf("%s: unexpected recovered definition %+v", needle, got)
		}
		if got, found := languageservice.References(req, docs, true); found {
			t.Errorf("%s: unexpected references %+v", needle, got)
		}
	}
	req.Cursor = strings.LastIndex(source, "name") + 1
	if got, ok := languageservice.Hover(req); !ok || got.Detail != "name: Integer" {
		t.Errorf("hover after :end = %+v, want name: Integer", got)
	}
	if got, ok := languageservice.RecoverDefinition(req, lookup); !ok || got.Range.Start != strings.Index(source, "name :=") {
		t.Errorf("recovered reference after :end = %+v", got)
	}
	got, ok := languageservice.References(req, docs, true)
	if !ok || len(got) != 3 || !got[0].Declaration ||
		got[1].Range.Start != strings.Index(source, "name})") || got[2].Range.Start != req.Cursor-1 {
		t.Errorf("references including declaration, Hash value and interpolation = %+v", got)
	}
}

func TestSemanticHoverUsesAssignmentNarrowedNullableType(t *testing.T) {
	const source = `def display_name(mut name: String?): String
	if name == nil
		return "anonymous"
	end
	name = name.strip().downcase()
	return name
end
`
	for _, mode := range []string{"go", "ruby", "typescript"} {
		artifact := compile(t, mode, source)
		service := languageservice.New(mode)
		service.Update([]*ir.Program{artifact.IR}, "repl")
		start := strings.LastIndex(source, "name")
		hover, ok := service.Hover(source, start+len("na"))
		if !ok || hover.Detail != "name: String" {
			t.Fatalf("%s assignment-narrowed hover=(%#v, %v), want name: String", mode, hover, ok)
		}
	}
}

func TestSemanticSignatureHelpTracksPositionalAndKeywordArguments(t *testing.T) {
	artifact := compile(t, "go", semanticProgram)
	service := languageservice.New("go")
	service.Update([]*ir.Program{artifact.IR}, "repl")

	greetCursor := strings.LastIndex(semanticProgram, `"!"`) + len(`"!"`)
	help, ok := service.Signatures(semanticProgram, greetCursor)
	if !ok || len(help.Signatures) != 1 {
		t.Fatalf("greet signatures=(%#v, %v)", help, ok)
	}
	if help.Signatures[0].Label != "greet(name: String, suffix: String): String" || help.ActiveParameter != 1 {
		t.Fatalf("greet signature=%#v", help)
	}
	if got := help.Signatures[0].Parameters; len(got) != 2 || got[1].Label != "suffix: String" {
		t.Fatalf("greet parameters=%#v", got)
	}

	constructorCursor := strings.Index(semanticProgram, "37") + len("37")
	help, ok = service.Signatures(semanticProgram, constructorCursor)
	if !ok || help.Signatures[0].Label != "new(name: String, age: Integer): User" || help.ActiveParameter != 1 {
		t.Fatalf("constructor signature=(%#v, %v)", help, ok)
	}
}

func TestSignatureHelpInUnfinishedCalls(t *testing.T) {
	const defs = `def user(*, label: String): String
	return label
end
def identity<T>(value: T): T
	return value
end
def main()
	name := "Ada"
	mut text := "hi"
	`
	for _, mode := range []string{"go", "ruby", "typescript"} {
		for _, tc := range []struct {
			body, want string
			active     int
		}{
			{`user(label: "a^b")`, "user", 0},
			{`user(label: "📚 # ^")`, "user", 0},
			{"user(\n label: ^name)", "user", 0},
			{"user(label: # example ^\n name)", "", 0},
			{"user(label: # example\n ^name)", "user", 0},
			{`"📚 #{user(label: ^name)}"`, "user", 0},
			{`user(label: :"#{user(label: ^name)}")`, "", 0},
			{`user(label: "📚 #{user(label: "a^b")}")`, "user", 0},
			{`user(label: :name.replace_all("a", ^"b"))`, "replace_all", 1},
			{`false ? name : user(^)`, "user", 0},
			{`{label: user(^)}`, "user", 0},
			{`user(label: :user(^))`, "", 0},
			{`:puts(^)`, "", 0},
			{`"user"(^)`, "", 0},
			{`identity<Array<String>>(^[name])`, "identity", 0},
			{`:identity<Array<String>>(^[name])`, "", 0},
			{"puts(\r\n value := :user(^)", "", 0},
			{"puts(\n value := user(label: ^name)", "user", 0},
			{"puts(\n value := \"📚 ^\"", "", 0},
			{"puts(\n text += ^name", "", 0},
			{"name := [\n other := name.replace_all(\"a\", ^\"b\")", "", 0},
			{"name := [\n text = name.replace_all(\"a\", ^\"b\")", "", 0},
			{"name := [\n name.replace_all(\"a\", ^\"b\")]", "replace_all", 1},
			{"name := [\n value := :name.replace_all(\"a\", ^\"b\")", "replace_all", 1},
			{"puts(\n return ^name", "", 0},
			{"puts(; ^name", "", 0},
			{"user(label: :return^)", "user", 0},
			{"user(label: {return: name}[:return]^)", "user", 0},
			{`user(label: [name, ^name].join(""))`, "", 0},
			{`user(label: [name].map { |n| x := n; ^x }[0])`, "", 0},
			{`user(label: [name].map { |n| x := n; x }[0]^)`, "user", 0},
		} {
			src := defs + tc.body + "\nend\n"
			cursor := strings.IndexByte(src, '^')
			help, ok := languageservice.Signatures(languageservice.SemanticRequest{
				Source: strings.Replace(src, "^", "", 1), Cursor: cursor, Mode: mode,
			})
			if ok != (tc.want != "") || ok && (len(help.Signatures) != 1 ||
				!strings.HasPrefix(help.Signatures[0].Label, tc.want+"(") || help.ActiveParameter != tc.active) {
				t.Errorf("%s %q: got %+v, visible=%v, want %q at %d", mode, tc.body, help, ok, tc.want, tc.active)
			}
		}
	}
}

func TestArgumentLabelsRequireACall(t *testing.T) {
	const prefix = "def user(*, label: String): String\n return label\nend\ndef main()\n "
	for _, test := range []struct {
		expr string
		want bool
	}{
		{"user(la", true},
		{"user( # explain\n la", true},
		{"user(\r\n # 📚\r\n # another\r\n la", true},
		{"user( # la", false},
		{"user(\n tmp := name, la", false},
		{"user( # missing\n tmp := name, la", false},
		{"user(; la", false},
		{"user(\n label: name, # used\n la", false},
		{"user(label: [name, la", false},
		{"\"📚 #{user( # inside\n la", true},
		{"\"📚 #{:user( # inside\n la", false},
		{":user(la", false},
		{"user(label: :user(la", false},
		{"puts(\n tag := :user(la", false},
		{`false ? "" : user(la`, true},
	} {
		src := prefix + test.expr
		items := languageservice.Complete(languageservice.CompletionRequest{Source: src, Cursor: len(src), Mode: "go"})
		if _, ok := findCompletion(items, "label:"); ok != test.want {
			t.Errorf("label for %q: got %+v", test.expr, items)
		}
	}
}

func TestSemanticQueriesReturnNoResultOutsideSymbolsAndCalls(t *testing.T) {
	service := languageservice.New("go")
	if _, ok := service.Hover("value := 1\n", len("value :")); ok {
		t.Fatal("punctuation unexpectedly returned hover information")
	}
	if _, ok := service.Signatures("value := 1\n", len("value := 1")); ok {
		t.Fatal("non-call unexpectedly returned signature help")
	}
}

func TestDefinitionResolvesImportedMembersAndLexicalBindings(t *testing.T) {
	root := t.TempDir()
	modelPath := filepath.Join(root, "models", "user.trb")
	mainPath := filepath.Join(root, "main.trb")
	modelSource := "record User\n\tname: String\nend\n"
	mainSource := `import { User } from models/user

def user_name(user: User): String
	local_name := user.name
	return local_name
end

def main()
	user := User.new(name: "Ada")
	puts(user_name(user))
	return
end
`
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			packageName := ""
			options := compiler.Options{Mode: mode, ModulePath: "main"}
			if mode == "go" {
				packageName = "main"
				options.Package = "main"
				options.GoModule = "example.com/definitions"
			}
			artifacts, err := compiler.CompileProject([]compiler.SourceUnit{
				{Filename: modelPath, ModulePath: "models/user", Package: packageName, Source: []byte(modelSource)},
				{Filename: mainPath, ModulePath: "main", Package: packageName, Source: []byte(mainSource)},
			}, options)
			if err != nil {
				t.Fatal(err)
			}
			programs := make([]*ir.Program, 0, len(artifacts))
			for _, artifact := range artifacts {
				programs = append(programs, artifact.IR)
			}
			service := languageservice.New(mode)
			service.Update(programs, "main")

			for _, test := range []struct {
				needle     string
				cursor     int
				wantPath   string
				wantName   string
				wantSource string
			}{
				{needle: "User.new", cursor: len("Us"), wantPath: modelPath, wantName: "User", wantSource: modelSource},
				{needle: "user.name", cursor: len("user.na"), wantPath: modelPath, wantName: "name", wantSource: modelSource},
				{needle: "return local_name", cursor: len("return loc"), wantPath: mainPath, wantName: "local_name", wantSource: mainSource},
				{needle: "local_name := user", cursor: len("local_name := us"), wantPath: mainPath, wantName: "user", wantSource: mainSource},
			} {
				start := strings.Index(mainSource, test.needle)
				definition, ok := service.Definition(mainPath, mainSource, start+test.cursor)
				if !ok || definition.Path != test.wantPath || definition.Name != test.wantName {
					t.Fatalf("Definition(%q)=(%#v, %v), want %s:%s", test.needle, definition, ok, test.wantPath, test.wantName)
				}
				if definition.Range.Start < 0 || definition.Range.End > len(test.wantSource) || definition.ID == "" {
					t.Fatalf("invalid definition location %#v", definition)
				}
				if definition.Path == mainPath && test.wantSource[definition.Range.Start:definition.Range.End] != definition.Name {
					t.Fatalf("lexical definition range=%q, want %q", test.wantSource[definition.Range.Start:definition.Range.End], definition.Name)
				}
			}
		})
	}

	// The last identifier of a type annotation is not a local binding.
	for _, annotation := range []string{"Label", "String | Label", "(String) -> Label", "Array<Label>", "Outer::Label", "Array<Label", "Hash<String, Label"} {
		source := "record Label\n title: String\nend\ndef main()\n tag: " + annotation +
			" := \"Ada\"\n puts(tag.upc)\n value: Label := Lab\nend\n"
		for _, offset := range []int{strings.Index(source, annotation+" :=") + strings.Index(annotation, "Label"), strings.LastIndex(source, "Label")} {
			req := languageservice.SemanticRequest{Path: mainPath, Source: source, Cursor: offset + 1, Mode: "go"}
			if got, ok := languageservice.RecoverDefinition(req, nil); ok {
				t.Errorf("%s: type name resolved to a local %+v", annotation, got)
			}
		}
		items := languageservice.Complete(languageservice.CompletionRequest{
			Source: source, Cursor: strings.LastIndex(source, "Lab") + len("Lab"), Mode: "go",
		})
		if got, ok := findCompletion(items, "Label"); !ok || got.Kind != languageservice.CompletionType {
			t.Errorf("%s: type completion = %+v", annotation, got)
		}
	}
}

func TestDefinitionResolvesImportedJSXComponentUse(t *testing.T) {
	root := t.TempDir()
	pagePath := filepath.Join(root, "features", "insurers", "components", "InsurerPage", "index.trb")
	entryPath := filepath.Join(root, "routes", "insurers.trb")
	pageSource := `import { ReactNode } from trb/platform/typescript/react

def InsurerPage(): ReactNode
	return <p>Ready</p>
end
`
	modulePath := "features/insurers/components/InsurerPage"
	moduleSpecifier := "./" + modulePath + ".trb"
	entrySource := `import { InsurerPage } from "./features/insurers/components/InsurerPage.trb"
import { ReactNode } from trb/platform/typescript/react

def InsurerListRoutePage(): ReactNode
	return <InsurerPage />
end
`
	artifacts, err := compiler.CompileProject([]compiler.SourceUnit{
		{Filename: pagePath, ModulePath: "features/insurers/components/InsurerPage/index", Source: []byte(pageSource)},
		{Filename: entryPath, ModulePath: "routes/insurers", Source: []byte(entrySource)},
	}, compiler.Options{Mode: "typescript", TypeScriptRuntime: "browser"})
	if err != nil {
		t.Fatal(err)
	}
	programs := make([]*ir.Program, 0, len(artifacts))
	for _, artifact := range artifacts {
		programs = append(programs, artifact.IR)
	}
	service := languageservice.New("typescript")
	service.Update(programs, "routes/insurers")

	pathStart := strings.Index(entrySource, moduleSpecifier)
	for cursor := pathStart; cursor < pathStart+len(moduleSpecifier); cursor++ {
		definition, ok := service.Definition(entryPath, entrySource, cursor)
		if !ok || definition.Path != pagePath || definition.Origin == nil {
			t.Fatalf("module definition at offset %d=(%#v, %v), want %s", cursor-pathStart, definition, ok, pagePath)
		}
		if *definition.Origin != (languageservice.OffsetRange{Start: pathStart - 1, End: pathStart + len(moduleSpecifier) + 1}) {
			t.Fatalf("module origin=%#v, want complete import path", definition.Origin)
		}
	}

	cursor := strings.LastIndex(entrySource, "InsurerPage") + len("Insurer")
	definition, ok := service.Definition(entryPath, entrySource, cursor)
	if !ok || definition.Path != pagePath || definition.Name != "InsurerPage" {
		t.Fatalf("JSX definition=(%#v, %v), want %s:InsurerPage", definition, ok, pagePath)
	}
	if got := pageSource[definition.Range.Start:definition.Range.End]; !strings.Contains(got, "def InsurerPage") {
		t.Fatalf("JSX definition range=%q, want InsurerPage declaration", got)
	}
}

func TestImplementationsResolveInterfaceTypesAndMethods(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "renderers.trb")
	source := `interface Renderer
	render(input: String): String
end

class HTMLRenderer implements Renderer
	def render(input: String): String
		return "<p>" + input + "</p>"
	end
end

class TextRenderer implements Renderer
	def render(input: String): String
		return input
	end
end
`
	artifact := compile(t, "go", source)
	artifact.IR.SourcePath = path
	service := languageservice.New("go")
	service.Update([]*ir.Program{artifact.IR}, "repl")

	methodCursor := strings.Index(source, "render(input") + len("render")
	methods, ok := service.Implementations(path, source, methodCursor)
	if !ok || len(methods) != 2 {
		t.Fatalf("method implementations=(%#v, %v), want two", methods, ok)
	}
	for _, implementation := range methods {
		if implementation.Path != path || implementation.Name != "render" {
			t.Fatalf("method implementation=%#v", implementation)
		}
	}

	typeCursor := strings.Index(source, "Renderer") + len("Ren")
	types, ok := service.Implementations(path, source, typeCursor)
	if !ok || len(types) != 2 || types[0].Name != "HTMLRenderer" || types[1].Name != "TextRenderer" {
		t.Fatalf("type implementations=(%#v, %v), want HTMLRenderer and TextRenderer", types, ok)
	}
}

func TestImplementationsResolveImportedInterfaceMethods(t *testing.T) {
	root := t.TempDir()
	contractPath := filepath.Join(root, "contracts", "renderer.trb")
	htmlPath := filepath.Join(root, "renderers", "html.trb")
	textPath := filepath.Join(root, "renderers", "text.trb")
	contractSource := "interface Renderer\n\trender(input: String): String\nend\n"
	implementationSource := func(name, body string) string {
		return "import { Renderer } from contracts/renderer\n\nclass " + name + " implements Renderer\n\tdef render(input: String): String\n\t\treturn " + body + "\n\tend\nend\n"
	}
	artifacts, err := compiler.CompileProject([]compiler.SourceUnit{
		{Filename: contractPath, ModulePath: "contracts/renderer", Package: "main", Source: []byte(contractSource)},
		{Filename: htmlPath, ModulePath: "renderers/html", Package: "main", Source: []byte(implementationSource("HTMLRenderer", `"<p>" + input + "</p>"`))},
		{Filename: textPath, ModulePath: "renderers/text", Package: "main", Source: []byte(implementationSource("TextRenderer", "input"))},
	}, compiler.Options{Mode: "go", GoModule: "example.com/implementations"})
	if err != nil {
		t.Fatal(err)
	}
	programs := make([]*ir.Program, 0, len(artifacts))
	for _, artifact := range artifacts {
		programs = append(programs, artifact.IR)
	}
	service := languageservice.New("go")
	service.Update(programs, "contracts/renderer")
	methodCursor := strings.Index(contractSource, "render") + len("render")
	implementations, ok := service.Implementations(contractPath, contractSource, methodCursor)
	if !ok || len(implementations) != 2 || implementations[0].Path != htmlPath || implementations[1].Path != textPath {
		t.Fatalf("imported method implementations=(%#v, %v)", implementations, ok)
	}
}

func TestImplementationsUseCheckedContractsAcrossImportsAndAliases(t *testing.T) {
	const contract = "interface Labeler\n\tlabel(input: String): String\nend\n"
	const use = "import { Labeler as Source } from a\n\ndef show(value: Source): String\n\treturn value.label(\"x\")\nend\n\ndef main()\nend\n"
	implementation := func(imports, name, target string) string {
		return imports + "\nclass " + name + " implements " + target +
			"\n\tdef label(input: String): String\n\t\treturn input\n\tend\nend\n"
	}
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			options := compiler.Options{Mode: mode, ModulePath: "main"}
			if mode == "go" {
				options.Package, options.GoModule = "main", "example.com/labels"
			}
			unit := func(module, source string) compiler.SourceUnit {
				return compiler.SourceUnit{Filename: filepath.Join(root, module+".trb"), ModulePath: module, Source: []byte(source), Package: options.Package}
			}
			artifacts, err := compiler.CompileProject([]compiler.SourceUnit{
				unit("main", use),
				unit("a", contract),
				unit("b", contract),
				unit("first", implementation("import { Labeler as Source } from a\n", "First", "Source")),
				unit("second", implementation("import { Labeler } from a\nalias Name = Labeler\n", "Second", "Name")),
				unit("third", implementation("import { Labeler } from b\n", "Third", "Labeler")),
			}, options)
			if err != nil {
				t.Fatal(err)
			}
			programs := make([]*ir.Program, 0, len(artifacts))
			for _, item := range artifacts {
				programs = append(programs, item.IR)
			}
			service := languageservice.New(mode)
			check := func(module, source, marker string, expected ...string) {
				t.Helper()
				service.Update(programs, module)
				path := filepath.Join(root, module+".trb")
				cursor := strings.Index(source, marker) + len(marker) - 1
				found, ok := service.Implementations(path, source, cursor)
				if !ok || len(found) != len(expected) {
					definition, defined := service.Definition(path, source, cursor)
					t.Fatalf("%s %s definition=(%+v, %v) implementations=%v, want %v", module, marker, definition, defined, found, expected)
				}
				for i, want := range expected {
					if got := filepath.Base(found[i].Path) + ":" + found[i].Name; got != want {
						t.Fatalf("%s %s implementation %d=%s, want %s", module, marker, i, got, want)
					}
				}
			}
			check("a", contract, "Labeler", "first.trb:First", "second.trb:Second")
			check("a", contract, "label", "first.trb:label", "second.trb:label")
			check("b", contract, "Labeler", "third.trb:Third")
			check("b", contract, "label", "third.trb:label")
			check("main", use, "value: Source", "first.trb:First", "second.trb:Second")
			check("main", use, "value.label", "first.trb:label", "second.trb:label")
		})
	}
}

func TestCheckedMembersStayWithImportedDeclaration(t *testing.T) {
	for _, test := range []struct{ kind, body, call string }{
		{"record", "\tname: String\n", ""},
		{"class", "\tdef name(): String\n\t\treturn \"label\"\n\tend\n", "()"},
		{"interface", "\tname(): String\n", "()"},
	} {
		t.Run(test.kind, func(t *testing.T) {
			root := t.TempDir()
			unit := func(module, source string) compiler.SourceUnit {
				return compiler.SourceUnit{Filename: filepath.Join(root, module+".trb"), ModulePath: module, Source: []byte(source), Package: "main"}
			}
			label := func(name string) string {
				return test.kind + " Label\n" + strings.ReplaceAll(test.body, "name", name) + "end\n"
			}
			use := func(alias, spelling string) string {
				return "import { Label" + alias + " } from first\n\ndef show(value: " + spelling + "): String\n\treturn value.first_text" + test.call + "\nend\n\ndef main()\nend\n"
			}
			for _, source := range []string{use("", "Label"), use(" as Caption", "Caption")} {
				artifacts, err := compiler.CompileProject([]compiler.SourceUnit{
					unit("main", source),
					unit("first", label("first_text")),
					unit("other", label("other_text")),
					unit("unrelated", "alias Caption = String\n"),
				}, compiler.Options{Mode: "go", ModulePath: "main", Package: "main", GoModule: "example.com/labels"})
				if err != nil {
					t.Fatal(err)
				}
				var programs []*ir.Program
				for _, item := range artifacts {
					programs = append(programs, item.IR)
				}
				service := languageservice.New("go")
				service.Update(programs, "main")
				start := strings.Index(source, "first_text")
				got := service.Complete(source, start)
				_, first := findCompletion(got, "first_text")
				_, other := findCompletion(got, "other_text")
				if !first || other {
					t.Errorf("%s completion = %v", source[:strings.IndexByte(source, '\n')], labels(got))
				}
				def, ok := service.Definition(filepath.Join(root, "main.trb"), source, start+2)
				if !ok || def.Path != filepath.Join(root, "first.trb") || def.Name != "first_text" {
					t.Errorf("%s definition = (%#v,%v)", source[:strings.IndexByte(source, '\n')], def, ok)
				}
			}
		})
	}
}

func TestReferencesUseCheckedIdentityAcrossProjectFiles(t *testing.T) {
	root := t.TempDir()
	modelPath := filepath.Join(root, "models", "user.trb")
	mainPath := filepath.Join(root, "main.trb")
	modelSource := "record User\n\tname: String\nend\n\nrecord Product\n\tname: String\nend\n"
	mainSource := `import { Product, User } from models/user

def user_name(user: User): String
	local_name := user.name
	return local_name
end

def main()
	user := User.new(name: "Ada")
	product := Product.new(name: "Book")
	puts(user_name(user))
	puts(product.name)
	return
end
`
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			packageName := ""
			options := compiler.Options{Mode: mode, ModulePath: "main"}
			if mode == "go" {
				packageName = "main"
				options.Package = "main"
				options.GoModule = "example.com/references"
			}
			artifacts, err := compiler.CompileProject([]compiler.SourceUnit{
				{Filename: modelPath, ModulePath: "models/user", Package: packageName, Source: []byte(modelSource)},
				{Filename: mainPath, ModulePath: "main", Package: packageName, Source: []byte(mainSource)},
			}, options)
			if err != nil {
				t.Fatal(err)
			}
			programs := make([]*ir.Program, 0, len(artifacts))
			for _, artifact := range artifacts {
				programs = append(programs, artifact.IR)
			}
			documents := []languageservice.SemanticDocument{
				{Path: modelPath, Source: modelSource, Mode: mode, Context: languageservice.BuildContext(programs, "models/user")},
				{Path: mainPath, Source: mainSource, Mode: mode, Context: languageservice.BuildContext(programs, "main")},
			}

			fieldCursor := strings.Index(mainSource, "user.name") + len("user.na")
			fieldReferences, ok := languageservice.References(languageservice.SemanticRequest{
				Path: mainPath, Source: mainSource, Cursor: fieldCursor, Mode: mode, Context: documents[1].Context,
			}, documents, true)
			if !ok || len(fieldReferences) != 3 {
				t.Fatalf("field references=(%#v, %v), want declaration, member, and constructor keyword", fieldReferences, ok)
			}
			if declarationCount(fieldReferences, modelPath) != 1 {
				t.Fatalf("field references have no unique model declaration: %#v", fieldReferences)
			}

			typeCursor := strings.LastIndex(mainSource, "User.new") + len("Us")
			typeReferences, ok := languageservice.References(languageservice.SemanticRequest{
				Path: mainPath, Source: mainSource, Cursor: typeCursor, Mode: mode, Context: documents[1].Context,
			}, documents, true)
			if !ok || len(typeReferences) != 4 || declarationCount(typeReferences, modelPath) != 1 {
				t.Fatalf("type references=(%#v, %v), want four checked occurrences", typeReferences, ok)
			}
			constructorCursor := strings.LastIndex(mainSource, "User.new") + len("User.ne")
			if references, renameable := languageservice.References(languageservice.SemanticRequest{
				Path: mainPath, Source: mainSource, Cursor: constructorCursor, Mode: mode, Context: documents[1].Context,
			}, documents, true); renameable {
				t.Fatalf("generated constructor is renameable: %#v", references)
			}

			localCursor := strings.Index(mainSource, "return local_name") + len("return loc")
			localReferences, ok := languageservice.References(languageservice.SemanticRequest{
				Path: mainPath, Source: mainSource, Cursor: localCursor, Mode: mode, Context: documents[1].Context,
			}, documents, false)
			if !ok || len(localReferences) != 1 || localReferences[0].Declaration {
				t.Fatalf("local references=(%#v, %v), want one use without declaration", localReferences, ok)
			}
		})
	}
}

func declarationCount(references []languageservice.ReferenceInfo, path string) int {
	count := 0
	for _, reference := range references {
		if reference.Declaration && reference.Path == path {
			count++
		}
	}
	return count
}

func TestReferencesKeepShadowedBlockBindingsSeparate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.trb")
	source := `def main()
	value := 1
	[1, 2].each do |value|
		puts(value)
	end
	puts(value)
	return
end
`
	document := languageservice.SemanticDocument{Path: path, Source: source, Mode: "go", Context: languageservice.Context{TypeMembers: map[string][]languageservice.Symbol{}}}

	outerCursor := strings.LastIndex(source, "puts(value)") + len("puts(val")
	outer, ok := languageservice.References(languageservice.SemanticRequest{
		Path: path, Source: source, Cursor: outerCursor, Mode: "go", Context: document.Context,
	}, []languageservice.SemanticDocument{document}, true)
	if !ok || len(outer) != 2 {
		t.Fatalf("outer references=(%#v, %v), want declaration and final use", outer, ok)
	}

	innerCursor := strings.Index(source, "puts(value)") + len("puts(val")
	inner, ok := languageservice.References(languageservice.SemanticRequest{
		Path: path, Source: source, Cursor: innerCursor, Mode: "go", Context: document.Context,
	}, []languageservice.SemanticDocument{document}, true)
	if !ok || len(inner) != 2 {
		t.Fatalf("inner references=(%#v, %v), want block parameter and block use", inner, ok)
	}
	if outer[0].ID == inner[0].ID {
		t.Fatalf("shadowed bindings share identity %q", outer[0].ID)
	}

	// When the initializer is unfinished, its receiver still reads the
	// outer value. The later use refers to the annotated local.
	for _, tc := range []struct{ annotation, value string }{
		{"Array<Array<String>>", "[[name.upc]]"},
		{"Array<Array<String> >", "[[name.upc]]"},
		{"Array<Array<String>>?", "[[name.upc]]"},
		{"String[]", "[name.upc]"},
		{"Array<String>[]", "[[name.upc]]"},
		{"Array<String", "[name.upc]"},
		{"Hash<String, Array<String>>", "{key: [name.upc]}"},
		{"List::Entry", "entry(name.upc)"},
		{"Array<List::Entry>", "[entry(name.upc)]"},
		{"String | Integer", "name.upc"},
		{"String |\r\n\t Integer", "name.upc"},
		{`"yes" | "no"`, "answer(name.upc)"},
		{"42 | 43", "code(name.upc)"},
		{"(String) -> String", "prefix(name.upc)"},
		{"(String,\r\n\t Integer) -> String", "prefix(name.upc)"},
	} {
		t.Run(tc.annotation, func(t *testing.T) {
			text := "def main()\r\n\tname := \"Ada\"\r\n\tputs(\"📚\"); if true; mut name: " + tc.annotation +
				" := " + tc.value + "; puts(name); end\r\n\tputs(name)\r\nend\r\n"
			doc := languageservice.SemanticDocument{Path: path, Source: text, Mode: "go"}
			outer := []int{strings.Index(text, "name :="), strings.Index(text, "name.upc"), strings.LastIndex(text, "name)")}
			inner := []int{strings.Index(text, "name:"), strings.Index(text, "name)")}
			for _, uses := range [][]int{outer, inner} {
				for _, start := range uses {
					req := languageservice.SemanticRequest{Path: path, Source: text, Cursor: start + 1, Mode: doc.Mode}
					if def, ok := languageservice.RecoverDefinition(req, nil); !ok || def.Range.Start != uses[0] {
						t.Errorf("definition at %d = %+v, want %d", start, def, uses[0])
					}
					refs, ok := languageservice.References(req, []languageservice.SemanticDocument{doc}, true)
					if !ok || len(refs) != len(uses) {
						t.Fatalf("references at %d = %+v, want %v", start, refs, uses)
					}
					for i, ref := range refs {
						if ref.Range.Start != uses[i] || ref.Declaration != (i == 0) {
							t.Fatalf("references at %d = %+v, want %v", start, refs, uses)
						}
					}
				}
			}
		})
	}
}

func TestCurrentBufferReferencesInInterpolations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.trb")
	for _, tc := range []struct{ name, marked string }{
		{"initializer", "def main()\n §name := \"Ada\"\n" +
			`if true; name := "📚 #{§name.upc}"; puts(name); end; puts(§name)` + "\nend\n"},
		{"new binding", "def main()\n name := \"Ada\"\n" +
			`if true; §name := "📚 #{name.upc}"; puts(§name); end; puts(name)` + "\nend\n"},
		{"multiline initializer", "§name := \"Ada\"\nif true\n name := [1].map do |n|\n" +
			`puts(n); "#{§name.upc}"` + "\n end\n puts(name)\nend\nputs(§name)"},
		{"after conditional on same line", "def main()\n §name := \"Ada\"\n" +
			`puts("ok"); if true; name := 2; puts(name); end; puts("📚 #{§name.upc}")` + "\nend\n"},
		{"same field and label", "§name := User.new(name: \"Ada\")\n" +
			`puts("📚 name #{§name.na} / #{§name.name}")`},
		{"adjacent", "§name := \"Ada\"\n" +
			`puts("\#{name} #{§name.upc}#{§name} #{ "name" }") # name`},
		{"block in string", "name := \"outer\"\n" +
			`puts("📚 #{users.map { |§name| §name.na }[0]} #{name}")`},
		{"string in block", "name := \"outer\"\nusers.each do |§name|\n" +
			`  puts("📚 #{§name.} #{§name.name}")` + "\nend\nputs(name)"},
		{"outer", "§name := \"outer\"\n" +
			`puts("#{[User.new(name: §name)].map { |name| name.na }[0]} #{§name}")`},
		{"nested", `puts("📚 #{users.map { |§name| "#{§name.} / #{§name.name}" }[0]}")`},
		{"open", "§name := \"Ada\"\n" + `puts("📚 #{§name.upcase()} #{§name.`},
		{"parameter", "def show(§name: String)\n" + `  puts("#{§name.upc}")` + "\nend"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Mark just the intended declaration and its uses, in source order.
			var offsets []int
			var text strings.Builder
			for i, part := range strings.Split(tc.marked, "§") {
				if i > 0 {
					offsets = append(offsets, text.Len())
				}
				text.WriteString(part)
			}
			source := text.String()
			docs := []languageservice.SemanticDocument{{Path: path, Source: source, Mode: "go"}}
			for _, offset := range offsets {
				req := languageservice.SemanticRequest{Path: path, Source: source, Cursor: offset + len("name"), Mode: "go"}
				for skip := range 2 {
					got, ok := languageservice.References(req, docs, skip == 0)
					want := offsets[skip:]
					if !ok || len(got) != len(want) {
						t.Fatalf("from %d: got %+v, want offsets %v", offset, got, want)
					}
					for i, off := range want {
						if got[i].Range.Start != off || got[i].Range.End != off+len("name") || got[i].Declaration != (off == offsets[0]) {
							t.Fatalf("from %d: got %+v, want offsets %v", offset, got, want)
						}
					}
				}
			}
		})
	}
}

func TestMissingSignatureDoesNotTurnALabelIntoALocal(t *testing.T) {
	const source = "name := \"Ada\"\nmissing(name: name)\n"
	req := languageservice.SemanticRequest{
		Path: filepath.Join(t.TempDir(), "main.trb"), Source: source,
		Cursor: strings.Index(source, "name:") + 1, Mode: "go",
	}
	if target, ok := languageservice.Definition(req); ok {
		t.Errorf("unresolved label has a definition: %+v", target)
	}
	if target, ok := languageservice.RecoverDefinition(req, nil); ok {
		t.Errorf("unresolved label has a recovered definition: %+v", target)
	}
	if info, ok := languageservice.Hover(req); ok {
		t.Errorf("unresolved label has a local's hover: %+v", info)
	}
	req.Cursor = strings.LastIndex(source, "name") + 1
	if target, ok := languageservice.RecoverDefinition(req, nil); !ok || target.Range.Start != 0 {
		t.Errorf("missing definition on the argument value: %+v", target)
	}
}

func TestResultCatchBindingUsesItsOwnLexicalScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.trb")
	source := `value := load() catch |error|
	puts(error)
end
puts(error)
`
	context := languageservice.Context{TypeMembers: map[string][]languageservice.Symbol{}}
	bindingStart := strings.Index(source, "error")
	insideCursor := strings.Index(source[bindingStart+len("error"):], "error") + bindingStart + len("error") + 1
	definition, ok := languageservice.Definition(languageservice.SemanticRequest{
		Path: path, Source: source, Cursor: insideCursor, Mode: "go", Context: context,
	})
	if !ok || definition.Range.Start != bindingStart || definition.Name != "error" {
		t.Fatalf("inside definition=(%#v, %v), want catch binding at %d", definition, ok, bindingStart)
	}

	outsideCursor := strings.LastIndex(source, "error") + 1
	if definition, ok := languageservice.Definition(languageservice.SemanticRequest{
		Path: path, Source: source, Cursor: outsideCursor, Mode: "go", Context: context,
	}); ok {
		t.Fatalf("catch binding escaped its body: %#v", definition)
	}
}

func TestReferencesRenameClassFieldWithoutRemovingInstanceMarker(t *testing.T) {
	source := `class Box
	readonly @label: String := "items"
end

def main()
	box := Box.new()
	puts(box.label)
	return
end
`
	artifact := compile(t, "go", source)
	path := artifact.IR.SourcePath
	context := languageservice.BuildContext([]*ir.Program{artifact.IR}, "repl")
	document := languageservice.SemanticDocument{Path: path, Source: source, Mode: "go", Context: context}
	cursor := strings.Index(source, "box.label") + len("box.lab")
	references, ok := languageservice.References(languageservice.SemanticRequest{
		Path: path, Source: source, Cursor: cursor, Mode: "go", Context: context,
	}, []languageservice.SemanticDocument{document}, true)
	if !ok || len(references) != 2 {
		t.Fatalf("class field references=(%#v, %v)", references, ok)
	}
	declarationStart := strings.Index(source, "@label") + 1
	if references[0].Range.Start != declarationStart || source[references[0].Range.Start:references[0].Range.End] != "label" {
		t.Fatalf("class field declaration range=%#v", references[0])
	}
}

func TestHoverUsesCheckedIteratorParameterAcrossShadowing(t *testing.T) {
	const source = `def main()
	row := "outer"
	[1, 2].each do |row|
		puts(row)
	end
	puts(row)
end
`
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			artifact := compile(t, mode, source)
			service := languageservice.New(mode)
			service.Update([]*ir.Program{artifact.IR}, "repl")
			for _, tc := range []struct {
				at   int
				want string
			}{
				{strings.Index(source, "|row|") + 2, "row: Integer"},
				{strings.Index(source, "puts(row)") + 6, "row: Integer"},
				{strings.LastIndex(source, "puts(row)") + 6, "row: String"},
			} {
				hover, ok := service.Hover(source, tc.at)
				if !ok || hover.Detail != tc.want {
					t.Fatalf("Hover(%d) = %q, want %q", tc.at, hover.Detail, tc.want)
				}
			}
		})
	}
}
