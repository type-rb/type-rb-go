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

func TestCompletionInClassMethodBodies(t *testing.T) {
	const header = `def greeting(): Integer
	return 1
end
class Profile<T>
	@name: String
	@_values: Array<T>
	def initialize(name: String, values: Array<T>)
		@name = name
		@_values = values
	end
	def _join(prefix: String): String
		return prefix + @name
	end
	def greeting(): String
		return _join("hello")
	end
`
	const instance = header + "	def display(): String\n		return "
	const class = header + "	def self.example(): String\n		return "
	const tail = "\n	end\nend\n"
	const outside = instance + "greeting()" + tail + "def main()\n	"
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			for _, tc := range []struct{ source, name, insert, reject string }{
				{instance + "@na^", "@name", "@name", "name"},
				{instance + "@^", "@_values", "@_values", "greeting"},
				{instance + `"🍐 #{@na^me}"` + tail, "@name", "@name", "name"},
				{instance + "@name.upc^", "upcase", "upcase()", "positive?"},
				{instance + "@_values.ma^", "map", "map", "upcase"},
				{instance + "self.^", "_join", "_join", "initialize"},
				{instance + "self._v^", "_values", "_values", "@_values"},
				{instance + "_join(\"x\").upc^", "upcase", "upcase()", "positive?"},
				{instance + "self._join(\"x\").upc^", "upcase", "upcase()", "positive?"},
				{instance + "gre^", "greeting", "greeting()", "initialize"},
				{instance + "gre^eting()" + tail, "greeting", "greeting", "initialize"},
				{instance + "greeting().upc^", "upcase", "upcase()", "positive?"},
				{class + "self.^", "example", "example()", "greeting"},
				{class + "self.ne^", "new", "new", "_join"},
				{class + "@^", "", "", "@name"},
				{class + "_jo^", "", "", "_join"},
				{outside + "Profile<String>.new(\"Ada\", [\"a\"]).^", "greeting", "greeting()", "_join"},
				{outside + "@na^", "", "", "@name"},
				{outside + "_j^", "", "", "_join"},
			} {
				before, after, _ := strings.Cut(tc.source, "^")
				items := languageservice.Complete(languageservice.CompletionRequest{Mode: mode, Source: before + after, Cursor: len(before)})
				item, found := findCompletion(items, tc.name)
				if _, bad := findCompletion(items, tc.reject); bad || tc.name != "" && (!found || item.InsertText != tc.insert) {
					t.Errorf("completion near %q = %v, want %q (%q), reject %q", tc.source[len(header):], labels(items), tc.name, tc.insert, tc.reject)
				}
				if found && tc.name == "@name" {
					start := strings.LastIndex(before, "@")
					want := before[:start] + "@name" + strings.TrimPrefix(after, "me")
					text := before + after
					if got := text[:item.Replacement.Start] + item.InsertText + text[item.Replacement.End:]; got != want {
						t.Errorf("field replacement produced %q, want %q", got, want)
					}
				}
			}
			for _, tc := range []struct{ expression, detail string }{
				{"@na^me", "@name: String"}, {"self._va^lues", "_values: Array<T>"},
				{"gr^eeting()", "greeting(): String"}, {`"#{@name.upc^ase()}"`, "upcase"},
			} {
				before, after, _ := strings.Cut(instance+tc.expression+tail, "^")
				hover, ok := languageservice.Hover(languageservice.SemanticRequest{Source: before + after, Cursor: len(before), Mode: mode})
				if !ok || !strings.Contains(hover.Detail, tc.detail) {
					t.Errorf("hover over %s = %+v, want %s", tc.expression, hover, tc.detail)
				}
			}
			for _, access := range []string{"", "self."} {
				source := instance + access + "_join("
				help, ok := languageservice.Signatures(languageservice.SemanticRequest{Source: source, Cursor: len(source), Mode: mode})
				if !ok || help.Signatures[0].Label != "_join(prefix: String): String" {
					t.Errorf("%ssignature: %+v", access, help)
				}
			}
		})
	}
}

