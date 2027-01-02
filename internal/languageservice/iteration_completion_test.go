package languageservice_test

import (
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/languageservice"
)

func TestIterationCompletionInSessionAndEditor(t *testing.T) {
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			const declarations = "names := [\"Ada\", \"Grace\"]\nname := 42\n"
			service := languageservice.New(mode)
			service.Update([]*ir.Program{compile(t, mode, declarations).IR}, "repl")
			for _, test := range []struct{ source, want, insertion string }{
				{"names.ma", "map", "map"},
				{"names.map.wi", "with_index", "with_index"},
				{"names.each_slice(2).wi", "with_index", "with_index"},
				{"names.eac", "each", "each"},
				{"names.red", "reduce", "reduce"},
				{"names.map { |name| name.upc", "upcase", "upcase()"},
				{"names.each do |name|\n  name.str", "strip", "strip()"},
				{"names.map.with_index { |value, i| i.pos", "positive?", "positive?()"},
				{"names.each_slice(2) do |group|\n  group.jo", "join", "join"},
				{"names.reduce(0) { |sum, n| sum.pos", "positive?", "positive?()"},
				{"names.reduce(0) { |sum, n| n.upc", "upcase", "upcase()"},
				{"names.concurrent_map(limit: 2) { |n| n.upc", "upcase", "upcase()"},
				{"names.map { |n| n.strip().upc", "upcase", "upcase()"},
				{"names.each do |n|\n  [1].each { |n| n.pos", "positive?", "positive?()"},
				{"names.each do |n|\n  [1].each { |n| puts(n) }\n  n.upc", "upcase", "upcase()"},
				{"names.each { |name| puts(name) }\nname.pos", "positive?", "positive?()"},
				{"names.each do |name|\n  next if name == \"\"\nend\nname.pos", "positive?", "positive?()"},
				{"names.map { |word| word.strip() }.first().upc", "upcase", "upcase()"},
				{"names.map { |word| word.size() }[0].pos", "positive?", "positive?()"},
				{"names.map.with_index { |word, index| index }.last().pos", "positive?", "positive?()"},
				{"names.reduce(0) { |sum, word| sum + word.size() }.pos", "positive?", "positive?()"},
				{"names.select { |word| word.empty?() }.jo", "join", "join"},
				{"names[0].upc", "upcase", "upcase()"},
				{"\"Ada Lovelace\".strip().upc", "upcase", "upcase()"},
				{"(1..3).map { |i| i.pos", "positive?", "positive?()"},
			} {
				for _, prefix := range []string{"", declarations} {
					source := prefix + test.source
					items := service.Complete(source, len(source))
					if prefix != "" {
						items = languageservice.Complete(languageservice.CompletionRequest{Mode: mode, Source: source, Cursor: len(source)})
					}
					item, ok := findCompletion(items, test.want)
					if !ok || item.InsertText != test.insertion || item.Replacement.Start != strings.LastIndex(source, ".")+1 {
						t.Errorf("Complete(%q)=%v, want %s", source, labels(items), test.insertion)
					}
				}
			}
		})
	}
}

func TestBlockCompletionUsesTypedParametersAndCursorScope(t *testing.T) {
	for _, test := range []struct{ source, want, reject string }{
		{"def f(name: String?)\n name&.strip()&.", "upcase", "positive?"},
		{"def f(names: Array<String>?)\n names&.map { |name| name.", "upcase", "positive?"},
		{"def f(names: Array<String>)\n names.map { |n| n.", "upcase", "positive?"},
		{"def f(items: Hash<String, Integer>)\n items.each do |key, value|\n  key.", "upcase", "positive?"},
		{"def f(items: Hash<String, Integer>)\n items.each do |key, value|\n  value.", "positive?", "upcase"},
		{"mut items: Array<String> := []\nitems.each { |value| value.", "upcase", "positive?"},
		{"def f(items: Array<Array<String>>)\n items.each { |a| a.map { |v| v.", "upcase", "positive?"},
		{"def f(items: Iterable<String>)\n items.", "map", "sort_by"},
		{"def f(items: Hash<String, Integer>)\n items.", "each", "map"},
		{"[1].find.", "", "with_index"},
		{"[1].reduce(0).", "", "with_index"},
		{"(1..4).", "select", "sort_by"},
		{"[[\"Ada\"]].each { |a| a.each { |n| n.", "upcase", "positive?"},
		{"items := {ada: 1, grace: 2}\nitems.each do |key, value|\n  key.", "upcase", "positive?"},
		{"{ada: 1, grace: 2}.each do |key, value|\n  value.", "positive?", "upcase"},
		{"[1].each { |n| puts(n) }\nn.", "", "positive?"},
		{"def f(n: Integer)\n return\nend\ndef g()\n n.", "", "positive?"},
		{"[1].map { |n| n.", "positive?", "upcase"},
		{"name := 1\nunknown.map { |name| name.", "", "positive?"},
		{"[1].each do |n|\n label := \"ok\"\nend\nlabel.", "", "upcase"},
		{"if true\n count := 1\nelse\n count.", "", "positive?"},
		{"if true\n count := 1\nelsif false\n count.", "", "positive?"},
		{"name := \"ok\"\nif true\n name := 2\nelse\n name.", "upcase", "positive?"},
		{"case current\nwhen State::Ready\n item := 1\nwhen State::Done\n item.", "", "positive?"},
		{`{"key" => "value"}["key"].`, "upcase", "positive?"},
		{"(-3).", "positive?", "upcase"},
		{"(-2.5).", "abs", "upcase"},
	} {
		items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: test.source, Cursor: len(test.source)})
		_, want := findCompletion(items, test.want)
		_, reject := findCompletion(items, test.reject)
		if test.want != "" && !want || reject {
			t.Errorf("Complete(%q)=%v, want %s, reject %s", test.source, labels(items), test.want, test.reject)
		}
	}
}

