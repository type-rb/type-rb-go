package languageservice_test

import (
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/languageservice"
	"github.com/type-rb/type-rb-go/internal/parser"
)

func completeImportAt(t *testing.T, source, mode string, candidates languageservice.Context) []languageservice.CompletionItem {
	t.Helper()
	before, after, ok := strings.Cut(source, "^")
	if !ok {
		t.Fatal("missing cursor")
	}
	return languageservice.Complete(languageservice.CompletionRequest{Source: before + after, Cursor: len(before), Mode: mode, Candidates: candidates, RepairImports: true})
}

func TestCompleteWithinExplicitImport(t *testing.T) {
	for _, mode := range []string{"go", "ruby", "typescript"} {
		candidates := languageservice.StandardImportCandidates(mode)
		for _, tc := range []struct{ source, label, old string }{
			{"import trb/std/pa^", "trb/std/path", "trb/std/pa"},
			{"import trb/std/pa^th as Location", "trb/std/path", "trb/std/path"},
			{"import trb/std/encoding/ba^", "trb/std/encoding/base64", "trb/std/encoding/ba"},
			{"import trb/std/^", "trb/std/digest", "trb/std/"},
			{"import { Da^ } from trb/std/time", "Date", "Da"},
			{"import { Date as Day, no^ } from trb/std/time", "now", "no"},
			{"import {\r\n Date as Day,\r\n no^\r\n} from trb/std/time\r\n", "now", "no"},
			{"import { Date, now } from trb/std/t^", "trb/std/time", "trb/std/t"},
			{"import { Process as Runner } from trb/std/pro^", "trb/std/process", "trb/std/pro"},
			{"import { expect_o^", "expect_ok", "expect_o"},
			{"# 🕐\nimport { Da^te as Day } from trb/std/time\n", "Date", "Date"},
			{"import { Pro^ } from trb/std/process", "Process", "Pro"},
		} {
			items := completeImportAt(t, tc.source, mode, candidates)
			item, ok := findCompletion(items, tc.label)
			plain := strings.Replace(tc.source, "^", "", 1)
			if !ok || item.InsertText != tc.label || plain[item.Replacement.Start:item.Replacement.End] != tc.old || len(item.AdditionalEdits) != 0 {
				t.Errorf("%s %q: %q in %v, item=%+v", mode, tc.source, tc.label, labels(items), item)
			}
		}
		for _, source := range []string{"import trb/std/process as R^", "import { Date as Da^ } from trb/std/time", "import { Date } from trb/std/d^", "import { Di^ } from trb/std/time", "import { Da^ } from \"other\"", "# import { Da^"} {
			if items := completeImportAt(t, source, mode, candidates); len(items) > 0 {
				t.Errorf("%s %q: unexpected %v", mode, source, labels(items))
			}
		}
		for _, tc := range []struct{ source, rejected string }{
			{"import { Date as Day } from trb/std/time\nimport { Da^ } from trb/std/time", "Date"},
			{"import { Da^ } from trb/std/time\nimport { Date } from trb/std/time", "Date"},
			{"import trb/std/path as Root\nimport trb/std/pa^", "trb/std/path"},
			{"import { Path } from trb/std/path\nimport trb/std/pa^", "trb/std/path"},
		} {
			if _, ok := findCompletion(completeImportAt(t, tc.source, mode, candidates), tc.rejected); ok {
				t.Errorf("%s: duplicate import of %s in %q", mode, tc.rejected, tc.source)
			}
		}
		items := completeImportAt(t, "import { Date, Da^ } from trb/std/time", mode, candidates)
		if _, ok := findCompletion(items, "Date"); ok {
			t.Errorf("already present: %v", labels(items))
		}
		if _, ok := findCompletion(items, "DateTime"); !ok {
			t.Errorf("missing alternative: %v", labels(items))
		}
	}
}