func TestInheritedMemberCompletionTracksTheReceiverAndItsParents(t *testing.T) {
	const source = `class Base
	def greeting(): String
		return "hello"
	end
	def _secret(): String
		return "hidden"
	end
	def self.first(): String
		return "base"
	end
end
class Mid < Base
end
class Child < Mid
	def hello(): String
		return self.greeting()
	end
	def self.last(): String
		return self.first()
	end
end
def main()
	puts(Child.new().hello())
end
`
	artifact := compile(t, "go", source)
	checked := languageservice.BuildContext([]*ir.Program{artifact.IR}, "repl")
	for _, context := range []languageservice.Context{{}, checked} {
		for _, tc := range []struct{ target, expression, want, reject string }{
			{"self.greeting()", "self.^", "hello", "_secret"},
			{"self.greeting()", "self.^", "greeting", "first"},
			{"self.greeting()", "gr^", "greeting", "first"},
			{"self.greeting()", "greeting().upc^", "upcase", "positive?"},
			{"self.greeting()", "Base.^", "first", "hello"},
			{"return self.first()", "return self.^", "first", "greeting"},
			{"Child.new().hello()", "Child.^", "first", "greeting"},
			{"Child.new().hello()", "Child.new().^", "greeting", "_secret"},
		} {
			before, after, _ := strings.Cut(strings.Replace(source, tc.target, tc.expression, 1), "^")
			items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: before + after, Cursor: len(before), Context: context})
			_, want := findCompletion(items, tc.want)
			_, bad := findCompletion(items, tc.reject)
			if !want || bad {
				t.Errorf("checked=%t, %s in %s = %v, want %s without %s", len(context.Symbols) > 0, tc.expression, tc.target, labels(items), tc.want, tc.reject)
			}
		}
	}
}

func TestCompletionPreservesMemberSpacingAndArguments(t *testing.T) {
	for _, tc := range []struct {
		body, label, want string
	}{
		{"name. upc^", "upcase", "name. upcase()"},
		{"puts(name.\n upc^)", "upcase", "puts(name.\n upcase())"},
		{"puts(name. # keep .\r\n\tupc^ase ())", "upcase", "puts(name. # keep .\r\n\tupcase ())"},
		{"puts([name.\n upc^][0])", "upcase", "puts([name.\n upcase()][0])"},
		{"labels := {by: name. # member\r\n upc^}", "upcase", "labels := {by: name. # member\r\n upcase()}"},
		{"labels := {name => name.upc^\n ()}", "upcase", "labels := {name => name.upcase\n ()}"},
		{"labels := [{by: {label: name.\n upc^}}]", "upcase", "labels := [{by: {label: name.\n upcase()}}]"},
		{"puts(maybe&.\n upc^)", "upcase", "puts(maybe&.\n upcase())"},
		{"puts(name.upc^\n ())", "upcase", "puts(name.upcase\n ())"},
		{"puts(name.upc^ # keep\n ())", "upcase", "puts(name.upcase # keep\n ())"},
		{"puts(name.upc^ # comment ()\n )", "upcase", "puts(name.upcase() # comment ()\n )"},
		{"case (name).upc^\n when \"ADA\"\n puts(name)\n end", "upcase", "case (name).upcase()\n when \"ADA\"\n puts(name)\n end"},
		{"case [name][0].upc^", "upcase", "case [name][0].upcase()"},
		{"return (name).upc^", "upcase", "return (name).upcase()"},
		{"name .\tupc^ase ()", "upcase", "name .\tupcase ()"},
		{"name.emp^ty?\t()", "empty?", "name.empty?\t()"},
		{"[name] . first () . upc^  ()", "upcase", "[name] . first () . upcase  ()"},
		{"[name] [0]. upc^", "upcase", "[name] [0]. upcase()"},
		{"maybe &. upc^  ()", "upcase", "maybe &. upcase  ()"},
		{"State:: Re^", "Ready", "State:: Ready"},
		{"answer^   ()", "answer", "answer   ()"},
		{"name.upc^\n  (name)", "upcase", "name.upcase()\n  (name)"},
		{`puts("🍐 #{name . upc^ase ()}")`, "upcase", `puts("🍐 #{name . upcase ()}")`},
	} {
		t.Run(tc.body, func(t *testing.T) {
			head := editorDeclarations + "def answer(): String\n return \"Ada\"\nend\ndef main()\n name := \"Ada\"\n maybe: String? := name\n "
			left, right, _ := strings.Cut(tc.body, "^")
			source := head + left + right + "\nend\n"
			items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: source, Cursor: len(head) + len(left)})
			item, ok := findCompletion(items, tc.label)
			if !ok {
				t.Fatalf("missing %q in %v", tc.label, labels(items))
			}
			edited := source[:item.Replacement.Start] + item.InsertText + source[item.Replacement.End:]
			if edited != head+tc.want+"\nend\n" {
				t.Fatalf("got %q, expected %q", edited[len(head):], tc.want)
			}
		})
	}
}

