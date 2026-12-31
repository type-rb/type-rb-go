//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package repl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/hinshun/vt10x"
	"github.com/type-rb/type-rb-go/internal/languageservice"
)

const replCompletionPTYChild = "TRB_REPL_COMPLETION_PTY_CHILD"
const replScreenPTYChild = "TRB_REPL_SCREEN_PTY_CHILD"

func TestCompletionRemainsCommittedBeforeTrailingInput(t *testing.T) {
	output := runCompletionPTY(t, "pu\t(1)\r")
	if !bytes.Contains(output, []byte("[LINE:puts(1)]")) {
		t.Fatalf("completed line was not preserved: %q", output)
	}
}

func TestZeroArgumentCompletionInsertsParentheses(t *testing.T) {
	output := runCompletionPTY(t, "\"hello\".si\t\r")
	if !bytes.Contains(output, []byte("[LINE:\"hello\".size()]")) {
		t.Fatalf("zero-argument call was not completed: %q", output)
	}
}

func TestClassCompletionUsesThePendingMultilineDeclaration(t *testing.T) {
	input := "class Profile\r@name: String\rdef _suffix(): String\rreturn \"!\"\rend\rdef label(): String\rreturn @na\t + self._su\t + _su\t\rend\rend\r"
	output := bytes.ReplaceAll(runCompletionPTY(t, input), []byte("\r"), nil)
	if !bytes.Contains(output, []byte("return @name + self._suffix() + _suffix()\n\tend\nend]")) {
		t.Fatalf("incomplete class members: %q", output)
	}
}

func TestRangeLiteralCompletionInsertsToArray(t *testing.T) {
	output := runCompletionPTY(t, "(1..10).to\t\r")
	if !bytes.Contains(output, []byte("[LINE:(1..10).to_a()]")) {
		t.Fatalf("Range literal call was not completed: %q", output)
	}
}

func TestCompletionAppliesVisibleImportEdit(t *testing.T) {
	for _, input := range []string{"math.sq\t(9)\r", "math.\t(9)\r"} {
		output := bytes.ReplaceAll(runCompletionPTY(t, input), []byte("\r"), nil)
		if !bytes.Contains(output, []byte("[LINE:import trb/std/math\nmath.sqrt(9)]")) {
			t.Fatalf("completion import was not preserved in the submitted line: %q", output)
		}
	}
}

func TestCompletionCyclesMethodsAfterDot(t *testing.T) {
	output := runCompletionPTYSteps(t,
		ptyInputStep{input: "\"Ada\".\t\t\r", waitAfter: 100 * time.Millisecond},
		ptyInputStep{input: "\r"},
	)
	_, tail, found := bytes.Cut(output, []byte(`[LINE:"Ada".`))
	method, _, closed := bytes.Cut(tail, []byte("]"))
	if !found || !closed || len(method) == 0 || bytes.ContainsAny(method, ".\r\n") {
		t.Fatalf("expected a selected method with one receiver: %q", output)
	}
}

func TestBareUniqueCompletionConfirmsThenSubmitsItsImport(t *testing.T) {
	output := bytes.ReplaceAll(runCompletionPTYSteps(t,
		ptyInputStep{input: "mat\t\r", waitAfter: 100 * time.Millisecond},
		ptyInputStep{input: "\r"},
	), []byte("\r"), nil)
	if !bytes.Contains(output, []byte("[LINE:import trb/std/math]")) {
		t.Fatalf("bare package completion did not confirm then submit its import: %q", output)
	}
}

func TestBareUniqueCompletionCanBeCancelled(t *testing.T) {
	output := bytes.ReplaceAll(runCompletionPTYSteps(t,
		ptyInputStep{input: "mat\t"},
		ptyInputStep{input: "\x1b", waitAfter: 600 * time.Millisecond},
		ptyInputStep{input: "\r"},
	), []byte("\r"), nil)
	if !bytes.Contains(output, []byte("[LINE:mat]")) {
		t.Fatalf("cancelled package completion did not restore its original input: %q", output)
	}
}

func TestBareUniqueCompletionBackspaceCancels(t *testing.T) {
	output := bytes.ReplaceAll(runCompletionPTY(t, "mat\t\x7f\r"), []byte("\r"), nil)
	if !bytes.Contains(output, []byte("[LINE:mat]")) {
		t.Fatalf("Backspace did not cancel the package completion: %q", output)
	}
}

func TestImportAwareTerminalCompletion(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"import trb/std/ma\t\r", "import trb/std/math"},
		{"import { Da\t } from trb/std/ti\t\r", "import { Date } from trb/std/time"},
		{"Dat\t.new(2025, 1, 2)\r", "import { Date } from trb/std/time\nDate.new(2025, 1, 2)"},
	} {
		output := bytes.ReplaceAll(runCompletionPTY(t, tc.input), []byte("\r"), nil)
		if !bytes.Contains(output, []byte("[LINE:"+tc.want+"]")) {
			t.Fatalf("input %q: expected %q, got %q", tc.input, tc.want, output)
		}
	}
	for _, tc := range []struct{ first, want string }{
		{"  Dat\t\r", "import { Date } from trb/std/time"},
		{"Dat\t\x7f", "Dat"},
	} {
		output := bytes.ReplaceAll(runCompletionPTYSteps(t,
			ptyInputStep{input: tc.first, waitAfter: 100 * time.Millisecond},
			ptyInputStep{input: "\r"},
		), []byte("\r"), nil)
		if !bytes.Contains(output, []byte("[LINE:"+tc.want+"]")) {
			t.Fatalf("input %q: expected %q, got %q", tc.first, tc.want, output)
		}
	}
}