func TestImportPathDisambiguatesProjectDeclarations(t *testing.T) {
	modules := []*ir.Program{
		{ModulePath: "main", Statements: []ir.Statement{&ir.Record{Name: "Own"}}},
		{ModulePath: "left/index", Statements: []ir.Statement{&ir.Record{Name: "Date"}, &ir.Record{Name: "Left"}, &ir.Record{Name: "Entry"}}},
		{ModulePath: "right", Statements: []ir.Statement{&ir.Record{Name: "Date"}, &ir.Record{Name: "Entry"}}},
	}
	project := languageservice.BuildImportCandidates(modules, "main")
	candidates := languageservice.MergeImportCandidateSets(project, languageservice.StandardImportCandidates("go"))
	for _, tc := range []struct{ text, want string }{
		{"import { En^ } from left", "Entry"},
		{"import { Date } from le^", "left"},
		{"import { Date } from ri^", "right"},
		{"import { Date } from trb/std/t^", "trb/std/time"},
		{"import le^", "left"},
		{"import { En^ } from right", "Entry"},
	} {
		items := completeImportAt(t, tc.text, "go", candidates)
		item, ok := findCompletion(items, tc.want)
		if !ok || item.InsertText != tc.want || len(item.AdditionalEdits) != 0 {
			t.Errorf("%s: want %s in %v", tc.text, tc.want, labels(items))
		}
	}
	source := "import { Date as Birthday } from trb/std/time\nBirthday.new(2025, 1, 2).ye"
	for _, repair := range []bool{true, false} {
		items := languageservice.Complete(languageservice.CompletionRequest{Source: source, Cursor: len(source), Mode: "go", Candidates: candidates, RepairImports: repair})
		if year, ok := findCompletion(items, "year"); !ok || len(year.AdditionalEdits) != 0 {
			t.Fatalf("explicit alias with competing origins: %v", labels(items))
		}
	}
	for _, tc := range []struct{ text, reject string }{
		{"def main()\n Da^\nend\n", "Date"}, {"import { Own^ } from main", "Own"}, {"import { Left, Entry } from ri^", "right"},
	} {
		items := completeImportAt(t, tc.text, "go", candidates)
		if _, ok := findCompletion(items, tc.reject); ok {
			t.Errorf("%s: unexpected %s", tc.text, tc.reject)
		}
	}
}

func TestMemberImportsThroughReceiverBindings(t *testing.T) {
	const timeImport = "import { Date } from trb/std/time\n"
	for _, mode := range []string{"go", "ruby", "typescript"} {
		candidates := languageservice.StandardImportCandidates(mode)
		for _, tc := range []struct{ source, label, insert, extra string }{
			{"def show(day: Date)\n puts(day.ye^)\nend", "year", "year()", timeImport},
			{"alias Birthday = Date\ndef show(day: Birthday)\n puts(day.ye^)\nend", "year", "year()", timeImport},
			{"def show(day: Date?)\n puts(day&.ye^)\nend", "year", "year()", timeImport},
			{"def show(day: Date?)\n if day != nil\n  puts(day.ye^)\n end\nend", "year", "year()", timeImport},
			{"def show(x: Process::Output)\n puts((true ? x : x).stdo^)\nend", "stdout", "stdout", "import trb/std/process\n"},
			{"def show(days: Array<Date>)\n puts(days[0].ye^)\nend", "year", "year()", timeImport},
			{"def show(days: Array<Date>)\n days.map { |day| day.ye^ }\nend", "year", "year()", timeImport},
			{"def show(out: Process::Output)\n puts(out.stdo^)\nend", "stdout", "stdout", "import trb/std/process\n"},
			{"def main()\n d := Date.new(2025, 1, 2)\n day := d\n puts(day.ye^)\nend", "year", "year()", timeImport},
			{"def show(day: Date)\n puts(day.year().to_s().upc^)\nend", "upcase", "upcase()", timeImport},
			{"def today(): Date\n return Date.new(2025, 1, 2)\nend\ndef main()\n puts(today().ye^)\nend", "year", "year()", timeImport},
			{"def show(day: Date)\n puts(\"🍎 #{day.ye^}\")\nend", "year", "year()", timeImport},
			{"def show(day: Date, name: String)\n puts(name.upc^)\nend", "upcase", "upcase()", ""},
			{"def show(day: Date)\n [\"Ada\"].map { |day| day.upc^ }\nend", "upcase", "upcase()", ""},
			{"import { Date as Day } from trb/std/time\ndef show(d: Day)\n puts(d.ye^)\nend", "year", "year()", ""},
			{"import trb/std/process\ndef show(out: Process::Output)\n puts(out.stdo^)\nend", "stdout", "stdout", ""},
		} {
			items := completeImportAt(t, tc.source, mode, candidates)
			item, ok := findCompletion(items, tc.label)
			if !ok || item.InsertText != tc.insert {
				t.Errorf("%s %q: want %s, got %v", mode, tc.source, tc.insert, labels(items))
				continue
			}
			if tc.extra == "" {
				if len(item.AdditionalEdits) != 0 {
					t.Errorf("%s %q: unexpected imports: %v", mode, tc.source, item.AdditionalEdits)
				}
			} else if len(item.AdditionalEdits) != 1 || item.AdditionalEdits[0] != (languageservice.TextEdit{NewText: tc.extra}) {
				t.Errorf("%s %q: edits=%v, want %q", mode, tc.source, item.AdditionalEdits, tc.extra)
			}
		}
		for _, source := range []string{
			"import { Date as Day } from trb/std/time\ndef show(day: Date)\n puts(day.ye^)\nend",
			"def show(day: Date)\n [1].map { |day| day.ye^ }\nend",
			"def show(day: Date?)\n puts(day.ye^)\nend",
			"def show<Date>(day: Date)\n puts(day.ye^)\nend",
			"def show<Date>(days: Array<Date>)\n puts(days[0].ye^)\nend",
			"def show<Date>(day: Date)\n Date.new(2025, 1, 2).ye^\nend",
			"record Date\n stamp: Integer\nend\ndef show(day: Date)\n puts(day.ye^)\nend",
		} {
			if _, ok := findCompletion(completeImportAt(t, source, mode, candidates), "year"); ok {
				t.Errorf("%s %q: completed a hidden or shadowed Date", mode, source)
			}
		}
	}
}

