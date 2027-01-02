package repl

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/reeflective/readline/inputrc"
	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/languageservice"
	"github.com/type-rb/type-rb-go/internal/types"
)

func TestCompleteTracksBlocksAndDelimiters(t *testing.T) {
	tests := []struct {
		source string
		want   bool
	}{
		{"1 + 2", true},
		{"  :type /put/", true},
		{":type value /", false},
		{"\"line", false},
		{"\"line\nnext\"", true},
		{"\"line #{value", false},
		{"'line", false},
		{"%w[one", false},
		{"%w[one\ntwo]", true},
		{":type <<~SQL", false},
		{"<<~SQL\nend\nSQL", true},
		{"1<<2", true},
		{"n<<amount", true},
		{"value << 2", true},
		{"/bad", true},
		{"# \" is a comment", true},
		{":type if true", false},
		{":type if true\n  1\nelse\n  2\nend", true},
		{"newtype Label = String", true},
		{"newtype Label = String do", false},
		{"newtype Label = String do\nprivate new\ndef text(): String\nreturn value()\nend", false},
		{"newtype Label = String do\nprivate new\ndef text(): String\nreturn value()\nend\nend", true},
		{"class User", false},
		{"class User\nend", true},
		{"class User;", false},
		{"class User; end", true},
		{"class User; def value(); return; end; end", true},
		{"if true\n  1", false},
		{"if true\n  1\nend", true},
		{"enum State\n\tOpen", false},
		{"enum State\n\tOpen\nend", true},
		{"enum State; Open; Closed; end", true},
		{"enum Token\n\tText(value: String)", false},
		{"enum Token\n\tText(value: String)\n\tEOF\nend", true},
		{"double := fn(value: Integer): Integer\n\treturn value * 2\nend", true},
		{"double := fn(value: Integer): Integer", false},
		{"case State::Open\nwhen State::Open\n\t1", false},
		{"case State::Open\nwhen State::Open\n\t1\nend", true},
		{"case State::Open; when State::Open; 1; end", true},
		{"call(\n  1,", false},
		{"call(\n  1,\n)", true},
		{"[1, 2, 3].each do |value|", false},
		{"[1, 2, 3].each do |value|\n  puts(value)\nend", true},
		{"[1, 2, 3].each { |value|", false},
		{"[1, 2, 3].each { |value| puts(value) }", true},
		{"[1, 2, 3].each { |value| puts(value); puts(value) }", true},
		{"# class does not open a block", true},
		{"\"class\"", true},
	}
	for _, test := range tests {
		if actual := Complete(test.source); actual != test.want {
			t.Errorf("Complete(%q)=%v, want %v", test.source, actual, test.want)
		}
	}
}

func TestHistoryRoundTripsMultilineSubmissions(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "repl_history")
	want := []string{"1 + 2", "def double(value: Integer): Integer\n  return value * 2\nend"}
	if err := saveHistory(filename, want); err != nil {
		t.Fatal(err)
	}
	got, err := loadHistory(filename)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("history=%q, want %q", got, want)
	}
}

func TestTerminalReaderDisplaysCanonicalHistoryWithInteractiveIndentation(t *testing.T) {
	canonical := "class A\n\tdef abc()\n\tend\nend"
	terminal, err := newTerminalReader(Options{Mode: "go", language: languageservice.New("go")}, []string{canonical})
	if err != nil {
		t.Fatal(err)
	}
	got, err := terminal.History.Current().GetLine(0)
	if err != nil {
		t.Fatal(err)
	}
	want := "class A\n  def abc()\n  end\nend"
	if got != want {
		t.Fatalf("display history=%q, want %q", got, want)
	}
}

func TestTerminalReaderStoresCanonicalHistory(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "repl_history")
	terminal, err := newTerminalReader(Options{Mode: "go", language: languageservice.New("go")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := terminal.History.Current().Write("class A\n  def abc()\n  end\nend"); err != nil {
		t.Fatal(err)
	}
	reader := &terminalSubmissionReader{terminal: terminal, options: Options{HistoryFile: filename}}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := loadHistory(filename)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"class A\n\tdef abc()\n\tend\nend"}
	if !slices.Equal(got, want) {
		t.Fatalf("history=%q, want %q", got, want)
	}
}

