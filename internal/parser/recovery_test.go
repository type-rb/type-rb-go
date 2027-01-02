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

func TestIncompleteCallNavigationBoundaries(t *testing.T) {
	// The argument is the unknown field, not its receiver. Neither the
	// missing name nor the extra closing delimiter owns a source byte.
	for _, operator := range []string{".", "&."} {
		before := "def main()\r\n\tvalue := format(item" + operator
		parsed := ParseIncompleteCall([]byte(before + " # label\r\nend\r\n"))
		if parsed == nil {
			t.Fatal(before)
		}
		decl := parsed.Statements[0].(*ast.MethodStatement).Body[0].(*ast.VariableStatement)
		call := decl.Value.(*ast.CallExpression)
		member, ok := call.Arguments[0].Value.(*ast.MemberExpression)
		if !ok || member.Name != "" || member.NameSpan.Start != member.NameSpan.End ||
			member.NameSpan.Start.Offset != len(before) || call.Span().End.Offset != len(before) || member.Safe != (operator == "&.") {
			t.Errorf("%s: unexpected recovered argument %#v", before, call.Arguments[0].Value)
		}
	}

	for _, input := range []string{
		"puts((item.author.) # )",
		"puts((item.author. # )\r\n\t)",
		"puts( # outer\r\n\tupper(\r\n\t\titem.author.na",
		"puts(((item.author.na\r\n\t)\r\n\t)",
		"puts((item.author.na); puts(item)",
		"puts(item.author.name.upcase()",
		"puts([item].map { |entry| entry.author. }[index]",
		"puts([\r\n\titem.author.\r\n\t][0]",
		"puts([item.author.na]",
		"puts(item.author.name[0]",
		`puts("by #{"📚 #{item.author.}"}"`,
		`puts(["📚 #{item.author.}"]`,
		`puts({by: item.author.}["by"]`,
		`puts(("📚 #{item.author.} / #{item.title}")`,
	} {
		text := "def main()\r\n\t" + input + "\r\n\tputs(later)\r\nend\r\n"
		source := []byte(text)
		parsed := ParseIncompleteCall(source)
		if parsed == nil || len(parsed.NativeIslands) != 0 || string(source) != text {
			t.Errorf("failed to isolate %q", input)
			continue
		}
		method := parsed.Statements[0].(*ast.MethodStatement)
		last := method.Body[len(method.Body)-1]
		if last.Span().Start.Offset != strings.Index(text, "puts(later)") {
			t.Errorf("%q moved later statement to %v", input, last.Span())
		}
	}
	for _, input := range []string{
		"puts((item.author))", "puts((item.author..)", "puts((item +)",
		"puts(item.na\nputs(item.na", "puts(item.na; puts(item.na",
		"puts(item.na # comment\n(item.na", "puts( # outer\nitem.na\nputs(item.na",
		"puts((item.author.na]", "puts([item.author.na)",
		"puts([item.author.na][", "puts(([item.author..][0])",
		`puts("#{item.}", "#{item.name}"`,
		"puts((item.author.na\nother.name)", "puts((item.author.na\n]",
		`puts("📚 #{item.} / #{item.}"`, `puts("📚 #{item.`,
	} {
		if ParseIncompleteCall([]byte("def main()\n"+input+"\nend\n")) != nil {
			t.Errorf("unexpected navigation tree for %q", input)
		}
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
