// Package lexer provides the lossless lexical layer used by both the compiler
// and formatter. Comments and newlines are first-class tokens.
package lexer

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/token"
)

type Lexer struct {
	source []byte
	offset int
	line   int
	column int
	tokens []token.Token
	diags  []diagnostic.Diagnostic
	end    PrefixContext
}

// PrefixContext describes the position immediately after a partial source
// buffer. An open interpolation resumes code inside a string. Offsets are
// relative to the original UTF-8 source, including text before the string.
type PrefixContext struct {
	// ContinuesLiteral is set when the next line still belongs to a
	// lexical unit. A comment or a single-line regex ends at the newline.
	ContinuesLiteral bool
	Text             bool
	StringStart      int
	ExpressionStart  int
}

func ContextAtEnd(source []byte) PrefixContext {
	if !utf8.Valid(source) {
		return PrefixContext{Text: true}
	}
	l := &Lexer{source: source, line: 1, column: 1}
	l.run()
	if n := len(l.tokens); n >= 2 && l.tokens[n-2].Kind == token.Comment {
		l.end.Text = true
	}
	return l.end
}

func Lex(source []byte) ([]token.Token, []diagnostic.Diagnostic) {
	if !utf8.Valid(source) {
		span := invalidUTF8Span(source)
		position := span.Start
		return []token.Token{{Kind: token.EOF, Span: token.Span{Start: position, End: position}}}, []diagnostic.Diagnostic{{
			Code:     diagnostic.SyntaxError,
			Severity: diagnostic.Error,
			Message:  "source is not valid UTF-8",
			Span:     span,
		}}
	}
	l := &Lexer{source: source, line: 1, column: 1}
	l.run()
	return l.tokens, diagnostic.Normalize(l.diags, "", diagnostic.SyntaxError)
}

// LexFragment tokenizes code embedded in a larger token. Keep its EOF for
// nested parsers and locate every token in the original source file.
func LexFragment(source []byte, base token.Position) ([]token.Token, bool) {
	tokens, diagnostics := Lex(source)
	if len(diagnostics) != 0 {
		return nil, false
	}
	for i := range tokens {
		tokens[i].Span.Start = shiftEmbeddedPosition(tokens[i].Span.Start, base)
		tokens[i].Span.End = shiftEmbeddedPosition(tokens[i].Span.End, base)
	}
	return tokens, true
}

func shiftEmbeddedPosition(position, base token.Position) token.Position {
	result := position
	result.Offset += base.Offset
	result.Line += base.Line - 1
	if position.Line == 1 {
		result.Column += base.Column - 1
	}
	return result
}

func invalidUTF8Span(source []byte) token.Span {
	position := token.Position{Line: 1, Column: 1}
	for position.Offset < len(source) {
		r, width := utf8.DecodeRune(source[position.Offset:])
		if r == utf8.RuneError && width == 1 {
			end := position
			end.Offset++
			end.Column++
			return token.Span{Start: position, End: end}
		}
		position.Offset += width
		if r == '\n' {
			position.Line++
			position.Column = 1
		} else {
			position.Column++
		}
	}
	return token.Span{}
}

func (l *Lexer) run() {
	for l.offset < len(l.source) {
		start := l.position()
		b := l.source[l.offset]
		switch {
		case b == ' ' || b == '\t' || b == '\r':
			l.advance()
		case b == '\n':
			l.advance()
			l.emit(token.Newline, "\n", start)
		case b == '#':
			l.scanComment(start)
		case b == '<' && l.canStartJSX() && l.scanJSX(start):
			// scanJSX emitted the token.
		case b == '<' && l.offset+1 < len(l.source) && l.source[l.offset+1] == '<' && l.scanHeredoc(start):
			// scanHeredoc emitted the token.
		case b == '%' && l.scanPercentLiteral(start):
			// scanPercentLiteral emitted the token.
		case b == '/' && l.atExpressionStart():
			l.scanRegex(start)
		case b == '\'' || b == '"' || b == '`':
			l.scanString(start, b, nil)
		case isDigit(b):
			l.scanNumber(start)
		case isIdentifierStart(l.peekRune()):
			l.scanIdentifier(start)
		case isPunctuation(b):
			l.advance()
			l.emit(token.Punct, string(b), start)
		case isOperatorStart(b):
			l.scanOperator(start)
		case b >= utf8.RuneSelf:
			r := l.peekRune()
			l.advanceRune(r)
			l.emit(token.Punct, string(r), start)
			l.diags = append(l.diags, diagnostic.Diagnostic{
				Severity: diagnostic.Error,
				Message:  fmt.Sprintf("unsupported source character %q", r),
				Span:     token.Span{Start: start, End: l.position()},
			})
		default:
			l.advance()
			// Ruby has deliberately broad punctuation (globals, regexps, ternary
			// operators). Preserve unknown punctuation for a Native AST node; the
			// parser/checker decides whether it is valid for the selected mode.
			l.emit(token.Punct, string(b), start)
		}
	}
	pos := l.position()
	l.tokens = append(l.tokens, token.Token{Kind: token.EOF, Span: token.Span{Start: pos, End: pos}})
}

