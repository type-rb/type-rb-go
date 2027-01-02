package languageservice_test

import (
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/languageservice"
)

const unionArm = "def show(entry: Integer | String): String\n case entry\n when String(label)\n  return "
const enumHeader = "enum Entry<T>\n Named(id: Integer, *, text: T, old: String)\n Missing(reason: String)\nend\n"
const enumArm = enumHeader + "def show(entry: Entry<String>): String\n case entry\n when Entry::Named(id, old: previous, text: label)\n  return "
const catchArm = "import trb/std/result\ndef main()\n outcome := Result<Integer, String>::Ok(1)\n value := outcome catch |problem|\n  "
const resultArm = "import trb/std/result\ndef show(entry: Result<Integer, String>): String\n case entry\n when Result::Ok(value)\n  return "

func TestPendingPatternCompletion(t *testing.T) {
	candidates := languageservice.StandardImportCandidates("go")
	for _, tc := range []struct{ source, name, detail string }{
		{"import trb/std/result\nalias Response<T> = Result<T, String>\ndef show(value: Response<Integer>)\n case value\n when Response::Ok(number)\n  nu‸", "number", "Integer"},
		{"import { Result as Outcome } from trb/std/result\ndef show(value: Outcome<Integer, String>)\n return value catch |problem|\n  pr‸", "problem", "String"},
		{enumHeader + "alias Alias = Entry<String>\ndef show(value: Alias)\n case value\n when Alias::Named(id, old: previous, text: label)\n  lab‸", "label", "String"},
		{"def show(value: \"apple\" | \"pear\")\n value.upc‸", "upcase", "String"},
		{"alias Fruit = \"apple\" | \"pear\"\ndef show(value: Fruit)\n value.upc‸", "upcase", "String"},
		{"def show(value: 1 | 2)\n value.to_s‸", "to_s", "String"},
		{unionArm + "lab‸", "label", "String"},
		{unionArm + "label.upc‸", "upcase", "String"},
		{unionArm + `"🍐 #{label.upc‸}"`, "upcase", "String"},
		{unionArm + "label\n when Integer(count)\n  return co‸", "count", "Integer"},
		{enumArm + "lab‸", "label", "String"},
		{enumArm + "pre‸", "previous", "String"},
		{enumArm + "id‸", "id", "Integer"},
		{enumArm + `"old #{label.upc‸}"`, "upcase", "String"},
		{strings.Replace(enumArm, "Entry::", "Entry<String>::", 1) + "label.upc‸", "upcase", "String"},
		{strings.Replace(enumArm, "text: label", "text: _label", 1) + "_la‸", "_label", "String"},
		{catchArm + "puts(pr‸)", "problem", "String"},
		{catchArm + "puts(problem.upc‸)", "upcase", "String"},
		{resultArm + "va‸", "value", "Integer"},
		{resultArm + "value.to_s()\n when Result::Err(problem)\n  return pr‸", "problem", "String"},
		{"def show(value: Integer | String)\n puts(va‸)", "value", "Integer | String"},
		{"def run(transform: (Integer) -> String, *, times: Integer)\n tr‸", "transform", "(Integer) -> String"},
		{"def run(transform: (Integer) -> String, *, times: Integer)\n ti‸", "times", "Integer"},
		{"def run(transform: (Integer) -> String)\n transform(1).upc‸", "upcase", "String"},
		{"def run(callback: () -> Array<String>)\n callback()[0].upc‸", "upcase", "String"},
	} {
		before, after, _ := strings.Cut(tc.source, "‸")
		items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: before + after, Cursor: len(before), Candidates: candidates})
		item, ok := findCompletion(items, tc.name)
		if !ok || !strings.Contains(item.Detail, tc.detail) {
			t.Errorf("at %q expected %s with type %s, got %v / %q", tc.source, tc.name, tc.detail, ok, item.Detail)
		}
	}
}

