package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/formatter"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/repl"
)

func TestSpacedTypeClosers(t *testing.T) {
	const program = `alias Names = Array<String>

record Handler
	values: Array<Integer>
	lookup: Hash<String, Array<Integer?>>
	callbacks: Array<(Integer) -> String>
	name: String
end

interface Source<T>
	get(): T
end

class Box<T>
	@value: T
	def initialize(value: T)
		@value = value
	end
	def get(): T
		return @value
	end
end

class Label implements Source<String>
	def get(): String
		return "held"
	end
end

def items(): Array<() -> Void>
	return []
end

def echo<T>(value: T): T
	return value
end

def main()
	names: Names := [Label.new().get()]
	puts(echo<String>(names[0]))
	puts(Box<Integer>.new(3).get())
	puts(items().size())
end
`
	for _, open := range []string{"<", " <", "< ", " < "} {
		t.Run("X"+open+"T>", func(t *testing.T) {
			source := strings.ReplaceAll(program, "<", open)
			for _, line := range strings.Split(source, "\n") {
				if !strings.HasSuffix(line, ">") {
					continue
				}
				tokens, diagnostics := lexer.Lex([]byte(line))
				if len(diagnostics) != 0 || parser.ContinuesExpression(tokens) {
					t.Errorf("type closer continued %q: %v", line, diagnostics)
				}
			}
			for _, fragment := range strings.Split(strings.TrimSpace(source), "\n\n") {
				if !repl.Complete(fragment) {
					t.Errorf("incomplete declaration: %s", fragment)
				}
			}
			for _, line := range []string{"alias A = Array<T>", "field: Array<Integer?>", "f<T>", "field: Array<Array<T>>", "run: Array<(T) -> T>"} {
				if !repl.Complete(strings.ReplaceAll(line, "<", open)) {
					t.Errorf("REPL continued %s", line)
				}
			}
			if got := formatter.ReindentPartial([]byte(source)); string(got) != source {
				t.Errorf("indentation changed: %s", got)
			}
			formatted, diagnostics := formatter.Format([]byte(source))
			if len(diagnostics) != 0 {
				t.Fatalf("format: %v", diagnostics)
			}
			again, diagnostics := formatter.Format(formatted)
			if len(diagnostics) != 0 || !bytes.Equal(formatted, again) {
				t.Errorf("unstable formatting: %s\n%s %v", formatted, again, diagnostics)
			}
			path := filepath.Join(t.TempDir(), "main.trb")
			if err := os.WriteFile(path, []byte(source), 0644); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			cmd := &CLI{Stdout: &stdout, Stderr: &stderr}
			if status := cmd.Run([]string{"run", path}); status != 0 || stdout.String() != "held\n3\n0\n" {
				t.Errorf("run: %d %q %s", status, stdout.String(), stderr.String())
			}
		})
	}
}

func TestComparisonContinuationAfterLessThan(t *testing.T) {
	for _, expr := range []string{"a < 3 ? c >", "LIMIT < 4 ? c >", "LIMIT < 4 && c >", "a < b ? c >", "a < b ? (c + 1) >"} {
		rhs := "2"
		if strings.Contains(expr, "?") {
			rhs += " : false"
		}
		formatted, diagnostics := formatter.Format([]byte("x := " + expr + "\n" + rhs + "\n"))
		if len(diagnostics) != 0 {
			t.Fatalf("format %q: %v", expr, diagnostics)
		}
		if again, ds := formatter.Format(formatted); len(ds) != 0 || !bytes.Equal(formatted, again) {
			t.Errorf("unstable formatting for %q: %q, %q, %v", expr, formatted, again, ds)
		}
		if repl.Complete(expr) {
			t.Errorf("REPL accepted incomplete comparison %q", expr)
		}
		if got := formatter.NextLineIndent([]byte(expr + "\n")); got != "\t" {
			t.Errorf("%s indent: %q", expr, got)
		}
	}
}
