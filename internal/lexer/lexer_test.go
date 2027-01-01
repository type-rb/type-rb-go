package lexer

import (
	"testing"

	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/token"
)

func TestLexPreservesCommentsAndSpans(t *testing.T) {
	tokens, diags := Lex([]byte("class User # target\nname := \"A\"\nend\n"))
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	found := false
	for _, tok := range tokens {
		if tok.Kind == token.Comment {
			found = true
			if tok.Lexeme != "# target" || tok.Span.Start.Line != 1 {
				t.Fatalf("bad comment token: %#v", tok)
			}
		}
	}
	if !found {
		t.Fatal("comment token not emitted")
	}
}

func TestLexFragmentKeepsOriginalPositions(t *testing.T) {
	base := token.Position{Offset: 20, Line: 4, Column: 12}
	tokens, ok := LexFragment([]byte("名前\n  x"), base)
	if !ok || len(tokens) != 4 || tokens[0].Span.Start != base ||
		tokens[0].Span.End != (token.Position{Offset: 26, Line: 4, Column: 14}) ||
		tokens[2].Span.Start != (token.Position{Offset: 29, Line: 5, Column: 3}) ||
		tokens[3].Kind != token.EOF || tokens[3].Span.Start != tokens[2].Span.End {
		t.Fatalf("fragment: %v, ok=%v", tokens, ok)
	}
	line, diagnostics := Lex([]byte(`"📚" 名前`))
	if len(diagnostics) != 0 || line[1].Span.Start != (token.Position{Offset: 7, Line: 1, Column: 5}) {
		t.Fatalf("position after string: %v, %v", line, diagnostics)
	}
	if tokens, ok := LexFragment([]byte{'"'}, base); ok || tokens != nil {
		t.Fatalf("malformed fragment: %v, ok=%v", tokens, ok)
	}
}

func TestInterpolationSpans(t *testing.T) {
	const source = "s := \"📚 #{名前}\\#{text}\n#{items.map { |x| x }} #{name."
	tokens, diags := Lex([]byte(source))
	if len(diags) != 1 {
		t.Fatalf("expected an unfinished string: %v", diags)
	}
	spans := InterpolationSpans(tokens[2])
	if len(spans) != 3 || spans[0].Start != (token.Position{Offset: 13, Line: 1, Column: 11}) ||
		spans[1].Start.Line != 2 || spans[1].Start.Column != 3 || spans[2].End.Offset != len(source) {
		t.Fatalf("interpolations: %+v", spans)
	}
	for i, want := range []string{"名前", "items.map { |x| x }", "name."} {
		if got := source[spans[i].Start.Offset:spans[i].End.Offset]; got != want {
			t.Fatalf("expression %d: %q, want %q", i, got, want)
		}
	}
}

func TestLexUnicodeIdentifier(t *testing.T) {
	tokens, diags := Lex([]byte("名前 := \"太郎\"\n"))
	if len(diags) != 0 || tokens[0].Lexeme != "名前" {
		t.Fatalf("tokens=%#v diagnostics=%v", tokens, diags)
	}
}

func TestLexRejectsUnsupportedUnicodeAsOneCharacter(t *testing.T) {
	for _, text := range []string{"😀", "١", "\u0301", "²", "Ⅳ", "\u200d", "\u0378"} {
		t.Run(text, func(t *testing.T) {
			prefix := "名前 := 1\n1"
			tokens, diags := Lex([]byte(prefix + text + "\n次 := 2\n"))
			if len(diags) != 1 || diags[0].Code != diagnostic.SyntaxError {
				t.Fatalf("diagnostics=%#v", diags)
			}
			span := diags[0].Span
			if span.Start.Offset != len(prefix) || span.End.Offset != len(prefix)+len(text) || span.Start.Line != 2 || span.Start.Column != 2 || span.End.Column != 3 {
				t.Fatalf("character span=%#v", span)
			}
			found := false
			for _, item := range tokens {
				if item.Span == span {
					found = item.Lexeme == text
				}
			}
			if !found {
				t.Fatalf("original Unicode character was not retained: %#v", tokens)
			}
		})
	}
}

func TestLexKeepsUnicodeLiteralAndIdentifierBoundaries(t *testing.T) {
	_, diags := Lex([]byte("値١ := \"😀 e\u0301 Ⅳ\" # \u0378\nputs(値١)\n"))
	if len(diags) != 0 {
		t.Fatalf("valid Unicode source: %#v", diags)
	}
}