func TestPatternLabelsFollowTheSelector(t *testing.T) {
	const start = enumHeader + "def show(value: Entry<String>, text: Integer)\n case value\n when Entry::Named("
	for _, tc := range []struct{ suffix, insert string }{
		{"id, old: previous, te‸", "text: "},
		{"id, te‸xt: value, old: previous)", "text"},
		{"id, old: previous, ‸)", "text: "},
		{"id, text: value, te‸", ""},
		{"id, text: te‸)", ""},
		{"te‸", ""},
	} {
		before, after, _ := strings.Cut(start+tc.suffix, "‸")
		items := languageservice.Complete(languageservice.CompletionRequest{Source: before + after, Cursor: len(before), Mode: "go"})
		if tc.insert == "" {
			if len(items) != 0 {
				t.Errorf("binding slot %q offered %v", tc.suffix, items)
			}
			continue
		}
		if len(items) != 1 || items[0].Label != "text:" || items[0].Detail != "text: String" || items[0].InsertText != tc.insert {
			t.Errorf("at %q expected only the text label with type String, got %v", tc.suffix, items)
		}
	}
	call := start + "id, text: "
	help, ok := languageservice.Signatures(languageservice.SemanticRequest{Source: call, Cursor: len(call), Mode: "go"})
	if !ok || help.ActiveParameter != 1 || len(help.Signatures[0].Parameters) != 3 || help.Signatures[0].Parameters[1].Label != "text: String" {
		t.Errorf("pattern signature: %+v", help)
	}
	for _, tc := range []struct{ source, detail string }{
		{start + "id, te‸xt: str, old: prev)", "text: String"},
		{start + "id, text: st‸r, old: prev)", "str: String"},
		{enumHeader + "def main()\n item:=Entry<String>::Named(1, te‸xt: \"x\", old: \"y\")\nend\n", "text: String"},
		{"def greet<T>(id: T, *, name: String)\nend\ndef main()\n greet<Integer>(1, na‸me: \"Ada\")\nend\n", "name: String"},
	} {
		before, after, _ := strings.Cut(tc.source, "‸")
		h, ok := languageservice.Hover(languageservice.SemanticRequest{Source: before + after, Cursor: len(before), Mode: "go"})
		if !ok || h.Detail != tc.detail {
			t.Errorf("hover %q got %q want %q", tc.source, h.Detail, tc.detail)
		}
	}
}

func TestPatternSignatureAndDeclaredPayload(t *testing.T) {
	for _, tc := range []struct{ source, expected string }{
		{strings.Replace(enumHeader, "text: T", "te‸xt: T", 1), "text: T"},
		{strings.Replace(enumArm, "::Named", "::Na‸med", 1), "text: String"},
		{strings.Replace(enumArm, "text: label", "te‸xt: label", 1), "text: String"},
	} {
		a, b, _ := strings.Cut(tc.source, "‸")
		h, ok := languageservice.Hover(languageservice.SemanticRequest{Source: a + b, Cursor: len(a), Mode: "go"})
		if !ok || !strings.Contains(h.Detail, tc.expected) {
			t.Errorf("hover %q: %q, want %q", tc.source, h.Detail, tc.expected)
		}
	}
	const source = "def decorate(id: Integer, ok: Boolean = 1 < 2, *, text: String)\n puts(text)\nend\n"
	for _, tc := range []struct {
		call   string
		active int
	}{
		{"decorate(1, te‸xt: \"Ada\")", 2},
		{"decorate(1, ‸", 1},
		{"decorate(use<String, Integer>(1), ‸", 1},
		{"decorate(1, 1 < 2, te‸xt: \"Ada\")", 2},
	} {
		a, b, _ := strings.Cut(source+tc.call, "‸")
		help, ok := languageservice.Signatures(languageservice.SemanticRequest{Source: a + b, Cursor: len(a), Mode: "go"})
		if !ok || help.ActiveParameter != tc.active {
			t.Errorf("signature %q: %+v", tc.call, help)
		}
	}
}