func (l *Lexer) canStartJSX() bool {
	if l.offset+1 >= len(l.source) {
		return false
	}
	next := l.source[l.offset+1]
	if next != '>' && next != '_' && !(next >= 'a' && next <= 'z') && !(next >= 'A' && next <= 'Z') {
		return false
	}
	for index := len(l.tokens) - 1; index >= 0; index-- {
		previous := l.tokens[index]
		if previous.Kind == token.Comment {
			continue
		}
		if previous.Kind == token.Newline {
			return true
		}
		switch previous.Lexeme {
		case "(", "[", "{", ",", ";", "=", ":=", "=>", "return", "when", "if", "&&", "||":
			return true
		}
		return false
	}
	return true
}

// scanJSX retains a complete JSX root as one lossless token. The parser then
// builds structured JSX AST nodes from that token; treating the root as a
// lexical unit also lets multiline JSX participate in ordinary expressions.
func (l *Lexer) scanJSX(start token.Position) bool {
	begin := l.offset
	stack := []string{}
	for l.offset < len(l.source) {
		if l.source[l.offset] != '<' {
			if l.source[l.offset] == '{' {
				l.scanJSXBraces()
				continue
			}
			l.advance()
			continue
		}
		closing := l.offset+1 < len(l.source) && l.source[l.offset+1] == '/'
		l.advance()
		if closing {
			l.advance()
		}
		nameBegin := l.offset
		for l.offset < len(l.source) && isJSXNameByte(l.source[l.offset]) {
			l.advance()
		}
		name := string(l.source[nameBegin:l.offset])
		fragment := name == ""
		if fragment && (l.offset >= len(l.source) || l.source[l.offset] != '>') {
			l.offset = begin
			l.line = start.Line
			l.column = start.Column
			return false
		}
		selfClosing := false
		quote := byte(0)
		for l.offset < len(l.source) {
			current := l.source[l.offset]
			if quote != 0 {
				if current == '\\' {
					l.advance()
					if l.offset < len(l.source) {
						l.advance()
					}
					continue
				}
				l.advance()
				if current == quote {
					quote = 0
				}
				continue
			}
			if current == '\'' || current == '"' {
				quote = current
				l.advance()
				continue
			}
			if current == '{' {
				l.scanJSXBraces()
				continue
			}
			if current == '>' {
				if l.offset > begin && l.source[l.offset-1] == '/' {
					selfClosing = true
				}
				l.advance()
				break
			}
			l.advance()
		}
		if closing {
			if len(stack) == 0 || stack[len(stack)-1] != name {
				l.diags = append(l.diags, diagnostic.Diagnostic{Severity: diagnostic.Error, Message: "mismatched JSX closing element", Span: token.Span{Start: start, End: l.position()}})
				l.emit(token.JSXLiteral, string(l.source[begin:l.offset]), start)
				return true
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				l.emit(token.JSXLiteral, string(l.source[begin:l.offset]), start)
				return true
			}
			continue
		}
		if !selfClosing {
			if fragment {
				stack = append(stack, "")
			} else {
				stack = append(stack, name)
			}
		} else if len(stack) == 0 {
			l.emit(token.JSXLiteral, string(l.source[begin:l.offset]), start)
			return true
		}
	}
	l.emit(token.JSXLiteral, string(l.source[begin:l.offset]), start)
	l.end.ContinuesLiteral = true
	l.diags = append(l.diags, diagnostic.Diagnostic{Severity: diagnostic.Error, Message: "unterminated JSX element", Span: token.Span{Start: start, End: l.position()}})
	return true
}

func (l *Lexer) scanJSXBraces() {
	depth := 0
	quote := byte(0)
	for l.offset < len(l.source) {
		current := l.source[l.offset]
		if quote != 0 {
			if current == '\\' {
				l.advance()
				if l.offset < len(l.source) {
					l.advance()
				}
				continue
			}
			l.advance()
			if current == quote {
				quote = 0
			}
			continue
		}
		if current == '\'' || current == '"' || current == '`' {
			quote = current
			l.advance()
			continue
		}
		if current == '{' {
			depth++
		} else if current == '}' {
			depth--
			l.advance()
			if depth == 0 {
				return
			}
			continue
		}
		l.advance()
	}
}