func TestLexRejectsInvalidUTF8AtTheFirstInvalidByte(t *testing.T) {
	source := append([]byte("名前 := 1\nvalue := "), 0xff, 0xfe)
	tokens, diagnostics := Lex(source)
	if len(tokens) != 1 || tokens[0].Kind != token.EOF {
		t.Fatalf("invalid source produced tokens: %#v", tokens)
	}
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics=%#v", diagnostics)
	}
	item := diagnostics[0]
	wantOffset := len([]byte("名前 := 1\nvalue := "))
	if item.Code != diagnostic.SyntaxError || item.Message != "source is not valid UTF-8" {
		t.Fatalf("unexpected diagnostic: %#v", item)
	}
	if item.Span.Start.Offset != wantOffset || item.Span.Start.Line != 2 || item.Span.Start.Column != 10 || item.Span.End.Offset != wantOffset+1 || item.Span.End.Column != 11 {
		t.Fatalf("unexpected invalid byte span: %#v", item.Span)
	}
}

func TestLexRangeOperatorsLongestFirst(t *testing.T) {
	tokens, diagnostics := Lex([]byte("0..10\n0...10\n"))
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	operators := []string{}
	for _, item := range tokens {
		if item.Kind == token.Operator {
			operators = append(operators, item.Lexeme)
		}
	}
	if len(operators) != 2 || operators[0] != ".." || operators[1] != "..." {
		t.Fatalf("range operators were not tokenized atomically: %#v", operators)
	}
}

func TestPercentLiteralsAndRemaindersInPartialBuffers(t *testing.T) {
	for _, src := range []string{"7%q", "7%quantity", "7 %q", "n%w", "n %q", "n %quantity", "puts(n %q)", "n%(q+1)", "(n+1)%i", "items[0]%q"} {
		tokens, diags := Lex([]byte(src + "\n"))
		count := 0
		for _, item := range tokens {
			if item.Kind == token.Operator && item.Lexeme == "%" {
				count++
			}
		}
		if len(diags) != 0 || count != 1 {
			t.Errorf("remainder %q: tokens=%#v diagnostics=%v", src, tokens, diags)
		}
	}
	for _, literal := range []string{"%q{outer {inner} \\} text}", "%w[one two]", "%(alpha beta)", "%Q!ok!"} {
		for _, prefix := range []string{"text := ", "return ", "puts "} {
			tokens, diags := Lex([]byte(prefix + literal))
			last := tokens[len(tokens)-2]
			if len(diags) != 0 || last.Kind != token.NativeLiteral || last.Lexeme != literal {
				t.Errorf("literal %q: token=%#v diagnostics=%v", prefix+literal, last, diags)
			}
		}
	}
	for _, src := range []string{"1<<2\n", "v<<amount\n", "v << 2\n", "array[0]<<amount\n"} {
		tokens, diags := Lex([]byte(src))
		if len(diags) != 0 || ContextAtEnd([]byte(src)).Text {
			t.Errorf("shift %q swallowed input: tokens=%#v diagnostics=%v", src, tokens, diags)
		}
	}
	for _, literal := range []string{"<<~SQL", "%q{hello\n  ", "%Q(one (two) \\)\n  name.upc", "%w[alpha\n    ", "<<~SQL\n   name.upc"} {
		src := []byte("s := " + literal)
		tokens, diags := Lex(src)
		last := tokens[len(tokens)-2]
		if len(diags) != 1 || last.Kind != token.NativeLiteral || last.Lexeme != literal || last.Span.End.Offset != len(src) || !ContextAtEnd(src).Text {
			t.Errorf("unfinished %q: token=%#v diagnostics=%v context=%#v", literal, last, diags, ContextAtEnd(src))
		}
	}
}

func TestLexRegexMayStartAfterStatementSeparator(t *testing.T) {
	tokens, diagnostics := Lex([]byte("value := 1; /a;b/ # comment; text\n"))
	if len(diagnostics) != 0 {
		t.Fatal(diagnostics)
	}
	for _, item := range tokens {
		if item.Kind == token.NativeLiteral && item.Lexeme == "/a;b/" {
			return
		}
	}
	t.Fatalf("regex after semicolon was not retained as one literal: %#v", tokens)
}