func TestMemberCompletionStopsAtStatementBoundary(t *testing.T) {
	for _, body := range []string{
		"name.\n upc", "name. # note\n upc", "name.\n # .\n upc",
		"[name].each { |word| word.\n upc", "visit() { name.\n upc", "visit { name.\n upc",
	} {
		prefix := "def main()\n name := \"Ada\"\n " + body
		items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: prefix, Cursor: len(prefix)})
		if _, ok := findCompletion(items, "upcase"); ok {
			t.Errorf("continued a separate statement in %q", body)
		}
	}
}

func TestDiscardedIterationParametersAreNotReadable(t *testing.T) {
	for _, tc := range []struct {
		body, label string
		want        bool
	}{
		{`["Ada"].map { |_| ^ }`, "_", false},
		{`["Ada"].map { |_| _^ }`, "_", false},
		{`["Ada"].map { |_| _.upc^ }`, "upcase", false},
		{`["Ada"].map { |_| _ }[0].upc^`, "upcase", false},
		{`["Ada"].map { |_word| _^ }`, "_word", true},
		{`["Ada"].map { |_word| _word }[0].upc^`, "upcase", true},
		{`{"one" => "Ada"}.each { |_, word| word.upc^ }`, "upcase", true},
		{`{"one" => 1}.each { |_, i| i.upc^ }`, "upcase", false},
		{`["Ada"].each.with_index { |_, i| i.to_s^ }`, "to_s", true},
	} {
		t.Run(tc.body, func(t *testing.T) {
			left, right, _ := strings.Cut("def main()\n "+tc.body+"\nend\n", "^")
			items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: left + right, Cursor: len(left)})
			if _, ok := findCompletion(items, tc.label); ok != tc.want {
				t.Fatalf("completion %q present = %v, want %v", tc.label, ok, tc.want)
			}
		})
	}
}