func isJSXNameByte(value byte) bool {
	return value == '_' || value == '-' || value == '.' || value == ':' || value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9'
}

func (l *Lexer) scanComment(start token.Position) {
	begin := l.offset
	for l.offset < len(l.source) && l.source[l.offset] != '\n' {
		l.advance()
	}
	l.emit(token.Comment, string(l.source[begin:l.offset]), start)
}

// InterpolationSpans returns the code regions of a double-quoted string,
// including a final expression still being typed. Positions belong to the
// original file. Nested strings are tokens in their enclosing expression.
func InterpolationSpans(item token.Token) []token.Span {
	if item.Kind != token.String || !strings.HasPrefix(item.Lexeme, "\"") || !strings.Contains(item.Lexeme, "#{") {
		return nil
	}
	l := &Lexer{source: []byte(item.Lexeme), line: 1, column: 1}
	var spans []token.Span
	l.scanString(l.position(), '"', func(start, end token.Position) {
		spans = append(spans, token.Span{
			Start: shiftEmbeddedPosition(start, item.Span.Start),
			End:   shiftEmbeddedPosition(end, item.Span.Start),
		})
	})
	return spans
}

func (l *Lexer) scanString(start token.Position, quote byte, expression func(token.Position, token.Position)) {
	begin := l.offset
	kind := token.String
	if quote == '`' {
		kind = token.NativeLiteral
	}
	l.advance()
	interpolationDepth := 0
	var expressionStart token.Position
	innerQuote := byte(0)
	for l.offset < len(l.source) {
		if l.source[l.offset] == '\\' {
			l.advance()
			if l.offset < len(l.source) {
				l.advance()
			}
			continue
		}
		if quote == '"' && l.offset+1 < len(l.source) && l.source[l.offset] == '#' && l.source[l.offset+1] == '{' && innerQuote == 0 {
			l.advance()
			l.advance()
			if interpolationDepth == 0 {
				expressionStart = l.position()
			}
			interpolationDepth++
			continue
		}
		if interpolationDepth > 0 {
			b := l.source[l.offset]
			if innerQuote != 0 {
				if b == innerQuote {
					innerQuote = 0
				}
				l.advance()
				continue
			}
			if b == '\'' || b == '"' {
				innerQuote = b
				l.advance()
				continue
			}
			if b == '{' {
				interpolationDepth++
			} else if b == '}' {
				interpolationDepth--
				if interpolationDepth == 0 {
					if expression != nil {
						expression(expressionStart, l.position())
					}
					expressionStart = token.Position{}
				}
			}
			l.advance()
			continue
		}
		if l.source[l.offset] == quote {
			l.advance()
			l.emit(kind, string(l.source[begin:l.offset]), start)
			return
		}
		l.advance()
	}
	if interpolationDepth != 0 && expression != nil {
		expression(expressionStart, l.position())
	}
	l.end = PrefixContext{ContinuesLiteral: true, Text: interpolationDepth == 0 || innerQuote != 0, StringStart: begin, ExpressionStart: expressionStart.Offset}
	l.emit(kind, string(l.source[begin:l.offset]), start)
	l.diags = append(l.diags, diagnostic.Diagnostic{
		Severity: diagnostic.Error,
		Message:  "unterminated string literal",
		Span:     token.Span{Start: start, End: l.position()},
	})
}