func TestCompletionUsesTheTypeOfTheWholeInitializer(t *testing.T) {
	const header = "def greet(ok: Boolean, count: Integer)\n "
	for _, tc := range []struct{ value, typ, prefix, label string }{
		{`ok ? "Ada" : "Grace"`, "String", "upc", "upcase"},
		{`(ok ? "Ada" : "Grace")`, "String", "upc", "upcase"},
		{`ok ? ["Ada"] : ["Grace"]`, "Array<String>", "joi", "join"},
		{"if ok\n  \"Ada\"\n else\n  \"Grace\"\n end", "String", "upc", "upcase"},
		{`ok ? {n: 2} : {n: 6}`, "Hash<String, Integer>", "siz", "size"},
		{"count > 2", "Boolean", "to_s", "to_s"},
		{"1 + 0.5", "Float", "to_i", "to_i"},
		{`"A" == "B"`, "Boolean", "to_s", "to_s"},
		{"(\n  \"Ada\". # continued in parentheses\n  upcase()\n )", "String", "upc", "upcase"},
	} {
		for _, mut := range []string{"", "mut "} {
			before := header + mut + "item := " + tc.value + "\n puts(item." + tc.prefix
			for _, tail := range []string{"", "())\nend\n", ")\nend\n"} {
				src := before + tail
				items := languageservice.Complete(languageservice.CompletionRequest{Source: src, Cursor: len(before), Mode: "go"})
				if _, ok := findCompletion(items, tc.label); !ok {
					t.Errorf("completion for %q: want %s, got %v", src, tc.label, items)
				}
				hover, ok := languageservice.Hover(languageservice.SemanticRequest{Source: src, Cursor: strings.LastIndex(src, "item.") + 1, Mode: "go"})
				if !ok || hover.Detail != "item: "+tc.typ {
					t.Errorf("hover for %q: %q, want item: %s", src, hover.Detail, tc.typ)
				}
			}
		}
	}

	for _, decl := range []string{"def greet(items: String[])\n", header + "items: String[] := load()\n"} {
		src := decl + " puts(items.joi"
		items := languageservice.Complete(languageservice.CompletionRequest{Source: src, Cursor: len(src), Mode: "go"})
		if _, ok := findCompletion(items, "join"); !ok {
			t.Errorf("missing array method for %q: %v", src, items)
		}
	}

	incomplete := header + "item := ok ? \"Ada\" : nil\n puts(item)"
	hover, _ := languageservice.Hover(languageservice.SemanticRequest{Source: incomplete, Cursor: strings.LastIndex(incomplete, "item"), Mode: "go"})
	if hover.Detail == "item: Boolean" {
		t.Errorf("reported the condition as the result of an invalid branch: %+v", hover)
	}

	for _, tc := range []struct{ declaration, detail string }{
		{"item", "item"},
		{"item: Any", "item: Any"},
		{"item: String", "item: String"},
	} {
		src := header + tc.declaration + " := \"Ada\".\n puts(item)"
		got, ok := languageservice.Hover(languageservice.SemanticRequest{Source: src, Cursor: strings.LastIndex(src, "item"), Mode: "go"})
		if !ok || got.Detail != tc.detail {
			t.Errorf("hover for %q: %q, want %q", src, got.Detail, tc.detail)
		}
	}

	// A collection still has its own operations while its element type is
	// unknown. Only a genuine Any value should produce an Any hover.
	for _, tc := range []struct{ value, detail, method string }{
		{`["Ada".]`, "item: Array", "map"},
		{`{by: "Ada".}`, "item: Hash", "each"},
		{`["Ada".][0]`, "item", ""},
		{`{by: "Ada".}["by"]`, "item", ""},
		{`["Ada".].first()`, "item", ""},
		{`["Ada".].reverse()[0]`, "item", ""},
		{`{by: "Ada".}.values()[0]`, "item", ""},
		{`{by: "Ada".}.keys()[0]`, "item: String", "upcase"},
		{`[{by: "Ada".}]`, "item: Array<Hash>", "map"},
		{`["Ada".].size()`, "item: Integer", "to_s"},
		{`[input][0]`, "item: Any", ""},
	} {
		src := "def greet(input: Any)\n item := " + tc.value + "\n item."
		got, ok := languageservice.Hover(languageservice.SemanticRequest{Source: src, Cursor: strings.LastIndex(src, "item"), Mode: "go"})
		if !ok || got.Detail != tc.detail {
			t.Errorf("hover for %q: %q, want %q", src, got.Detail, tc.detail)
		}
		items := languageservice.Complete(languageservice.CompletionRequest{Source: src, Cursor: len(src), Mode: "go"})
		if _, ok := findCompletion(items, tc.method); tc.method != "" && !ok {
			t.Errorf("missing %s for %q", tc.method, src)
		}
	}

	for _, init := range []string{
		"count > 1", `"a" == "b"`, `ok ? "Ada" : 2`,
		`"Ada".`, `("Ada".)`, `["Ada"][0]&.`, `"Ada".strip().`, `"Ada". # still typing`,
		"\"Ada\".\n upcase := 5", "\"Ada\". # note\n upcase: Integer := 5", "\"Ada\"&.\n upcase := 5",
	} {
		src := header + "item := " + init + "\n item.upc"
		items := languageservice.Complete(languageservice.CompletionRequest{Source: src, Cursor: len(src), Mode: "go"})
		if _, ok := findCompletion(items, "upcase"); ok {
			t.Errorf("unexpected String method for %q", src)
		}
	}
}