func TestCompletionAfterDuplicateBinding(t *testing.T) {
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			const start = "def main()\n name := \"Ada\"\n"
			for _, tc := range []struct{ body, want, reject string }{
				{"name := name.upc^", "upcase", "positive?"},
				{"if true; name: Integer := name.upc^ase().size() # end", "upcase", "positive?"},
				{"name := greet(\n name.upc^\n)", "upcase", "positive?"},
				{"name := [\n name.upc^\n]", "upcase", "positive?"},
				{"name := [:return,\n name.upc^]", "upcase", "positive?"},
				{"name := \"Hi\" + # continue\n\n name.upc^", "upcase", "positive?"},
				{"name := [1].map { |v| local := name.upc^; puts(v) }", "upcase", "positive?"},
				{"name := [1].map do |v|\n local := name.upc^\n puts(v)\nend", "upcase", "positive?"},
				{"name := if true\n value := name.upc^\nelse\n 1\nend", "upcase", "positive?"},
				{"if true\n name := [\n other := name.upc^]\nend", "", "upcase"},
				{"if true\n name := greet(\n other := nam^\n )\nend", "", "name"},
				{"if true\n mut name: Array<String> := [\n other := name.si^", "", "size"},
				{"if true\n name := [\n other := \"📚 #{name.upc^}\"", "", "upcase"},
				{"if true\n name := [\n return name.upc^", "", "upcase"},
				{"if true\n name := [\n other := :name.upc^", "upcase", "positive?"},
				{"if true\n name := [\n other := [2].map { |name| name.pos^ }", "positive?", "upcase"},
				{"if true\n name := [\n other := [2].map { |name| name.upc^ }", "", "upcase"},
				{"if true\n name :=\n other := nam^", "", "name"},
				{"if true\n name := # incomplete\n other := name.upc^", "", "upcase"},
				{"if true; name := [1; puts(name.upc^)", "", "upcase"},
				{"if true; name := [1; puts(na^me)", "", "name"},
				{"name := [1].map { |n|\n puts(n); name.upc^\n}", "upcase", "positive?"},
				{"name := [1].map do |n|\n puts(n)\n name.upc^\nend", "upcase", "positive?"},
				{"name := if true\n name.upc^\nelse\n \"other\"\nend", "upcase", "positive?"},
				{"name: Integer := name.upc^ase().size()", "upcase", "positive?"},
				{"mut name := \"📚 #{name.upc^}\"", "upcase", "positive?"},
				{"[1].each { |name| name := name.pos^ }", "positive?", "upcase"},
				{"if true\n name: Integer := name.si^ze()\nend", "size", "positive?"},
				{"if true\n name: Integer := name.size()\n puts(name.pos^)\nend", "positive?", "upcase"},
				{"name := unknown()\n puts(nam^)", "", "name"},
				{"name := unknown()\n puts(name.upc^)", "", "upcase"},
				{"name := unknown()\n puts((name).upc^)", "", "upcase"},
				{"name := unknown()\n puts(name.strip().upc^)", "", "upcase"},
				{"name := unknown()\n puts(\"📚 #{name.upc^}\")", "", "upcase"},
				{"name := 2\n puts(name.pos^)", "", "positive?"},
				{"mut name: Integer := 2\n puts(name.pos^)", "", "positive?"},
				{"name := 2\n puts(name.upc^)", "", "upcase"},
				{"name := 2\n puts(name.^)", "", "upcase"},
				{"name := 2; puts(name.^", "", "positive?"},
				{"name := \"Bee\"; puts((name).upc^", "", "upcase"},
				{"name := \"Bee\"; puts(\"📚 ; #{name.upc^", "", "upcase"},
				{"name := \"Bee\"; puts(name.^ # ;", "", "upcase"},
				{"[1].each { |name| name := \"Bee\"; puts(name.upc^", "", "upcase"},
				{"if true\n [1].each { |name|\n name := 2\n puts(name.pos^", "", "positive?"},
				{"[1].each { |n| if true; name := n; name := \"B\"; puts(name.upc^", "", "upcase"},
				{"puts(name.upc^)\n name := 2", "upcase", "positive?"},
				{"name = invalid()\n puts(name.upc^)", "upcase", "positive?"},
				{"other := 1\n other := unknown()\n puts(name.upc^)", "upcase", "positive?"},
				{"if true\n name := 2\n puts(name.pos^)\nend", "positive?", "upcase"},
				{"if true\n name := 2\n name := unknown()\nend\n puts(name.upc^)", "upcase", "positive?"},
				{"name := unknown()\n [3].each { |name| puts(name.pos^) }", "positive?", "upcase"},
				{"name := unknown()\n puts(:name.upc^)", "upcase", "positive?"},
			} {
				source := start + strings.Replace(tc.body, "^", "", 1) + "\nend\n"
				cursor := len(start) + strings.Index(tc.body, "^")
				items := languageservice.Complete(languageservice.CompletionRequest{Mode: mode, Source: source, Cursor: cursor})
				_, want := findCompletion(items, tc.want)
				_, reject := findCompletion(items, tc.reject)
				if tc.want != "" && !want || reject {
					t.Errorf("Complete(%q) = %v, want %q, reject %q", tc.body, labels(items), tc.want, tc.reject)
				}
			}
			for _, tc := range []struct{ body, want string }{
				{"name := na^me.upcase()", "name: String"},
				{"if true\n na^me: Integer := name.size()\nend", "name: Integer"},
				{"if true; na^me: Integer := name.size(); end", "name: Integer"},
				{"la^bel := \"a;b\"; label := 1; puts(label)", "label: String"},
				{"la^bel := \"Ada\"; if true; label := 2; puts(label); end", "label: String"},
				{"if true; na^me: Integer := name.size(); name := 2; end", "name: Integer"},
				{"if true; name: Integer := na^me.size(); end", "name: String"},
				{"name := 2\n puts(na^me)", ""},
				{"if true\n name := [\n other := na^me", ""},
				{"if true\n name := [\n other := :na^me", "String"},
				{"name := [1].map { |n| x := na^me }", "name: String"},
				{"name := unknown()\n puts(name.up^case())", ""},
				{"name := unknown()\n puts(:na^me)", "String"},
				{"other := 2\n other := 1\n puts(na^me)", "name: String"},
				{"puts(na^me)\n name := 1", "name: String"},
				{"if true\n name := 2\n puts(na^me)\nend", "name: Integer"},
			} {
				before, after, _ := strings.Cut(tc.body, "^")
				hover, ok := languageservice.Hover(languageservice.SemanticRequest{
					Mode: mode, Source: start + before + after + "\nend\n", Cursor: len(start) + len(before),
				})
				if ok != (tc.want != "") || hover.Detail != tc.want {
					t.Errorf("Hover(%q) = (%q, %v), want %q", tc.body, hover.Detail, ok, tc.want)
				}
			}
		})
	}
}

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
		{"greet(\"Ada\", # volume\n lo^)", "loud:", "loud: "},
		{"greet(\"Ada\", # 📚\r\n lo^ud: true)", "loud:", "loud"},
		{"greet(\"Ada\", # already set\n lo^, loud: false)", "loud:", ""},
		{"greet(\"Ada\", # lo^\n loud: false)", "loud:", ""},
		{":greet(\"Ada\", lo^)", "loud:", ""},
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

