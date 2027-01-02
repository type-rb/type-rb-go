package parser

import (
	"bytes"
	"slices"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/token"
)

// ParseIncompleteCall is only for read-only navigation after a failed check.
// Close a call after its last identifiable member argument. A zero-width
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
	// Nested calls can share an argument boundary across a line break
	// just after "(". Separate unfinished statements have no unique repair.
	open := opens[len(opens)-1]
	afterOpen := false
	for _, t := range tokens[opens[0]:open] {
		if t.Kind == token.Newline || t.Kind == token.Comment {
			if !afterOpen {
				return nil
			}
			continue
		}
		if t.Lexeme == ";" {
			return nil
		}
		afterOpen = t.Lexeme == "("
	}
	end := incompleteArgumentEnd(tokens, open)
	if end < 0 {
		return nil
	}
	last := incompleteArgumentTail(tokens, open, end)
	spans := lexer.InterpolationSpans(tokens[last])
	if len(spans) == 0 {
		dot := last
		if tokens[dot].Kind == token.Identifier {
			dot--
		}
		if dot <= open+1 || tokens[dot].Lexeme != "." && tokens[dot].Lexeme != "&." {
			return nil
		}
		if dot == last {
			tokens = slices.Delete(tokens, dot, dot+1)
			end--
		}
	}
	at := tokens[end-1].Span.End
	close := token.Token{Kind: token.Punct, Lexeme: ")", Span: token.Span{Start: at, End: at}}
	tokens = slices.Insert(tokens, end, slices.Repeat([]token.Token{close}, len(opens))...)
	if !navigationDelimitersMatch(tokens) {
		return nil
	}
	program, diagnostics := parseTokens(source, tokens, nil, nil)
	// Closing the call may expose a single unfinished interpolation.
	// It must belong to this argument, even in a nested string.
	if len(diagnostics) == 1 && slices.ContainsFunc(spans, func(span token.Span) bool {
		at := diagnostics[0].Span
		return span.Start.Offset <= at.Start.Offset && at.End.Offset <= span.End.Offset
	}) {
		if masked := MaskIncompleteMember(source, diagnostics[0]); masked != nil {
			item := &tokens[last]
			item.Lexeme = string(masked[item.Span.Start.Offset:item.Span.End.Offset])
			program, diagnostics = parseTokens(masked, tokens, nil, nil)
		}
	}
	if len(diagnostics) != 0 {
		return nil
	}
	return program
}

// Stop at the surrounding statement or block. A nested block such as a
// map argument owns its closing brace and any internal separators.
func incompleteArgumentEnd(tokens []token.Token, open int) int {
	depth := 0
	for i := open + 1; i < len(tokens); i++ {
		t := tokens[i]
		if t.Kind == token.Newline || t.Kind == token.Comment {
			// Allow a break just inside a group. Do not absorb another statement.
			prev := tokens[i-1].Lexeme
			afterOpen := prev == "(" || prev == "["
			if !afterOpen && depth == 0 {
				return i
			}
			for tokens[i].Kind == token.Newline || tokens[i].Kind == token.Comment {
				i++
			}
			t = tokens[i]
			if !afterOpen && t.Lexeme != ")" && t.Lexeme != "}" && t.Lexeme != "]" {
				return -1
			}
		}
		if t.Kind == token.EOF || depth == 0 && (t.Lexeme == "}" || t.Lexeme == ";") {
			return i
		}
		switch t.Lexeme {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			if depth == 0 {
				return -1
			}
			depth--
		}
	}
	return -1
}

// The parser can retain unsupported statements as native code. Check that
// closing the call leaves no unmatched or crossed delimiters in the draft.
func navigationDelimitersMatch(tokens []token.Token) bool {
	var closing []string
	for _, t := range tokens {
		switch t.Lexeme {
		case "(":
			closing = append(closing, ")")
		case "[":
			closing = append(closing, "]")
		case "{":
			closing = append(closing, "}")
		case ")", "]", "}":
			if len(closing) == 0 || closing[len(closing)-1] != t.Lexeme {
				return false
			}
			closing = closing[:len(closing)-1]
		}
	}
	return len(closing) == 0
}

// Locate the last expression inside closed groups or a block result.
// Keep the authored delimiters in the temporary parse.
func incompleteArgumentTail(tokens []token.Token, open, end int) int {
	i := end - 1
	for i > open {
		if tokens[i].Kind == token.Newline || tokens[i].Kind == token.Comment {
			i--
			continue
		}
		switch tokens[i].Lexeme {
		case ")":
			i--
			if i > open && tokens[i].Lexeme == "(" && tokens[i-1].Kind == token.Identifier {
				i--
			}
		case "}":
			i--
		case "]":
			// Step past a simple index, or into an array such as [item.name].
			if i >= open+3 && tokens[i-2].Lexeme == "[" &&
				(tokens[i-1].Kind == token.Number || tokens[i-1].Kind == token.Identifier) {
				i -= 3
			} else {
				i--
			}
		default:
			return i
		}
	}
	return i
}

// MaskIncompleteMember returns a copy with one trailing member operator
// replaced by spaces for read-only navigation, or nil for other errors.
func MaskIncompleteMember(source []byte, problem diagnostic.Diagnostic) []byte {
	start, end := problem.Span.Start.Offset, problem.Span.End.Offset
	if problem.Code != diagnostic.TypeError && problem.Code != diagnostic.SyntaxError {
		return nil
	}
	if start < 0 || end <= start || end > len(source) {
		return nil
	}
	if problem.Code == diagnostic.SyntaxError &&
		(start < 2 || end == len(source) || string(source[start-2:start]) != "#{" || source[end] != '}') {
		return nil
	}
	expr := source[start:end]
	if !bytes.ContainsRune(expr, '.') {
		return nil
	}
	tokens, ok := lexer.LexFragment(expr, problem.Span.Start)
	if !ok {
		return nil
	}
	// Skip EOF and the closing parentheses of a call like puts(item.).
	// Do not remove a range operator, part of a literal or a dot after
	// an incomplete subexpression.
	i := len(tokens) - 2
	for i > 0 && (tokens[i].Lexeme == ")" || tokens[i].Kind == token.Newline || tokens[i].Kind == token.Comment) {
		i--
	}
	if i < 1 {
		return nil
	}
	dot, receiver := tokens[i], tokens[i-1]
	if dot.Lexeme != "." && dot.Lexeme != "&." ||
		receiver.Kind != token.Identifier && receiver.Lexeme != ")" && receiver.Lexeme != "]" {
		return nil
	}
	masked := bytes.Clone(source)
	for j := dot.Span.Start.Offset; j < dot.Span.End.Offset; j++ {
		masked[j] = ' '
	}
	return masked
}