func TestArgumentsAfterNestedTypeApplications(t *testing.T) {
	const header = "Limit := 5\n" +
		"def first<A, B>(one: A, two: B): A\n return one\nend\n" +
		"def check(flag: Boolean, value: String, *, text: String, last: String)\n puts(text)\nend\n" +
		"def main()\n n := 8\n "
	for _, input := range []string{
		"first<Boolean, Array<String>>(true, [\"A\"])",
		"first<Boolean, Array<Array<String>>>(true, [[\"A\"]])",
		"first<Boolean, Array<String> >(true, [\"A\"])",
		"Limit < 6", "Limit < n", "(Limit < n)", "n < Limit",
		"(n >> 2) < 3",
	} {
		for _, tc := range []struct {
			tail   string
			active int
			insert string
		}{
			{", te‸)", 1, ""},
			{", \"A\", te‸)", 2, "text: "},
			{", \"A\", last: \"B\", te‸xt: \"C\")", 2, "text"},
			{", \"A\", last: \"B,(:‸)\", text: \"C\")", 3, ""},
		} {
			left, right, _ := strings.Cut(header+"check("+input+tc.tail+"\nend\n", "‸")
			src := left + right
			items := languageservice.Complete(languageservice.CompletionRequest{Source: src, Cursor: len(left), Mode: "go"})
			item, ok := findCompletion(items, "text:")
			if ok != (tc.insert != "") || item.InsertText != tc.insert {
				t.Errorf("label after %q got %q, want %q", left, item.InsertText, tc.insert)
			}
			help, ok := languageservice.Signatures(languageservice.SemanticRequest{Source: src, Cursor: len(left), Mode: "go"})
			if !ok || help.ActiveParameter != tc.active {
				t.Errorf("signature after %q got %+v, want argument %d", left, help, tc.active)
			}
		}
	}
}

func TestPendingBindingDefinitionsKeepTheirScope(t *testing.T) {
	for _, source := range []string{
		"def greet<T>(»person: String): String\n return pe‸rson.upc\nend\n",
		"class Greeter\n def self.greet(»person: String): String\n  return pe‸rson.upc\n end\nend\n",
		"def main()\n »person := 5\n q := 2 | person | 3\n puts(pe‸rson + unknown)\nend\n",
		"def main()\n [1].each { |»person| puts(pe‸rson.unknown()) }\nend\n",
		"def calc(value: Integer | String, person: Integer)\n case value\n when String(»person)\n  puts(pe‸rson.unknown())",
		"def calc(value: Integer | String, »person: Integer)\n case value\n when String(person)\n  puts(person)\n when Integer(n)\n  puts(pe‸rson)",
	} {
		target := strings.Index(source, "»")
		left, right, _ := strings.Cut(strings.Replace(source, "»", "", 1), "‸")
		info, ok := languageservice.Definition(languageservice.SemanticRequest{Path: "sample.trb", Mode: "go", Source: left + right, Cursor: len(left)})
		if !ok || info.Range.Start != target || info.Range.End != target+len("person") {
			t.Errorf("in %q got %+v want declaration at %d", source, info, target)
		}
	}
}