func TestCompleteImportedAndNestedTypesBeforeChecking(t *testing.T) {
	const process = "import { Process as Runner } from trb/std/process\n"
	const date = "import { Date as Day } from trb/std/time\n"
	const local = "module Net\n record Header<T>\n  value: T\n end\nend\n"
	const both = "module Left\n record Item\n  first: String\n end\nend\nmodule Right\n record Item\n  other: Integer\n end\nend\n"
	const clash = date + "record Date\n stamp: Integer\nend\n"
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			candidates := languageservice.StandardImportCandidates(mode)
			for _, tc := range []struct{ header, body, want, edit string }{
				{process, "Runner::Ou^", "Output", "Output"},
				{process, "Runner.Output.ne^", "new", "new"},
				{process, "Runner::Output.new(stdou^)", "stdout:", "stdout: "},
				{process, "Runner::Output.new(status: 0, stdout: \"ok\", stderr: \"\", success: true).stdou^", "stdout", "stdout"},
				{process + "def use(x: Runner::Output)\n x.stdout.upc^\nend\n", "", "upcase", "upcase()"},
				{date, "Day.ne^", "new", "new"},
				{"import { Path as Host } from trb/std/path\n", "Host.new(\"a\").join(leaf).to_^", "to_s", "to_s()"},
				{clash, "Day.new(2025, 1, 2).add_days(1).ye^", "year", "year()"},
				{date, "Day.new(2025, 1, 2).ye^", "year", "year()"},
				{clash + "def use(x: Day)\n x.ye^\nend\n", "", "year", "year()"},
				{clash, "Date.new(stamp: 1).sta^", "stamp", "stamp"},
				{"import trb/std/path\n", `Path.new("a").jo^`, "join", "join"},
				{"import trb/std/unit\n", "Unit.ne^", "new", "new()"},
				{"import { IndexLookupError } from trb/std/errors\n", "IndexLookupError.new(ind^)", "index:", "index: "},
				{local, "Net::He^", "Header", "Header"},
				{local, "Net::Header<String>.ne^", "new", "new"},
				{local, "Net::Header<String>.new(val^)", "value:", "value: "},
				{local, `Net::Header<String>.new(value: "ok").value.upc^`, "upcase", "upcase()"},
				{both + "def use(row: Right::Item)\n row.oth^\nend\n", "", "other", "other"},
			} {
				before, after, _ := strings.Cut(tc.header+"def main()\n "+tc.body+"\nend\n", "^")
				items := languageservice.Complete(languageservice.CompletionRequest{Source: before + after, Cursor: len(before), Mode: mode, Candidates: candidates, RepairImports: true})
				count := 0
				for _, item := range items {
					if item.Label == tc.want {
						count++
						if item.InsertText != tc.edit || len(item.AdditionalEdits) != 0 {
							t.Errorf("%s: got %#v, want %q without another import", before, item, tc.edit)
						}
					}
				}
				if count != 1 {
					t.Errorf("%q: want one %s, got %v", before, tc.want, labels(items))
				}
			}
		})
	}
}