// scanHeredoc recognizes the common Ruby forms <<SQL, <<~SQL, <<-'SQL' and
// returns false when the operator is not followed by a delimiter.
func (l *Lexer) scanHeredoc(start token.Position) bool {
	if l.offset+2 >= len(l.source) || l.source[l.offset+2] == ' ' || l.source[l.offset+2] == '\t' {
		return false
	}
	// Keep compact shifts such as n<<amount and 1<<2 as operators.
	// A command can still take a separated argument, e.g. puts <<~SQL.
	if !l.atExpressionStart() {
		prev := l.tokens[len(l.tokens)-1]
		if prev.Kind != token.Identifier || prev.Span.End.Offset == l.offset {
			return false
		}
	}
	headerEnd := len(l.source)
	if end := bytes.IndexByte(l.source[l.offset:], '\n'); end >= 0 {
		headerEnd = l.offset + end
	}
	header := string(l.source[l.offset:headerEnd])
	rest := strings.TrimSpace(strings.TrimPrefix(header, "<<"))
	rest = strings.TrimPrefix(rest, "~")
	rest = strings.TrimPrefix(rest, "-")
	if rest == "" {
		return false
	}
	marker := rest
	if (marker[0] == '\'' || marker[0] == '"' || marker[0] == '`') && len(marker) >= 2 {
		q := marker[0]
		if i := strings.IndexByte(marker[1:], q); i >= 0 {
			marker = marker[1 : i+1]
		}
	} else {
		if isDigit(marker[0]) {
			return false
		}
		for i, r := range marker {
			if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') {
				marker = marker[:i]
				break
			}
		}
	}
	if marker == "" {
		return false
	}
	begin := l.offset
	for l.offset <= headerEnd && l.offset < len(l.source) {
		l.advance()
	}
	for l.offset < len(l.source) {
		endRel := bytes.IndexByte(l.source[l.offset:], '\n')
		lineEnd := len(l.source)
		if endRel >= 0 {
			lineEnd = l.offset + endRel
		}
		line := strings.TrimSpace(string(l.source[l.offset:lineEnd]))
		for l.offset < lineEnd {
			l.advance()
		}
		if line == marker {
			l.emit(token.NativeLiteral, string(l.source[begin:l.offset]), start)
			return true
		}
		if l.offset < len(l.source) {
			l.advance()
		}
	}
	l.emit(token.NativeLiteral, string(l.source[begin:l.offset]), start)
	l.end.Text = true
	l.end.ContinuesLiteral = true
	l.diags = append(l.diags, diagnostic.Diagnostic{Severity: diagnostic.Error, Message: "unterminated heredoc", Span: token.Span{Start: start, End: l.position()}})
	return true
}

func (l *Lexer) scanPercentLiteral(start token.Position) bool {
	if l.offset+1 >= len(l.source) {
		return false
	}
	openerOffset := 2
	kind := l.source[l.offset+1]
	if !strings.ContainsRune("qQwWiIrxs", rune(kind)) {
		if !strings.ContainsRune("([{<", rune(kind)) {
			return false
		}
		openerOffset = 1
	}
	if l.offset+openerOffset >= len(l.source) {
		return false
	}
	// A percent sign immediately following an operand is a remainder,
	// including in n%q and n%(q+1). Preserve separated command arguments
	// such as puts %q{hello}, but do not consume the next word or line.
	if !l.atExpressionStart() {
		prev := l.tokens[len(l.tokens)-1]
		switch prev.Kind {
		case token.Number, token.String, token.NativeLiteral:
			return false
		case token.Identifier:
			first, _ := utf8.DecodeRune(l.source[l.offset+openerOffset:])
			if prev.Span.End.Offset == l.offset || isIdentifierPart(first) || unicode.IsSpace(first) || strings.ContainsRune(")]},;", first) {
				return false
			}
		case token.Punct:
			if prev.Lexeme == ")" || prev.Lexeme == "]" || prev.Lexeme == "}" {
				return false
			}
		}
	}
	opener := l.source[l.offset+openerOffset]
	closer := opener
	switch opener {
	case '(':
		closer = ')'
	case '[':
		closer = ']'
	case '{':
		closer = '}'
	case '<':
		closer = '>'
	}
	begin := l.offset
	for range openerOffset + 1 {
		l.advance()
	}
	depth := 1
	for l.offset < len(l.source) {
		b := l.source[l.offset]
		if b == '\\' {
			l.advance()
			if l.offset < len(l.source) {
				l.advance()
			}
			continue
		}
		if opener != closer && b == opener {
			depth++
		} else if b == closer {
			depth--
			l.advance()
			if depth == 0 {
				l.emit(token.NativeLiteral, string(l.source[begin:l.offset]), start)
				return true
			}
			continue
		}
		l.advance()
	}
	// The opener has already consumed input. Preserve it as one unfinished
	// literal so partial formatting never reindents its contents.
	l.emit(token.NativeLiteral, string(l.source[begin:l.offset]), start)
	l.end.Text = true
	l.end.ContinuesLiteral = true
	l.diags = append(l.diags, diagnostic.Diagnostic{Severity: diagnostic.Error, Message: "unterminated percent literal", Span: token.Span{Start: start, End: l.position()}})
	return true
}

func (l *Lexer) atExpressionStart() bool {
	for i := len(l.tokens) - 1; i >= 0; i-- {
		previous := l.tokens[i]
		if previous.Kind == token.Newline {
			return true
		}
		if previous.Kind == token.Comment {
			continue
		}
		switch previous.Lexeme {
		case "(", "[", "{", ",", ";", ":", "=", ":=", "=>", "return", "when", "if", "unless", "&&", "||", "!", "~":
			return true
		}
		return false
	}
	return true
}