func TestBareModuleCompletionDotContinuesImportedExpression(t *testing.T) {
	output := bytes.ReplaceAll(runCompletionPTY(t, "mat\t.sqrt(9)\r"), []byte("\r"), nil)
	if !bytes.Contains(output, []byte("[LINE:import trb/std/math\nmath.sqrt(9)]")) {
		t.Fatalf("module completion did not commit before dot: %q", output)
	}
}

func TestBareSelectedCompletionConfirmsThenSubmitsSelectedImport(t *testing.T) {
	output := bytes.ReplaceAll(runCompletionPTYSteps(t,
		ptyInputStep{input: "sha256\t\r", waitAfter: 100 * time.Millisecond},
		ptyInputStep{input: "\r"},
	), []byte("\r"), nil)
	if !bytes.Contains(output, []byte("[LINE:import { sha256 } from trb/std/")) {
		t.Fatalf("selected function completion did not confirm then submit its import: %q", output)
	}
}

func TestBareFunctionCompletionOpeningParenthesisContinuesImportedCall(t *testing.T) {
	output := bytes.ReplaceAll(runCompletionPTY(t, "sha256\t(\"value\")\r"), []byte("\r"), nil)
	if !bytes.Contains(output, []byte("[LINE:import { sha256 } from trb/std/")) ||
		!bytes.Contains(output, []byte("\nsha256(\"value\")]")) {
		t.Fatalf("function completion did not commit before opening parenthesis: %q", output)
	}
}

func TestMultilineInputIsAutomaticallyFormatted(t *testing.T) {
	input := "class User\r" +
		"    def value(): Integer\r" +
		"      return 1\r" +
		"       end\r" +
		"      end\r"
	output := bytes.ReplaceAll(runCompletionPTY(t, input), []byte("\r"), nil)
	want := []byte("[LINE:class User\n\tdef value(): Integer\n\t\treturn 1\n\tend\nend]")
	if !bytes.Contains(output, want) {
		t.Fatalf("multiline input was not formatted: %q", output)
	}
}

func TestCompletedMultilineInputRemainsVisibleAfterFormatting(t *testing.T) {
	output := runPTY(t, "class A\rend\r", true)
	terminal := vt10x.New(vt10x.WithSize(80, 24))
	if _, err := terminal.Write(output); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(terminal.String(), "\n") {
		if strings.TrimSpace(line) == "end" {
			return
		}
	}
	t.Fatalf("accepted end was erased from the terminal:\n%s\nraw=%q", terminal.String(), output)
}

func TestCompletedNestedMultilineInputRetainsInteractiveIndentation(t *testing.T) {
	output := runPTY(t, "class A\rdef abc()\rend\rend\r", true)
	terminal := vt10x.New(vt10x.WithSize(80, 24))
	if _, err := terminal.Write(output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(terminal.String(), "\n")
	want := []string{
		"trb:go> class A",
		"          def abc()",
		"          end",
		"        end",
	}
	for index, expected := range want {
		if actual := strings.TrimRight(lines[index], " "); actual != expected {
			t.Fatalf("rendered line %d=%q, want %q:\n%s\nraw=%q", index+1, actual, expected, terminal.String(), output)
		}
	}
}

func runCompletionPTY(t *testing.T, input string) []byte {
	return runPTY(t, input, false)
}

type ptyInputStep struct {
	input     string
	waitAfter time.Duration
}

func runCompletionPTYSteps(t *testing.T, steps ...ptyInputStep) []byte {
	return runPTYSteps(t, false, steps...)
}

func runPTY(t *testing.T, input string, screenOnly bool) []byte {
	return runPTYSteps(t, screenOnly, ptyInputStep{input: input})
}

func runPTYSteps(t *testing.T, screenOnly bool, steps ...ptyInputStep) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCompletionPTYChild$")
	command.Env = append(os.Environ(), replCompletionPTYChild+"=1")
	if screenOnly {
		command.Env = append(command.Env, replScreenPTYChild+"=1")
	}
	terminal, err := pty.Start(command)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()

	// Input sent before Readline enters raw mode can be echoed by the terminal
	// and collapse Escape/Enter into one buffered sequence under CPU contention.
	output := readPTYUntil(t, terminal, []byte("trb:go> "))
	for _, step := range steps {
		if _, err := terminal.Write([]byte(step.input)); err != nil {
			t.Fatal(err)
		}
		if step.waitAfter > 0 {
			time.Sleep(step.waitAfter)
		}
	}
	rest, err := io.ReadAll(terminal)
	output = append(output, rest...)
	if err != nil && ctx.Err() == nil && !errors.Is(err, syscall.EIO) {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatalf("timed out waiting for the REPL: %q", output)
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("REPL helper failed: %v: %q", err, output)
	}
	return output
}