func TestCompleteInputSuggestsCommandsAndLanguageKeywords(t *testing.T) {
	service := languageservice.New("go")
	tests := []struct {
		input string
		want  string
	}{
		{input: ":he", want: ":help"},
		{input: ":", want: ":help"},
		{input: ":type :name.upc", want: "upcase"},
		{input: "rec", want: "record"},
		{input: "put", want: "puts"},
	}
	for _, test := range tests {
		suggestions := completionSuggestions(service, test.input, len(test.input))
		if len(suggestions) == 0 || suggestions[0].Label != test.want {
			t.Errorf("completionSuggestions(%q)=%v, want first suggestion %q", test.input, suggestions, test.want)
		}
	}
}

func TestCompleteInputLeavesSymbolNamesAlone(t *testing.T) {
	service := languageservice.New("go")
	for _, input := range []string{
		"tag := :", "tag := :Str", ":type :", "false ? 1 : :", "puts(\"📚 #{:",
		"value := [\n tag := :Str", "puts(; tag := :Str", "puts(\n tag = :Str",
	} {
		if items := completionSuggestions(service, input, len(input)); len(items) != 0 {
			t.Errorf("completionSuggestions(%q) offered %q", input, items[0].Label)
		}
	}
}

func TestCompleteInputUsesCheckedReplContextForMembers(t *testing.T) {
	service := languageservice.New("go")
	service.Update([]*ir.Program{{
		Mode:       "go",
		ModulePath: "repl",
		Statements: []ir.Statement{
			&ir.Class{Name: "User", Body: []ir.Statement{
				&ir.Method{Name: "name", ReturnType: types.FromName("String")},
			}},
			&ir.Variable{Name: "user", Type: types.FromName("User")},
		},
	}}, "repl")

	input := "user.na"
	suggestions := completionSuggestions(service, input, len(input))
	if len(suggestions) != 1 || suggestions[0].Label != "name" {
		t.Fatalf("suggestions=%#v", suggestions)
	}
	if suggestions[0].Replacement != (languageservice.OffsetRange{Start: 5, End: 7}) {
		t.Fatalf("replacement=%#v", suggestions[0].Replacement)
	}
	input = ":type user.na"
	suggestions = completionSuggestions(service, input, len(input))
	if len(suggestions) != 1 || suggestions[0].Label != "name" || len(suggestions[0].AdditionalEdits) != 0 ||
		suggestions[0].Replacement != (languageservice.OffsetRange{Start: 11, End: 13}) {
		t.Fatalf("checked type query suggestions=%#v", suggestions)
	}
}

func TestAcceptedCompletionSourceAppliesVisibleImportAndPrimaryReplacement(t *testing.T) {
	source := "note := \"😀\"\nma"
	start := len("note := \"😀\"\n")
	item := languageservice.CompletionItem{
		InsertText:  "math",
		Replacement: languageservice.OffsetRange{Start: start, End: len(source)},
		AdditionalEdits: []languageservice.TextEdit{{
			Range: languageservice.OffsetRange{}, NewText: "import trb/std/math\n",
		}},
	}
	got, cursor, ok := acceptedCompletionSource(source, item)
	want := "import trb/std/math\nnote := \"😀\"\nmath"
	if !ok || got != want {
		t.Fatalf("accepted completion=(%q, %v), want (%q, true)", got, ok, want)
	}
	if cursor != len(want) {
		t.Fatalf("cursor=%d, want %d", cursor, len(want))
	}
}

func TestAcceptedImportConfirmationSourceTurnsBareCandidateIntoImportSubmission(t *testing.T) {
	source := "sha"
	item := languageservice.CompletionItem{
		InsertText:  "sha256",
		Replacement: languageservice.OffsetRange{Start: 0, End: len(source)},
		AdditionalEdits: []languageservice.TextEdit{{
			Range: languageservice.OffsetRange{}, NewText: "import { sha256 } from trb/std/digest\n",
		}},
	}
	got, cursor, ok := acceptedImportConfirmationSource(source, item)
	want := "import { sha256 } from trb/std/digest"
	if !ok || got != want || cursor != len(want) {
		t.Fatalf("bare completion=(%q, %d, %v), want (%q, %d, true)", got, cursor, ok, want, len(want))
	}
}