func TestCompleteImportedTypesRespectsOwnership(t *testing.T) {
	candidates := languageservice.StandardImportCandidates("go")
	for _, tc := range []struct{ header, body, reject string }{
		{"import trb/std/file\n", "File.ne", "new"},
		{"import trb/std/process\n", "Process::Output.stdout.upc", "upcase"},
		{"import { Date } from trb/std/time\n", "Date.year().po", "positive?"},
		{"import { Date as Day } from trb/std/time\nrecord Date\n stamp: Integer\nend\n", "Day.new(2025, 1, 2).add_days(1).sta", "stamp"},
		{"record Path\n label: String\nend\n", "Path.new(label: \"a\").jo", "join"},
		{"import { File as Stream } from trb/std/file\n", "Stream.ne", "new"},
		{"import trb/std/dir\n", "Dir.ne", "new"},
		{"import { RelativePath } from trb/std/path\n", "RelativePath.ne", "new"},
		{"import { Process as Runner } from trb/std/process\n", "Runner::Output.", "stdout"},
		{"module Set\n record Entry\n  item: String\n end\nend\n", "Entry.ne", "new"},
		{"record Date\n stamp: Integer\nend\n", "Date.new(stamp: 1).ye", "year"},
	} {
		source := tc.header + "def main()\n " + tc.body
		items := languageservice.Complete(languageservice.CompletionRequest{Source: source + "\nend\n", Cursor: len(source), Mode: "go", Candidates: candidates, RepairImports: true})
		if _, ok := findCompletion(items, tc.reject); ok {
			t.Errorf("%q: unexpected %q in %v", source, tc.reject, labels(items))
		}
	}
}

func TestCompleteConstructorsInCheckedSessionImports(t *testing.T) {
	for _, tc := range []struct{ header, source, want string }{
		{"import trb/std/path", "Path.ne", "new"},
		{"import trb/std/path as Host", "Host.ne", "new"},
		{"import trb/std/path as Host", "Host.new(\"a\").jo", "join"},
		{"import { Date as Day } from trb/std/time\nrecord Date\n stamp: Integer\nend", "Day.new(2025, 1, 2).add_days(1).ye", "year"},
		{"import { Process as Runner } from trb/std/process", "Runner::Output.new(stdout: \"ok\", stde", "stderr:"},
		{"import trb/std/path", `Path.new("a").jo`, "join"},
		{"import { Date as Day } from trb/std/time", "Day.ne", "new"},
		{"import trb/std/process", "Process::Output.ne", "new"},
		{"import trb/std/process", "Process::Output.new(stdou", "stdout:"},
		{"import { IndexLookupError } from trb/std/errors", "IndexLookupError.ne", "new"},
	} {
		a := compile(t, "go", tc.header+"\n")
		service := languageservice.New("go")
		service.SetCandidates(languageservice.StandardImportCandidates("go"))
		service.Update([]*ir.Program{a.IR}, "repl")
		items := service.Complete(tc.source, len(tc.source))
		item, ok := findCompletion(items, tc.want)
		if !ok || len(item.AdditionalEdits) != 0 {
			t.Errorf("%q: got %v, want %s without an extra import", tc.source, labels(items), tc.want)
		}
	}
}

func TestConstructorCompletionPropagatesOnlyRequiredImport(t *testing.T) {
	candidates := languageservice.StandardImportCandidates("go")
	for _, tc := range []struct{ expr, want, addition string }{
		{"Date.ne", "new", "import { Date } from trb/std/time\n"},
		{"Date.new(2025, 1, 2).ye", "year", "import { Date } from trb/std/time\n"},
		{"Date.new(2025, 1, 2).year().po", "positive?", "import { Date } from trb/std/time\n"},
		{"Process::Output.new(stdou", "stdout:", "import trb/std/process\n"},
		{"IndexLookupError.new(ind", "index:", "import { IndexLookupError } from trb/std/errors\n"},
		{"Process.Output.ne", "new", "import trb/std/process\n"},
	} {
		for _, repair := range []bool{true, false} {
			items := languageservice.Complete(languageservice.CompletionRequest{Source: tc.expr, Cursor: len(tc.expr), Mode: "go", Candidates: candidates, RepairImports: repair})
			item, ok := findCompletion(items, tc.want)
			if !ok || len(item.AdditionalEdits) != 1 || item.AdditionalEdits[0].NewText != tc.addition || item.AdditionalEdits[0].Range != (languageservice.OffsetRange{}) {
				t.Errorf("Complete(%q, repair=%v): got %+v, want %s with %q", tc.expr, repair, item, tc.want, tc.addition)
			}
		}
	}
}
