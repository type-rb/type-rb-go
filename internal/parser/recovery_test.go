package parser

import (
	"strings"
	"testing"

	"github.com/type-rb/type-rb-go/internal/ast"
)

func TestParseMethodRecoversFromUnclosedParameterList(t *testing.T) {
	for _, source := range []string{"def test(", "def test(value: String"} {
		t.Run(source, func(t *testing.T) {
			program, diagnostics := Parse([]byte(source))
			found := false
			for _, item := range diagnostics {
				if item.Message == "unclosed parameter list" {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("diagnostics=%v", diagnostics)
			}
			if len(program.Statements) != 1 {
				t.Fatalf("statements=%#v", program.Statements)
			}
			method, ok := program.Statements[0].(*ast.MethodStatement)
			if !ok || method.Name != "test" {
				t.Fatalf("method=%#v", program.Statements[0])
			}
			if strings.Contains(source, "value") && (len(method.Parameters) != 1 || method.Parameters[0].Name != "value") {
				t.Fatalf("parameters=%#v", method.Parameters)
			}
		})
	}
}

func TestParseMalformedCallExpressionFallsBackWithoutPanicking(t *testing.T) {
	program, diagnostics := Parse([]byte("E(;+O"))
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics=%v", diagnostics)
	}
	if len(program.Statements) != 1 {
		t.Fatalf("statements=%#v", program.Statements)
	}
	statement, ok := program.Statements[0].(*ast.NativeStatement)
	if !ok || statement.Text != "E(;+O" {
		t.Fatalf("statement=%#v", program.Statements[0])
	}
}

func TestParsePartialExpressionRetainsUnconsumedTokens(t *testing.T) {
	for _, expression := range []string{"4.930380657631324e-32", "1.5 unexpected", "value() trailing"} {
		t.Run(expression, func(t *testing.T) {
			program, diagnostics := Parse([]byte("value := " + expression))
			if len(diagnostics) != 0 || len(program.Statements) != 1 {
				t.Fatalf("statements=%#v diagnostics=%v", program.Statements, diagnostics)
			}
			declaration, ok := program.Statements[0].(*ast.VariableStatement)
			if !ok {
				t.Fatalf("declaration=%#v", program.Statements[0])
			}
			value, ok := declaration.Value.(*ast.NativeExpression)
			if !ok || value.Text != expression {
				t.Fatalf("value=%#v; want the complete expression %q", declaration.Value, expression)
			}
		})
	}
}

func TestParseAliasAndNewtypeDeclarations(t *testing.T) {
	program, diagnostics := Parse([]byte("alias Users = Array<User>\nnewtype UserId = Integer\n"))
	if len(diagnostics) != 0 || len(program.Statements) != 2 {
		t.Fatalf("statements=%#v diagnostics=%v", program.Statements, diagnostics)
	}
	if alias, ok := program.Statements[0].(*ast.TypeAliasStatement); !ok || alias.Name != "Users" || alias.Target.Name != "Array" {
		t.Fatalf("alias=%#v", program.Statements[0])
	}
	if newtype, ok := program.Statements[1].(*ast.NewtypeStatement); !ok || newtype.Name != "UserId" || newtype.Target.Name != "Integer" {
		t.Fatalf("newtype=%#v", program.Statements[1])
	}
}

func TestParseLegacyTypeAliasReportsMigration(t *testing.T) {
	for _, source := range []string{"type UserId = Integer", "type List<T> = Array<T>"} {
		program, diagnostics := Parse([]byte(source + "\n"))
		if len(program.Statements) != 1 {
			t.Fatalf("%q: statements=%#v", source, program.Statements)
		}
		if _, ok := program.Statements[0].(*ast.TypeAliasStatement); !ok {
			t.Fatalf("%q: recovered statement=%#v", source, program.Statements[0])
		}
		if len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Message, "use alias") || !strings.Contains(diagnostics[0].Message, "or newtype") {
			t.Fatalf("%q: diagnostics=%v", source, diagnostics)
		}
	}
	_, diagnostics := Parse([]byte("type UserId\n"))
	for _, item := range diagnostics {
		if item.Message == typeAliasMovedMessage {
			return
		}
	}
	t.Fatalf("missing migration hint on unfinished alias: %v", diagnostics)
}

func TestParseTypeIdentifierAtStatementStart(t *testing.T) {
	for _, source := range []string{
		`type := "Ada"`, `type: String := "Ada"`, `type = "Gus"`,
		"type", "type.upcase()", "type()", "type[0]", "type == other",
		"type catch |error|\nreturn recover(error)\nend",
	} {
		program, diagnostics := Parse([]byte(source + "\n"))
		if len(diagnostics) != 0 || len(program.Statements) != 1 || len(program.NativeIslands) != 0 {
			t.Errorf("%q: statements=%#v diagnostics=%v", source, program.Statements, diagnostics)
		}
	}
}

func TestNewtypeBodyMarkerDoesNotCaptureFollowingFunction(t *testing.T) {
	source := "newtype Count = Integer\ndef following(): Integer\nreturn 1\nend\nnewtype Label = String do\nprivate new\ndef text(): String\nreturn value()\nend\nend\n"
	program, diagnostics := Parse([]byte(source))
	if len(diagnostics) != 0 || len(program.Statements) != 3 {
		t.Fatalf("statements=%#v diagnostics=%v", program.Statements, diagnostics)
	}
	if first := program.Statements[0].(*ast.NewtypeStatement); first.HasBody || len(first.Body) != 0 {
		t.Fatalf("bodyless newtype = %#v", first)
	}
	if method, ok := program.Statements[1].(*ast.MethodStatement); !ok || method.Name != "following" {
		t.Fatalf("top-level function = %#v", program.Statements[1])
	}
	last := program.Statements[2].(*ast.NewtypeStatement)
	if !last.HasBody || !last.PrivateNew || len(last.Body) != 1 {
		t.Fatalf("newtype body = %#v", last)
	}
}
