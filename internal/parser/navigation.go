package parser

import (
	"slices"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/token"
)

// ParseIncompleteCall is only for read-only navigation after a failed check.
// Close an unfinished member argument at the end of its line. A zero-width
// token leaves every real spelling and position, including later uses, intact.
func ParseIncompleteCall(source []byte) *ast.Program {
	tokens, diagnostics := lexer.Lex(source)
	if len(diagnostics) != 0 {
		return nil
	}
	var opens []int
	for i, t := range tokens {
		switch t.Lexeme {
		case "(":
			opens = append(opens, i)
		case ")":
			if len(opens) == 0 {
				return nil
			}
			opens = opens[:len(opens)-1]
		}
	}
	if len(opens) == 0 || opens[0] == 0 || tokens[opens[0]-1].Kind != token.Identifier {
		return nil
	}
	// Nested calls on the same line share an argument boundary. Separate
	// unfinished statements do not have a unique repair.
	open := opens[len(opens)-1]
	if tokens[open].Span.Start.Line != tokens[opens[0]].Span.Start.Line {
		return nil
	}
	end := open + 1
	for tokens[end].Kind == token.Newline || tokens[end].Kind == token.Comment {
		end++
	}
	for tokens[end].Kind != token.Newline && tokens[end].Kind != token.Comment && tokens[end].Kind != token.EOF && tokens[end].Lexeme != "}" {
		end++
	}
	// Only consider an argument ending in a member access or an
	// interpolated string. An incomplete operator has no safe boundary.
	if len(lexer.InterpolationSpans(tokens[end-1])) == 0 {
		dot := end - 1
		if tokens[dot].Kind == token.Identifier {
			dot--
		}
		if dot <= open+1 || tokens[dot].Lexeme != "." && tokens[dot].Lexeme != "&." {
			return nil
		}
		if dot == end-1 {
			tokens = slices.Delete(tokens, dot, end)
			end--
		}
	}
	at := tokens[end-1].Span.End
	close := token.Token{Kind: token.Punct, Lexeme: ")", Span: token.Span{Start: at, End: at}}
	tokens = slices.Insert(tokens, end, slices.Repeat([]token.Token{close}, len(opens))...)
	program, diagnostics := parseTokens(source, tokens, nil, nil)
	if len(diagnostics) != 0 {
		return nil
	}
	return program
}