func TestMemberCompletionUsesFlowAtTheReceiver(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{"if name != nil\n puts(name.upc^)\nend", true},
		{"name := unknown()\nputs(name.upc^)", false},
		{"name := unknown()\nputs((name).upc^)", false},
		{"if name != nil\n name := unknown()\n puts(name.upc^)\nend", false},
		{"if name != nil\n other := 2\n other := unknown()\n puts(name.upc^)\nend", true},
		{"if name == nil\n return\nend\nputs(name.^)", true},
		{"if name == nil\n return\nelse\n puts(name.strip().upc^)\nend", true},
		{"if name != nil\n puts(name)\nend\nputs(name.upc^)", false},
		{"name = \"ok\"\nputs(name.upc^)", true},
		{"name = \"ok\"\nname = nil\nputs(name.upc^)", false},
		{"puts(name&.upc^)", true},
		{"puts((name == nil ? \"guest\" : name).upc^)", true},
	} {
		const header = "def greet(mut name: String?)\n"
		cursor := len(header) + strings.Index(tc.body, "^")
		source := header + strings.Replace(tc.body, "^", "", 1) + "\nend\n"
		items := languageservice.Complete(languageservice.CompletionRequest{Source: source, Cursor: cursor, Mode: "go"})
		if _, found := findCompletion(items, "upcase"); found != tc.want {
			t.Errorf("completion for %q = %v, want upcase %t", tc.body, labels(items), tc.want)
		}
	}
}

func TestBlockHoverAndCompletionRespectTextAfterCursor(t *testing.T) {
	source := "[\"Ada\"].map { |name| name.upcase() }"
	cursor := strings.Index(source, "upcase") + 3
	items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: source, Cursor: cursor})
	item, ok := findCompletion(items, "upcase")
	if !ok || item.InsertText != "upcase" || source[item.Replacement.Start:item.Replacement.End] != "upcase" {
		t.Fatalf("completion would duplicate the call: %+v", items)
	}
	for _, label := range []string{"name.", "upcase"} {
		hover, ok := languageservice.Hover(languageservice.SemanticRequest{Mode: "go", Source: source, Cursor: strings.Index(source, label) + 1})
		if !ok || !strings.Contains(hover.Detail, "String") {
			t.Errorf("hover on %q: %+v", label, hover)
		}
	}
}

func TestIterationSignatureHelp(t *testing.T) {
	for call, want := range map[string]string{
		"each_slice(":            "size: Integer",
		"reduce(":                "initial: U",
		"concurrent_map(limit: ": "limit: Integer = 8",
	} {
		source := "[1, 2]." + call
		help, ok := languageservice.Signatures(languageservice.SemanticRequest{Source: source, Cursor: len(source), Mode: "go"})
		if !ok || len(help.Signatures) != 1 || len(help.Signatures[0].Parameters) != 1 || help.Signatures[0].Parameters[0].Label != want {
			t.Errorf("signature for %q: %+v", source, help)
		}
	}
}