func TestAcceptedCompletionSourceKeepsBareCandidateAfterImport(t *testing.T) {
	source := "math"
	item := languageservice.CompletionItem{
		Kind:        languageservice.CompletionModule,
		InsertText:  "math",
		Replacement: languageservice.OffsetRange{Start: 0, End: len(source)},
		AdditionalEdits: []languageservice.TextEdit{{
			Range: languageservice.OffsetRange{}, NewText: "import trb/std/math\n",
		}},
	}
	got, cursor, ok := acceptedCompletionSource(source, item)
	want := "import trb/std/math\nmath"
	if !ok || got != want || cursor != len(want) {
		t.Fatalf("expression completion=(%q, %d, %v), want (%q, %d, true)", got, cursor, ok, want, len(want))
	}
}

func TestCompletionImportsRespectAcceptedAliases(t *testing.T) {
	options := Options{Mode: "go", Candidates: languageservice.StandardImportCandidates("go"), language: languageservice.New("go")}
	session := &ir.Program{ModulePath: "session"}
	compilation := &Compilation{Session: &compiler.Artifact{IR: session}, Programs: []*ir.Program{session}}
	complete := func(input, label string) bool {
		return slices.ContainsFunc(completionSuggestions(options.language, input, len(input)), func(item languageservice.CompletionItem) bool {
			return item.Label == label
		})
	}
	options.updateLanguage(compilation, "import trb/std/path as Location\nimport { Date as Day } from trb/std/time\n")
	for _, tc := range []struct{ input, label string }{
		{"import trb/std/pa", "trb/std/path"}, {"import { Pa", "Path"}, {"import { Da", "Date"},
		{"Dat", "Date"}, {"Date.ne", "new"},
	} {
		if complete(tc.input, tc.label) {
			t.Errorf("already imported %s reappeared for %q", tc.label, tc.input)
		}
	}
	if !complete("import { Da", "DateTime") {
		t.Fatal("filtered another export of the same package")
	}
	options.updateLanguage(compilation, "")
	if !complete("import { Da", "Date") || !complete("import trb/std/pa", "trb/std/path") {
		t.Fatal("session filtering changed the shared catalog")
	}
}

func TestCompletionCommitCharactersAreLimitedToExpressionContinuations(t *testing.T) {
	tests := []struct {
		name                 string
		item                 languageservice.CompletionItem
		requireConfirmation  bool
		wantCommitCharacters string
	}{
		{
			name:                 "package namespace",
			item:                 languageservice.CompletionItem{Kind: languageservice.CompletionModule, InsertText: "math"},
			requireConfirmation:  true,
			wantCommitCharacters: ".",
		},
		{
			name:                 "parameterized function",
			item:                 languageservice.CompletionItem{Kind: languageservice.CompletionFunction, InsertText: "sha256"},
			requireConfirmation:  true,
			wantCommitCharacters: "(",
		},
		{
			name:                "zero-argument function",
			item:                languageservice.CompletionItem{Kind: languageservice.CompletionFunction, InsertText: "now()"},
			requireConfirmation: true,
		},
		{
			name: "ordinary completion",
			item: languageservice.CompletionItem{Kind: languageservice.CompletionModule, InsertText: "math"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := completionCommitCharacters(test.item, test.requireConfirmation); got != test.wantCommitCharacters {
				t.Fatalf("commit characters=%q, want %q", got, test.wantCommitCharacters)
			}
		})
	}
}

func TestAcceptedCompletionSourceRejectsOverlappingEdits(t *testing.T) {
	source := "math"
	item := languageservice.CompletionItem{
		InsertText:  "math",
		Replacement: languageservice.OffsetRange{Start: 0, End: len(source)},
		AdditionalEdits: []languageservice.TextEdit{{
			Range: languageservice.OffsetRange{Start: 1, End: 2}, NewText: "x",
		}},
	}
	if got, _, ok := acceptedCompletionSource(source, item); ok || got != source {
		t.Fatalf("overlapping edits=(%q, %v), want (%q, false)", got, ok, source)
	}
}

