package languageservice_test

import (
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/languageservice"
)

const editorDeclarations = `record User
  name: String
  age: Integer
end
class Box<T>
  readonly @label: String
  @_value: T
  def initialize(label: String, value: T)
    @label = label
    @_value = value
  end
  def read(): T
    return @_value
  end
  def _hidden(): T
    return @_value
  end
end
newtype Label = String do
  private new
  def self.parse(text: String): Label
    return self.new(text)
  end
  def text(): String
    return value()
  end
end
enum State
  Ready = "ready"
  Done = "done"
  def ready?(): Boolean
    return self == State::Ready
  end
end
module Greeter
  def self.greet(name: String): String
    return "hello " + name
  end
end
`

func TestMemberCompletionBeforeFirstSuccessfulCheck(t *testing.T) {
	for _, test := range []struct{ source, want, reject string }{
		{"User.", "new", "name"},
		{`User.new(name: "Ada", age: 1).`, "name", "new"},
		{`User.new(name: "Ada", age: 1).name.`, "upcase", "positive?"},
		{`Box<String>.new("title", "Ada").`, "read", "_hidden"},
		{`Box<String>.new("title", "Ada").read().`, "upcase", "positive?"},
		{`Box<Array<String>>.new("title", ["Ada"]).read().first().`, "upcase", "positive?"},
		{"Label.", "parse", "new"},
		{`Label.parse("Ada").`, "text", "parse"},
		{`Label.parse("Ada").value().`, "upcase", "positive?"},
		{"State::Re", "Ready", "ready?"},
		{"State::", "Ready", "from_raw"},
		{"State.", "from_raw", "Ready"},
		{"State::Ready.", "ready?", "from_raw"},
		{"State.from", "from_raw", "ready?"},
		{"Greeter.gr", "greet", "new"},
		{`Greeter.greet("Ada").`, "upcase", "positive?"},
	} {
		prefix := editorDeclarations + "def main()\n  " + test.source
		items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: prefix + "\nend\n", Cursor: len(prefix)})
		_, want := findCompletion(items, test.want)
		_, reject := findCompletion(items, test.reject)
		if !want || reject {
			t.Errorf("Complete(%q)=%v, want %q, reject %q", test.source, labels(items), test.want, test.reject)
		}
	}
}

func TestMemberCompletionFollowsIndexedAndGenericResults(t *testing.T) {
	const head = `def describe<T>(value: T): String
  return "text"
end
def demo(names: Array<String>?)
  `
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`describe<Array<String>>(["Ada"]).upc^`, true},
		{"names[0].upc^", false},
		{"if names != nil\n    names[0].upc^\n  end", true},
	} {
		before, after, _ := strings.Cut(tc.body, "^")
		items := languageservice.Complete(languageservice.CompletionRequest{
			Mode: "go", Source: head + before + after + "\nend\n", Cursor: len(head + before),
		})
		if _, found := findCompletion(items, "upcase"); found != tc.want {
			t.Errorf("upcase in %q: %v, want %v", tc.body, labels(items), tc.want)
		}
	}
}

func TestCompletionPreservesConditionalValuesAndNullableTypes(t *testing.T) {
	for _, tc := range []struct{ source, label, edited string }{
		{"label := true ? \"other\" : na^", "name", "label := true ? \"other\" : name"},
		{"label := name.empty?() ? \"other\" : na^", "name", "label := name.empty?() ? \"other\" : name"},
		{"label: Byt^? := nil", "Bytes", "label: Bytes? := nil"},
		{"label: St^ring? := nil", "String", "label: String? := nil"},
		{"name.em^pty?()", "empty?", "name.empty?()"},
	} {
		prefix := "def main()\n name := \"Ada\"\n "
		left, right, _ := strings.Cut(tc.source, "^")
		source := prefix + left + right + "\nend\n"
		items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: source, Cursor: len(prefix) + len(left)})
		item, ok := findCompletion(items, tc.label)
		if !ok {
			t.Errorf("Complete(%q) missing %q in %v", tc.source, tc.label, labels(items))
			continue
		}
		got := source[:item.Replacement.Start] + item.InsertText + source[item.Replacement.End:]
		if got != prefix+tc.edited+"\nend\n" {
			t.Errorf("completion in %q produced %q", tc.source, got)
		}
	}
}

func TestTopLevelCompletionExcludesClosedDeclarationMembers(t *testing.T) {
	source := editorDeclarations + "def identity<Value>(value: Value): Value\n return value\nend\n" +
		"def main()\n "
	items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: source, Cursor: len(source)})
	for _, name := range []string{"User", "Box", "State", "Greeter", "identity", "main"} {
		if _, ok := findCompletion(items, name); !ok {
			t.Errorf("missing visible declaration %s", name)
		}
	}
	for _, name := range []string{"initialize", "read", "_hidden", "ready?", "greet", "Value", "T", "value"} {
		if _, ok := findCompletion(items, name); ok {
			t.Errorf("completion leaked %s from a closed scope", name)
		}
	}
	source = "class Box<T>\n def get(): T\n  value: T"
	items = languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: source, Cursor: len(source)})
	if _, ok := findCompletion(items, "T"); !ok {
		t.Fatal("missing type parameter within the enclosing class")
	}
}