func readPTYUntil(t *testing.T, terminal io.Reader, marker []byte) []byte {
	t.Helper()
	var output []byte
	buffer := make([]byte, 256)
	for !bytes.Contains(output, marker) {
		count, err := terminal.Read(buffer)
		output = append(output, buffer[:count]...)
		if err != nil {
			t.Fatalf("PTY closed before marker %q: %v: %q", marker, err, output)
		}
	}
	return output
}

func TestCompletionPTYChild(t *testing.T) {
	if os.Getenv(replCompletionPTYChild) != "1" {
		t.Skip("PTY helper process")
	}

	language := languageservice.New("go")
	packageImport := &languageservice.Import{Path: "trb/std/math", ModulePath: "trb/std/math"}
	language.SetCandidates(languageservice.Context{Symbols: []languageservice.Symbol{
		{
			Name: "Process", Kind: languageservice.CompletionModule,
			Members: []languageservice.Symbol{
				{Name: "Output", Kind: languageservice.CompletionType},
				{Name: "run", Kind: languageservice.CompletionMethod},
			},
		},
		{
			Name: "Date", Kind: languageservice.CompletionType, Detail: "class Date",
			Import: &languageservice.Import{Path: "trb/std/time", Symbol: "Date"},
		},
		{
			Name: "math", Kind: languageservice.CompletionModule, Detail: "trb/std/math", Import: packageImport,
			Members: []languageservice.Symbol{{
				Name: "sqrt", Kind: languageservice.CompletionFunction, Detail: "sqrt(value: Float): Float", Import: packageImport,
				Call: &languageservice.CallInfo{ParameterCount: 1},
			}},
		},
		{
			Name: "sha256", Kind: languageservice.CompletionFunction, Detail: "sha256(value: Bytes): Bytes — trb/std/digest",
			Import: &languageservice.Import{Path: "trb/std/digest", ModulePath: "trb/std/digest/index", Symbol: "sha256"},
			Call:   &languageservice.CallInfo{ParameterCount: 1},
		},
		{
			Name: "sha256", Kind: languageservice.CompletionFunction, Detail: "sha256(key: Bytes, value: Bytes): Bytes — trb/std/hmac",
			Import: &languageservice.Import{Path: "trb/std/hmac", ModulePath: "trb/std/hmac/index", Symbol: "sha256"},
			Call:   &languageservice.CallInfo{ParameterCount: 2},
		},
	}})
	terminal, err := newTerminalReader(Options{Mode: "go", language: language}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]bool{
		"autopairs":             false,
		"cursor-position-probe": false,
	} {
		if err := terminal.Config.Set(name, value); err != nil {
			t.Fatal(err)
		}
	}
	reader := &terminalSubmissionReader{terminal: terminal}
	line, err := reader.Read()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv(replScreenPTYChild) == "1" {
		return
	}
	fmt.Fprintf(os.Stdout, "\r\n[LINE:%s]\r\n", line)
}

func TestIterationParameterCompletionInTerminal(t *testing.T) {
	output := runCompletionPTY(t, "[\"Ada\"].map { |name| na\t.upc\t }\r")
	if !bytes.Contains(output, []byte(`[LINE:["Ada"].map { |name| name.upcase() }]`)) {
		t.Fatalf("iteration completion was not inserted: %q", output)
	}
	output = runCompletionPTY(t, "[\"Ada\"].concurrent_map(lim\t2) { |word| word }\r")
	if !bytes.Contains(output, []byte(`[LINE:["Ada"].concurrent_map(limit: 2) { |word| word }]`)) {
		t.Fatalf("argument label completion was not inserted: %q", output)
	}
}

func TestMemberCompletionEditsOnlyTheMethodToken(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"existing call", "\"Ada\".upc()\x1b[D\x1b[D\t\r", `"Ada".upcase()`},
		{"interpolation", "\"answer #{42.pos\t}\"\r", `"answer #{42.positive?()}"`},
		{"indexed receiver", "[\"Ada\"][0].upc\t\r", `["Ada"][0].upcase()`},
		{"qualified type", "row: Proc\t? := nil\r", "row: Process::Output? := nil"},
		{"empty member prefix", "true.\t\r", "true.to_s()"},
		{"empty prefix in type query", ":type true.\t\r", ":type true.to_s()"},
		{"empty prefix before call", "true.()\x1b[D\x1b[D\t\r", "true.to_s()"},
		{"empty prefix after Unicode", "\"🍐\" + true.\t\r", "\"🍐\" + true.to_s()"},
		{"nested type", "row: Process::\t? := nil\r", "row: Process::Output? := nil"},
		{"type query", ":type \"Ada\".upc\t\r", `:type "Ada".upcase()`},
		{"type query excludes missing import", ":type math.sq\t(9)\r", `:type math.sq(9)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := runCompletionPTY(t, tc.input)
			if !bytes.Contains(output, []byte("[LINE:"+tc.want+"]")) {
				t.Fatalf("completed input %q, want %q", output, tc.want)
			}
		})
	}
}