func TestMissingImportEditPreservesSyntax(t *testing.T) {
	candidates := languageservice.StandardImportCandidates("go")
	for _, tc := range []struct{ before, after string }{
		{"import { TimeOfDay } from trb/std/time\n", "import { TimeOfDay, Date } from trb/std/time\n"},
		{"import { TimeOfDay as Tod } from trb/std/time # keep\n", "import { TimeOfDay as Tod, Date } from trb/std/time # keep\n"},
		{"import { TimeOfDay, } from trb/std/time\n", "import { TimeOfDay, Date, } from trb/std/time\n"},
		{"import {\n  TimeOfDay,\n} from trb/std/time\n", "import {\n  TimeOfDay,\n  Date,\n} from trb/std/time\n"},
		{"import {\r\n\tTimeOfDay as Clock,\r\n} from trb/std/time\r\n", "import {\r\n\tTimeOfDay as Clock,\r\n\tDate,\r\n} from trb/std/time\r\n"},
		{"import {\n  TimeOfDay, # keep\n} from trb/std/time\n", "import {\n  TimeOfDay, # keep\n} from trb/std/time\nimport { Date } from trb/std/time\n"},
		{"# 📅\r\nimport trb/std/path\r\n", "# 📅\r\nimport trb/std/path\r\nimport { Date } from trb/std/time\r\n"},
	} {
		input := tc.before + "def main()\n  puts(Date.new(2025, 1, 2).ye^)\nend\n"
		items := completeImportAt(t, input, "go", candidates)
		item, ok := findCompletion(items, "year")
		if !ok || len(item.AdditionalEdits) != 1 {
			t.Errorf("%q: %v", tc.before, items)
			continue
		}
		edit := item.AdditionalEdits[0]
		result := tc.before[:edit.Range.Start] + edit.NewText + tc.before[edit.Range.End:]
		if result != tc.after {
			t.Errorf("import=%q, want %q", result, tc.after)
		}
		if _, diags := parser.Parse([]byte(result)); len(diags) != 0 {
			t.Errorf("invalid imports %q: %v", result, diags)
		}
	}
}