func TestGenericEnumCompletionBeforeCheckingImports(t *testing.T) {
	candidates := languageservice.StandardImportCandidates("go")
	for _, prefix := range []string{"import trb/std/result\n", "import { Result } from trb/std/result\n", ""} {
		source := prefix + "def main()\n answer := Result<Integer, String>::O"
		items := languageservice.Complete(languageservice.CompletionRequest{
			Source: source, Cursor: len(source), Mode: "go", Candidates: candidates, RepairImports: true,
		})
		item, ok := findCompletion(items, "Ok")
		if !ok || item.Kind != languageservice.CompletionEnumMember || !strings.Contains(item.Detail, "Integer") || (len(item.AdditionalEdits) != 0) != (prefix == "") {
			t.Errorf("completion after %q: %+v", prefix, items)
		}
	}
}

func TestGenericInstanceDetailAndInterpolationHover(t *testing.T) {
	service := languageservice.New("go")
	service.Update([]*ir.Program{compile(t, "go", editorDeclarations).IR}, "repl")
	for _, test := range []struct{ source, detail string }{
		{`Box<String>.new("title", "Ada").re`, "read(): String"},
		{`Box<Integer>.new("title", 3).re`, "read(): Integer"},
	} {
		items := service.Complete(test.source, len(test.source))
		item, ok := findCompletion(items, "read")
		if !ok || item.Detail != test.detail {
			t.Errorf("Complete(%q): %+v, want %q", test.source, items, test.detail)
		}
	}
	source := "name := \"Ada\"\n" + `puts("🍐 #{name.upcase()}")`
	start := strings.Index(source, "upcase")
	got, ok := languageservice.Hover(languageservice.SemanticRequest{Source: source, Cursor: start + 1, Mode: "go"})
	if !ok || got.Detail != "upcase(): String" || got.Range.Start != start || got.Range.End != start+len("upcase") {
		t.Errorf("interpolated hover: %+v, ok=%v", got, ok)
	}
}

func TestArgumentLabelEditsRespectCallShape(t *testing.T) {
	const decl = "record User\n name: String\n age: Integer\nend\ndef greet(name: String, *, loud: Boolean = false): String\n return name\nend\n"
	for _, tc := range []struct{ text, label, insertion string }{
		{"User.new(na^", "name:", "name: "},
		{"User.new(na^me: \"Ada\", age: 2)", "name:", "name"},
		{"User.new(name: \"Ada\", na^)", "name:", ""},
		{"User.new(na^, name: \"Ada\")", "name:", ""},
		{"User.new(name: greet(\"Ada\", loud: false), ag^)", "age:", "age: "},
		{"greet(\"Ada\", lo^)", "loud:", "loud: "},
		{"greet(\"Ada\", lo^, loud: true)", "loud:", ""},
		{"greet(lo^)", "loud:", ""},
		{"greet(\"Ada\", loud: lo^)", "loud:", ""},
		{"greet(\"Ada\", [1, lo^])", "loud:", ""},
		{"greet(na^)", "name:", ""},
	} {
		query := decl + "def main()\n " + tc.text + "\nend\n"
		cursor := strings.IndexByte(query, '^')
		items := languageservice.Complete(languageservice.CompletionRequest{Source: strings.Replace(query, "^", "", 1), Cursor: cursor, Mode: "go"})
		match, ok := findCompletion(items, tc.label)
		if ok != (tc.insertion != "") || match.InsertText != tc.insertion {
			t.Errorf("Complete(%q): %q = %+v, want insertion %q", tc.text, tc.label, match, tc.insertion)
		}
	}
}

func TestImportedCompletionRespectsLocalName(t *testing.T) {
	candidates := languageservice.StandardImportCandidates("go")
	source := "import { Result as Outcome } from trb/std/result\ndef main()\n "
	context := languageservice.WithVisibleImports(languageservice.Context{}, candidates, source)
	for _, test := range []struct {
		expr, member string
		visible      bool
	}{
		{"Outcome<Integer, String>::Ok(", "Ok", true},
		{"Result<Integer, String>::Ok(", "Ok", false},
		{"Math.pow(", "pow", false},
	} {
		query := source + test.expr
		help, ok := languageservice.Signatures(languageservice.SemanticRequest{Mode: "go", Context: context, Source: query, Cursor: len(query)})
		if ok != test.visible || ok && !strings.Contains(help.Signatures[0].Label, test.member+"(") {
			t.Errorf("Signatures(%q) = %+v, visible=%v", test.expr, help, ok)
		}
	}
	query := source + "Outcome<Integer, String>::O"
	items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Candidates: candidates, RepairImports: true, Source: query, Cursor: len(query)})
	item, ok := findCompletion(items, "Ok")
	if !ok || len(item.AdditionalEdits) != 0 || !strings.Contains(item.Detail, "Integer") {
		t.Fatalf("aliased completion: %+v", items)
	}
}

func TestMemberCompletionUsesCheckedBodyTypes(t *testing.T) {
	for _, tc := range []string{
		"class Person\n @name: String\n def initialize(name: String)\n @name = name\n end\n def text(): String\n return @name.upc^\n end\nend\n",
		"class Person\n def name(): String\n return \"Ada\"\n end\n def text(): String\n return self.name().upc^\n end\nend\n",
		"def display(enabled: Boolean)\n name := if enabled\n \"yes\"\n else\n \"no\"\n end\n puts(name.upc^)\nend\n",
		"def display()\n echo := fn(s: String): String\n return s\n end\n puts(echo(\"Ada\").upc^)\nend\n",
	} {
		before, after, _ := strings.Cut(tc, "^")
		items := languageservice.Complete(languageservice.CompletionRequest{
			Source: before + after, Cursor: len(before), Mode: "go",
		})
		if item, ok := findCompletion(items, "upcase"); !ok || item.InsertText != "upcase()" {
			t.Errorf("expected String members in %q, got %v", tc, labels(items))
		}
	}
}