func TestLiteralNamesInCompletion(t *testing.T) {
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			const locals = "name := \"Ada\"\nother := 2\n"
			service := languageservice.New(mode)
			service.Update([]*ir.Program{compile(t, mode, locals).IR}, "repl")
			// An empty expectation forbids suggestions, including automatic imports.
			for _, tc := range []struct{ body, want string }{
				{`tag := :^`, ""},
				{`tag := : ^`, ""},
				{`puts(:^)`, ""},
				{`[1].map { |n| :^`, ""},
				{`puts("📚 #{:^`, ""},
				{`true ? :^ : "off"`, ""},
				{`false ? "off" : :^`, ""},
				// A missing delimiter can hide the start of the next statement.
				{"value := greet(\n tag := :nam^", ""},
				{"value := greet(\n tag := :other.upc^", "upcase"},
				{"value := greet(\n tag := :other.pos^", ""},
				{"value := greet(\n tag := {nam^: name}", ""},
				{"value := greet(\n tag := {name: nam^}", "name"},
				{"value := greet(\n tag := user(label: :^)", ""},
				{"value := [\r\n tag := :\"#{name.upc^}\"", ""},
				{"value := [\n tag := :other.upc^", "upcase"},
				{"puts(; tag := {nam^: name}", ""},
				{"puts(; tag := :other.upc^", "upcase"},
				{"puts(; tag: Str^ := name", "String"},
				{"puts(\"📚 ;\"); value := greet( # ;\n tag := {name: :other.upc^}", "upcase"},
				{"[1].each { |other|\n puts(\n tag := :other.upc^\n }", "upcase"},
				{"[1].each { |other|\n puts(\n tag := other.pos^\n }", "positive?"},
				{"[1].each { |other|\n puts(\n tag := :other.pos^\n }", ""},
				{"puts(\n one := greet(\n tag := :other.upc^", "upcase"},
				{"value := greet(\n tag := true ? :nam^ : name", ""},
				{"puts(\n tag = :other.upc^", "upcase"},
				{"puts(\n tag = :other.pos^", ""},
				{"mut tag := \"\"\n value := [\n tag = :nam^", ""},
				{"mut tag := \"\"\n value := [\n tag += :other.upc^", "upcase"},
				{"value := greet(\n tag = {nam^: name}", ""},
				{"value := greet(\n tag = {name: nam^}", "name"},
				{"value := greet(\n tag = {nam^ => name}", "name"},
				{"puts(; puts(:other.upc^)", "upcase"},
				{"puts(; :nam^", ""},
				{"puts(\n return :other.upc^", "upcase"},
				{"puts(\n tag = true ? name : nam^", "name"},
				{"puts(\n tag = \"📚 #{:other.upc^}\"", "upcase"},
				{"puts(\n tag = [1].map { |other| :other.upc^", "upcase"},
				// Splitting at a later statement must preserve the earlier block body.
				{"puts(\n tag := [1].map { |other| puts({nam^: 1}); other }", ""},
				{"puts(\n tag := [1].map { |other| puts({nam^: 1})\n x := other\n x }", ""},
				{"puts(\n tag := [1].map { |other| :end; other.pos^ }", "positive?"},
				{"puts(\n tag := [1].map { |name| :end; name.upc^ }", ""},
				{"puts(\n tag := [1].map { |other| puts({name: nam^}); other }", "name"},
				{"puts(\n tag := :Str^", ""},
				{"puts(\n tag := {nam^: name}", ""},
				{"puts(\n tag := {((na^me) # key\n ): name}", ""},
				{"puts(\n tag := {\n nam^: name}", ""},
				{"puts(\n tag := {\n name: nam^}", "name"},
				{"puts(\n tag := :other.upc^", "upcase"},
				{"puts(\n tag := :other.pos^", ""},
				{"puts(\n tag := :\"#{name.upc^}\"", ""},
				{"puts(\n tag := \"📕 #{:other.upc^}\"", "upcase"},
				{"[\n tag := [1].map { |other| :other.upc^ }", "upcase"},
				{"[\n tag := [1].map { |other| :other.pos^ }", ""},
				{"[\n tag := [1].map { |other| other.pos^ }", "positive?"},
				{"puts(\n tag := {name: \"#{name.upc^}\"}", "upcase"},
				{`false ? "off" : ^`, "name"},
				{`{key: ^}`, "name"},
				{`tag: ^ := name`, "String"},
				{`puts(:nam^)`, ""},
				{`tag := :Str^`, ""},
				{`{nam^: name}`, ""},
				{`{((na^me)): name}`, ""},
				{`{key: :nam^}`, ""},
				{`{nam^ => name}`, "name"},
				{`{name: nam^}`, "name"},
				{`false ? "" : nam^`, "name"},
				{`tag: Str^ := name`, "String"},
				{`tag := :"#{nam^}"`, ""},
				{`"📚 #{ :"#{name.upc^}" }"`, ""},
				{`puts(:"#{name.upc^`, ""},
				{`"#{:nam^}"`, ""},
				{`{key: "#{name.upc^}"}`, "upcase"},
				{`false ? "" : "#{name.upc^}"`, "upcase"},
				{`tag := :other.upc^`, "upcase"},
				{`puts(:other.pos^)`, ""},
				{`puts(:other.upc^)`, "upcase"},
				{`puts(other.pos^)`, "positive?"},
				{`[:other.strip().upc^]`, "upcase"},
				{`tag := :end.upc^`, "upcase"},
				{"puts(:end)\nputs(name.upc^)", "upcase"},
				{"if true\nstep := other\nputs(:else)\nputs(step.pos^)\nend", "positive?"},
				{"puts(\"ok\"); if true; name := 2; puts(name); end; puts(name.upc^", "upcase"},
				{"puts(\"ok\"); if true; name := 2; puts(name); end; puts(name.pos^", ""},
				{"puts(\"ok\"); if true; name := 2; puts(name.pos^", "positive?"},
				{"[1].each { |name| puts(\";\"); puts(name.pos^", "positive?"},
				{`puts("#{:nam^`, ""},
				{`puts("#{ {nam^: 1}`, ""},
				{`puts("#{ {nam^ => name}`, "name"},
				{`puts("#{ {key: nam^}`, "name"},
				{`[1].map { |name| :name.upc^ }`, "upcase"},
				{`[1].map { |name| :name.pos^ }`, ""},
				{`[1].map { |name| :nam^ }`, ""},
				{`[1].map { |name| :"#{name.pos^}" }`, ""},
				{`[1].map { |name| :"#{name.pos^`, ""},
				{`[1].map { |name| {key: "#{name.pos^}"} }`, "positive?"},
				{`[1].map { |name| :name.upc^`, "upcase"},
				{`[1].map { |name| :nam^`, ""},
				{`[1].map { |name| {nam^: 3} }`, ""},
				{`puts("#{ :other.upc^`, "upcase"},
				{`puts("#{ :other.pos^`, ""},
				{`puts("#{ :other.pos^}")`, ""},
				{`puts("#{name} / #{:nam^`, ""},
				{`"#{[1].map { |name| :name.upc^ }}"`, "upcase"},
				{`tag := :"blue sky".upc^`, "upcase"},
			} {
				source := strings.Replace(tc.body, "^", "", 1)
				cursor := strings.Index(tc.body, "^")
				header := "def main()\n" + locals
				for name, items := range map[string][]languageservice.CompletionItem{
					"repl": service.Complete(source, cursor),
					"editor": languageservice.Complete(languageservice.CompletionRequest{
						Source: header + source + "\nend\n", Cursor: len(header) + cursor, Mode: mode,
					}),
				} {
					_, found := findCompletion(items, tc.want)
					if (tc.want == "" && len(items) != 0) || (tc.want != "" && !found) {
						t.Errorf("%s %q: got %v, want %q", name, tc.body, labels(items), tc.want)
					}
				}
			}
		})
	}
}

