package repl

import (
	"bytes"
	"strings"
	"testing"
)

func TestNamespacedRecordValuesSurviveDeclarationsAndReload(t *testing.T) {
	const input = `module First
record Entry
value: Integer
copy: Integer = value
end
end
first := First::Entry.new(value: 3)
module Second
record Entry
value: String
copy: String = value
end
end
second := Second::Entry.new(value: "kept")
puts(first.copy)
puts(second.copy)
:reload
puts(first.copy)
puts(second.copy)
:quit
`
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := Run(Options{Mode: mode, Stdin: strings.NewReader(input), Stdout: &stdout, Stderr: &stderr, Compile: conditionalSessionCompiler(mode)})
			if err != nil || stderr.Len() != 0 {
				t.Fatalf("REPL: err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
			}
			if got, want := stdout.String(), "First::Entry(value: 3, copy: 3) : First::Entry\nSecond::Entry(value: \"kept\", copy: \"kept\") : Second::Entry\n3\nkept\nreloaded\n3\nkept\n3\nkept\n"; got != want {
				t.Fatalf("retained records: got %q, want %q", got, want)
			}
		})
	}
}

func TestDottedRecordConstructorsInSession(t *testing.T) {
	const input = `import { Process as Runner } from trb/std/process
module Rows
record Output
stdout: String
end
end
puts(Runner.Output.new(stdout: "imported", stderr: "", success: true, status: 0).stdout)
puts(Rows.Output.new(stdout: "local").stdout)
`
	for _, mode := range []string{"go", "ruby", "typescript"} {
		t.Run(mode, func(t *testing.T) {
			session, err := conditionalSessionCompiler(mode)(input, nil)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			evaluator := NewEvaluator(&out, mode)
			t.Cleanup(func() { _ = evaluator.Close() })
			program := session.Session.IR
			if err := evaluator.LoadProject(session.Programs, program.ModulePath); err != nil {
				t.Fatal(err)
			}
			evaluator.LoadDefinitions(program)
			if _, err := evaluator.Evaluate(program.Statements, program.ModulePath); err != nil || out.String() != "imported\nlocal\n" {
				t.Fatalf("REPL: err=%v stdout=%q", err, out.String())
			}
		})
	}
}
