package parser

import (
	"testing"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/lexer"
)

func TestNestedGenericClosersPreserveParameterAndExpressionDelimiters(t *testing.T) {
	program, diagnostics := Parse([]byte(`def pick(rows: Array<Array<Array<Integer>>>, index: Integer = add(8 >> 1, 2)): Integer
	return index
end
`))
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	method := program.Statements[0].(*ast.MethodStatement)
	if len(method.Parameters) != 2 || method.Parameters[1].Name != "index" {
		t.Fatalf("following parameter was not preserved: %#v", method.Parameters)
	}
	current := method.Parameters[0].Type
	for range 3 {
		if current.Name != "Array" || len(current.Arguments) != 1 {
			t.Fatalf("nested Array type was not preserved: %#v", current)
		}
		current = current.Arguments[0]
	}
	if current.Name != "Integer" {
		t.Fatalf("nested element type: %#v", current)
	}
	call, ok := method.Parameters[1].Default.(*ast.CallExpression)
	if !ok || len(call.Arguments) != 2 {
		t.Fatalf("default call arguments were not preserved: %#v", method.Parameters[1].Default)
	}
	shift, ok := call.Arguments[0].Value.(*ast.BinaryExpression)
	if !ok || shift.Operator != ">>" {
		t.Fatalf("shift operator was not preserved: %#v", call.Arguments[0].Value)
	}
}

func TestParameterDefaultsKeepComparisonsAndGenericCallsSeparate(t *testing.T) {
	for _, tc := range []struct{ expr, op string }{
		{"1 < 2", "<"},
		{"1 < 2 && 4 > (3)", "&&"},
		{"both(1 < 2, 3 > 2)", ""},
		{"both(3 > 2, 1 < 2)", ""},
		{"pick<Integer, Array<String>>(8 >> 1)", ""},
		{"pick<Array<Integer>, String>(8) >> 1", ">>"},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			program, diagnostics := Parse([]byte("def show(ok: Boolean = " + tc.expr + ", *, name: String, more: Boolean = 3 > (2))\n puts(name)\nend\n"))
			if len(diagnostics) != 0 {
				t.Fatal(diagnostics)
			}
			params := program.Statements[0].(*ast.MethodStatement).Parameters
			if len(params) != 3 || params[1].Name != "name" || !params[1].NamedOnly || !params[2].NamedOnly || params[2].Default == nil {
				t.Fatalf("expected both named parameters after %s, got %#v", tc.expr, params)
			}
			if tc.op == "" {
				if _, ok := params[0].Default.(*ast.CallExpression); !ok {
					t.Errorf("lost call: %#v", params[0].Default)
				}
			} else if op, ok := params[0].Default.(*ast.BinaryExpression); !ok || op.Operator != tc.op {
				t.Errorf("expected %s, got %#v", tc.op, params[0].Default)
			}
		})
	}
}

func TestBinaryOperatorLineEndings(t *testing.T) {
	check := func(source string, want bool) {
		t.Helper()
		tokens, diagnostics := lexer.Lex([]byte(source))
		if len(diagnostics) != 0 || ContinuesExpression(tokens) != want {
			t.Errorf("continuation for %q: want %t, diagnostics %v", source, want, diagnostics)
		}
	}
	for op := range precedences {
		check("value "+op+" # trailing\n", true)
	}
	for _, line := range []string{"items.each do |x|", "items.map { |x|", "call() catch |err|", "return <p />", "re := /expr/"} {
		check(line, false)
	}
	for _, line := range []string{"items.map { |x| x }.size() |", "items.any? { |x| x } ||"} {
		check(line, true)
	}
}