func TestPatternBindingBoundaries(t *testing.T) {
	const outer = "def show(entry: String | Integer, label: Integer)\n case entry\n when String(label)\n  "
	for _, tc := range []struct{ source, name, typ string }{
		{"def show(value: Integer | String)\n value.to_‸", "to_s", ""},
		{"def show(value: \"text\" | 1)\n value.upc‸", "upcase", ""},
		{outer + "lab‸", "label", "String"},
		{outer + "puts(label)\n when Integer(id)\n  lab‸", "label", "Integer"},
		{outer + "puts(label)\n else\n  lab‸", "label", "Integer"},
		{outer + "puts(label)\n end\n lab‸", "label", "Integer"},
		{outer + "[1].each { |label| lab‸ }", "label", "Integer"},
		{outer + "[1].each { |label| puts(label) }\n  lab‸", "label", "String"},
		{enumArm + "tex‸", "text", ""},
		{strings.Replace(enumArm, "text: label", "text: _", 1) + "_‸", "_", ""},
		{strings.Replace(catchArm, "problem", "_", 1) + "_‸", "_", ""},
		{catchArm + "puts(problem)\n  9\n end\n pr‸", "problem", ""},
		{"def show(_: String)\n _‸", "_", ""},
		{"def show(one: Integer = twice(arg: 3), *, two: String)\n ar‸", "arg", ""},
		{"def show(one: Integer = twice(arg: 3), *, two: String)\n tw‸", "two", "String"},
		{"def greet(ok: Boolean = 1 < 2, *, name: String)\n na‸", "name", "String"},
		{"def greet(ok: Boolean = larger(3 > 1, arg: 1), *, name: String)\n ar‸", "arg", ""},
		{"def greet(ok: Boolean = both(3 > 1, 1 < 2), *, name: String)\n na‸", "name", "String"},
	} {
		left, right, _ := strings.Cut(tc.source, "‸")
		got := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: left + right, Cursor: len(left)})
		item, ok := findCompletion(got, tc.name)
		if ok != (tc.typ != "") || ok && item.Detail != tc.typ {
			t.Errorf("at %q expected %s type %q, got %v / %q", tc.source, tc.name, tc.typ, ok, item.Detail)
		}
	}
}

func TestHoverOnPatternDeclarationsAndUses(t *testing.T) {
	candidates := languageservice.StandardImportCandidates("go")
	for _, tc := range []struct{ source, detail string }{
		{strings.Replace(unionArm, "label", "la‸bel", 1) + "label", "label: String"},
		{enumArm + "la‸bel", "label: String"},
		{strings.Replace(enumArm, "text: label", "text: la‸bel", 1) + "label", "label: String"},
		{strings.Replace(catchArm, "problem", "pr‸oblem", 1) + "puts(problem)", "problem: String"},
		{"def show(va‸lue: String | Integer)\nend\n", "value: Integer | String"},
		{"def run(tr‸ansform: (Integer) -> String): String\n return transform(1)\nend\n", "transform: (Integer) -> String"},
		{"def show(‸_: String)\nend\n", ""},
	} {
		left, right, _ := strings.Cut(tc.source, "‸")
		item, ok := languageservice.Hover(languageservice.SemanticRequest{Source: left + right, Cursor: len(left), Mode: "go", Context: languageservice.WithVisibleImports(languageservice.Context{}, candidates, left+right)})
		if ok != (tc.detail != "") || item.Detail != tc.detail {
			t.Errorf("at %q got %q want %q", tc.source, item.Detail, tc.detail)
		}
	}
}