func (l *Lexer) scanRegex(start token.Position) {
	begin := l.offset
	l.advance() // leading slash
	inClass := false
	for l.offset < len(l.source) {
		b := l.source[l.offset]
		if b == '\\' {
			l.advance()
			if l.offset < len(l.source) {
				l.advance()
			}
			continue
		}
		if b == '[' {
			inClass = true
		} else if b == ']' {
			inClass = false
		} else if b == '/' && !inClass {
			l.advance()
			for l.offset < len(l.source) && strings.ContainsRune("imxonesu", rune(l.source[l.offset])) {
				l.advance()
			}
			l.emit(token.NativeLiteral, string(l.source[begin:l.offset]), start)
			return
		}
		if b == '\n' {
			break
		}
		l.advance()
	}
	l.emit(token.NativeLiteral, string(l.source[begin:l.offset]), start)
	if l.offset == len(l.source) && l.source[l.offset-1] != '\n' {
		l.end.Text = true
	}
	l.diags = append(l.diags, diagnostic.Diagnostic{Severity: diagnostic.Error, Message: "unterminated regular expression", Span: token.Span{Start: start, End: l.position()}})
}

func (l *Lexer) scanNumber(start token.Position) {
	begin := l.offset
	for l.offset < len(l.source) && (isDigit(l.source[l.offset]) || l.source[l.offset] == '_') {
		l.advance()
	}
	if l.offset < len(l.source)-1 && l.source[l.offset] == '.' && isDigit(l.source[l.offset+1]) {
		l.advance()
		for l.offset < len(l.source) && (isDigit(l.source[l.offset]) || l.source[l.offset] == '_') {
			l.advance()
		}
	}
	l.emit(token.Number, string(l.source[begin:l.offset]), start)
}

func (l *Lexer) scanIdentifier(start token.Position) {
	begin := l.offset
	first := l.peekRune()
	for l.offset < len(l.source) {
		r := l.peekRune()
		if !isIdentifierPart(r) {
			break
		}
		l.advanceRune(r)
	}
	// Ruby predicate/bang method names are kept in one token.
	if l.offset < len(l.source) && (l.source[l.offset] == '?' || l.source[l.offset] == '!') && !unicode.IsUpper(first) {
		l.advance()
	}
	l.emit(token.Identifier, string(l.source[begin:l.offset]), start)
}

func (l *Lexer) scanOperator(start token.Position) {
	begin := l.offset
	operators := []string{"<=>", "...", "**=", "&&=", "||=", "&.", "::", ":=", "->", "..", "==", "!=", "<=", ">=", "=>", "=~", "!~", "&&", "||", "**", "<<", ">>", "+=", "-=", "*=", "/=", "%="}
	for _, op := range operators {
		if bytes.HasPrefix(l.source[l.offset:], []byte(op)) {
			for range len(op) {
				l.advance()
			}
			l.emit(token.Operator, string(l.source[begin:l.offset]), start)
			return
		}
	}
	l.advance()
	l.emit(token.Operator, string(l.source[begin:l.offset]), start)
}

func (l *Lexer) emit(kind token.Kind, lexeme string, start token.Position) {
	l.tokens = append(l.tokens, token.Token{Kind: kind, Lexeme: lexeme, Span: token.Span{Start: start, End: l.position()}})
}

func (l *Lexer) position() token.Position {
	return token.Position{Offset: l.offset, Line: l.line, Column: l.column}
}

func (l *Lexer) advance() {
	if l.offset >= len(l.source) {
		return
	}
	if l.source[l.offset] == '\n' {
		l.line++
		l.column = 1
	} else if utf8.RuneStart(l.source[l.offset]) {
		l.column++
	}
	l.offset++
}

func (l *Lexer) advanceRune(r rune) {
	width := utf8.RuneLen(r)
	if width < 1 {
		width = 1
	}
	l.offset += width
	l.column++
}

func (l *Lexer) peekRune() rune {
	r, _ := utf8.DecodeRune(l.source[l.offset:])
	return r
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
func isIdentifierStart(r rune) bool {
	return r == '_' || r == '@' || unicode.IsLetter(r)
}
func isIdentifierPart(r rune) bool {
	return r == '_' || r == '@' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
func isPunctuation(b byte) bool {
	return b == '(' || b == ')' || b == '[' || b == ']' || b == '{' || b == '}' || b == ',' || b == ';'
}
func isOperatorStart(b byte) bool {
	return b == ':' || b == '=' || b == '+' || b == '-' || b == '*' || b == '/' || b == '%' || b == '<' || b == '>' || b == '!' || b == '&' || b == '|' || b == '.' || b == '^' || b == '~'
}