func TestCompletionUsesOnlyTheActiveInterpolation(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{`"🍐 Ada".upc`, "upcase"},
		{`"fruit #{42.pos`, "positive?"},
		{`"fruit #{42.upc`, ""},
		{`"fruit #{["Ada"].map { |word| word.upc`, "upcase"},
		{`"fruit #{1} #{"Ada".upc`, "upcase"},
		{`"fruit #{"inner #{42.pos`, "positive?"},
		{`"fruit #{["Ada"].map { |s| "inner #{s.upc`, "upcase"},
		{`"fruit #{"inner 42.pos`, ""},
		{`"fruit #{"inner #{42} 42.pos`, ""},
		{`"fruit #{42} name.upc`, ""},
		{`"fruit \#{name.upc`, ""},
		{`"name.upc`, ""},
		{`# name.upc`, ""},
		{`# p`, ""},
		{`%q{put`, ""},
		{"%w[one\nput", ""},
		{"<<~SQL\nput", ""},
		{"`put", ""},
		{`/put`, ""},
		{`/a[b/]put`, ""},
		{"%q{word}\n42.pos", "positive?"},
		{"<<~SQL\nword\nSQL\n42.pos", "positive?"},
		{"/word/\n42.pos", "positive?"},
		{"7%q\n42.pos", "positive?"},
		{"7/2\n42.pos", "positive?"},
		{`'plain #{42.pos`, ""},
		{"n := 42\n\"fruit #{n.pos", "positive?"},
	} {
		items := languageservice.Complete(languageservice.CompletionRequest{Mode: "go", Source: tc.source, Cursor: len(tc.source)})
		got, ok := findCompletion(items, tc.want)
		if tc.want == "" && len(items) > 0 || tc.want != "" && (!ok || got.Replacement.Start != strings.LastIndex(tc.source, ".")+1) {
			t.Errorf("Complete(%q)=%v, want %q", tc.source, labels(items), tc.want)
		}
	}
}