func TestHighlightInputRendersANSIWithoutChangingSource(t *testing.T) {
	service := languageservice.New("go")
	service.Update([]*ir.Program{{Mode: "go", ModulePath: "repl"}}, "repl")
	source := "puts(\"hello\") # note"
	rendered := highlightInput(source, service.Highlight(source))
	plain := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(rendered, "")
	if plain != source {
		t.Fatalf("plain=%q, want %q", plain, source)
	}
	for _, color := range []string{colorFunction, colorString, colorComment} {
		if !strings.Contains(rendered, color) {
			t.Errorf("rendered input is missing color %q: %q", color, rendered)
		}
	}
}

func TestTerminalReaderUsesMultilineAwareHistoryNavigation(t *testing.T) {
	terminal, err := newTerminalReader(Options{Mode: "go", language: languageservice.New("go")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !terminal.Config.GetBool("menu-complete-display-prefix") {
		t.Fatal("completion menu is not configured to display multiple candidates before cycling")
	}
	if terminal.AcceptMultiline([]rune("def greet()")) {
		t.Fatal("incomplete definition should continue on a secondary line")
	}
	if !terminal.AcceptMultiline([]rune("def greet()\nend")) {
		t.Fatal("closed definition should be accepted")
	}
	for _, test := range []struct{ sequence, action string }{
		{sequence: `\C-p`, action: "up-line-or-history"},
		{sequence: `\M-[A`, action: "up-line-or-history"},
		{sequence: `\C-n`, action: "down-line-or-history"},
		{sequence: `\M-[B`, action: "down-line-or-history"},
	} {
		binding := terminal.Config.Binds["emacs"][inputrc.Unescape(test.sequence)]
		if binding.Action != test.action {
			t.Errorf("binding %q=%q, want %q", test.sequence, binding.Action, test.action)
		}
	}
	for _, keymap := range []string{"emacs", "emacs-standard", "vi-insert", "vi-command"} {
		for _, sequence := range []string{`\C-j`, `\C-m`} {
			binding := terminal.Config.Binds[keymap][inputrc.Unescape(sequence)]
			if binding.Action != "trb-accept-line" {
				t.Errorf("%s binding %q=%q, want trb-accept-line", keymap, sequence, binding.Action)
			}
		}
	}
}

func TestTerminalAcceptLineCommitsSelectedImportCompletionWithoutSubmitting(t *testing.T) {
	language := languageservice.New("go")
	language.SetCandidates(languageservice.Context{Symbols: []languageservice.Symbol{
		{
			Name: "sha256", Kind: languageservice.CompletionFunction, Detail: "hmac",
			Import: &languageservice.Import{Path: "trb/std/hmac", Symbol: "sha256"},
			Call:   &languageservice.CallInfo{ParameterCount: 2},
		},
		{
			Name: "sha256", Kind: languageservice.CompletionFunction, Detail: "digest",
			Import: &languageservice.Import{Path: "trb/std/digest", Symbol: "sha256"},
			Call:   &languageservice.CallInfo{ParameterCount: 1},
		},
	}})
	terminal, err := newTerminalReader(Options{Mode: "go", language: language}, nil)
	if err != nil {
		t.Fatal(err)
	}
	terminal.Line().Set([]rune("sha256")...)
	terminal.Cursor().Set(6)
	complete := terminal.Keymap.Commands()["complete"]
	complete()
	terminal.Keymap.Commands()["accept-line"]()

	if got := string(*terminal.Line()); got != "import { sha256 } from trb/std/digest" && got != "import { sha256 } from trb/std/hmac" {
		t.Fatalf("accepted line=%q, want selected import", got)
	}
	if accepted, _, _ := terminal.History.LineAccepted(); accepted {
		t.Fatal("completion confirmation submitted the import")
	}
}

func TestReindentOpenInputCorrectsExistingLinesAndIndentsTheCursorLine(t *testing.T) {
	terminal, err := newTerminalReader(Options{Mode: "go", language: languageservice.New("go")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	input := []rune("class User\n      def name(): String\n return \"Ada\"\n")
	terminal.Line().Set(input...)
	terminal.Cursor().Set(len(input))
	reindentOpenInput(terminal)
	want := "class User\n  def name(): String\n    return \"Ada\"\n    "
	if got := string(*terminal.Line()); got != want {
		t.Fatalf("open input\nwant:\n%q\ngot:\n%q", want, got)
	}
	if got := terminal.Cursor().Pos(); got != len([]rune(want)) {
		t.Fatalf("cursor=%d, want %d", got, len([]rune(want)))
	}
}

func TestCompleteTracksValueProducingControlFlow(t *testing.T) {
	for _, source := range []string{
		"value := if enabled\n\t1",
		"def value(result: Result<Integer, String>): Integer\n\treturn case result\n\twhen Result::Ok(value)\n\t\tvalue\n\tend",
	} {
		if Complete(source) {
			t.Fatalf("value-producing control flow should be incomplete: %q", source)
		}
		if !Complete(source + "\nend") {
			t.Fatalf("closed value-producing control flow should be complete: %q", source)
		}
	}
}

func TestCompleteTracksResultCatch(t *testing.T) {
	for _, source := range []string{
		"value := source() catch |error|\n\terror.message",
		"value := Database.transaction() do |tx|\n\twork(tx)\nend catch |error|\n\tfallback(error)",
	} {
		if Complete(source) {
			t.Fatalf("open catch handler should be incomplete: %q", source)
		}
		if !Complete(source + "\nend") {
			t.Fatalf("closed catch handler should be complete: %q", source)
		}
	}
}

func TestCompleteConditionalTransfers(t *testing.T) {
	if Complete("pick<Integer>() >") || !Complete("alias Matrix = Array<Array<Integer>>") {
		t.Fatal("incorrect type argument boundary")
	}
	if Complete("ready := true &&\n") || Complete("total := 1 +") || !Complete("total := 1 +\n2") {
		t.Fatal("incorrect binary continuation")
	}

	for _, source := range []string{
		"def probe()\nreturn if true\nend",
		"def probe(): Integer\nreturn 7 if true\nreturn 0\nend",
		"while true\nnext if false\nbreak if true\nend",
		"while true; next if false; break if true; end",
		"[1, 2].each { |item| next if item == 1 }",
		"[1, 2].each { |item| puts(item); break if item == 2 }",
		"def probe()\n[1].each { |item| return if item == 1 }\nend",
		"def probe(): Integer\nreturn (if true\n7\nelse\n0\nend) if true\nreturn 0\nend",
	} {
		if !Complete(source) {
			t.Errorf("closed conditional transfer is incomplete: %q", source)
		}
	}
	for _, source := range []string{
		"def probe()\nreturn if true",
		"while true\nbreak if true",
		"[1, 2].each { |item| next if item == 1",
		"def probe(): Integer\nreturn (if true\n7",
		"def probe(): Integer\nreturn (if true\n7\nend) if true",
		"value := if true\n7",
		"next := if true\n7",
	} {
		if Complete(source) {
			t.Errorf("open block or delimiter is complete: %q", source)
		}
	}
}

func TestCompleteContinuationTriviaAndGenericClosers(t *testing.T) {
	for _, source := range []string{
		"n := 1 + # trailing", "n := 1 +\n# note\n\n", "n := 1 +\n\n",
		"n := f<Integer>() >", "n := xs[0] >>", "alias Mixed = Integer |",
	} {
		if Complete(source) {
			t.Errorf("expected another operand after %q", source)
		}
	}
	for _, source := range []string{
		"n := 1 + # trailing\n# note\n\n2", "# note +",
		"alias F = Array<(Integer) -> String>", "alias F = Hash<String, Array<() -> Void>>",
		// Framing must leave invalid type syntax to the parser, too.
		"alias F = Array<(Integer) => String>",
		"alias F = Array<(String?) -> Integer?>", "alias F = Array<() -> Hash<String, Integer>>",
	} {
		if !Complete(source) {
			t.Errorf("unexpected continuation after %q", source)
		}
	}
}
