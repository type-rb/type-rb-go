package compilerservice

import (
	"bytes"
	"slices"

	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/token"
)

// Check a single unfinished member access in isolation. Keep the original
// diagnostics and edits. Use only the new locations for read-only navigation.
func memberNavigation(units []compiler.SourceUnit, options compiler.Options, problems []diagnostic.Diagnostic) compiler.CheckedProject {
	indices := make(map[string]int, len(units))
	for i, unit := range units {
		if !unit.CompilerOwned && !unit.Official && !unit.ExternalPackage {
			indices[cleanPath(unit.Filename)] = i
		}
	}
	for _, problem := range problems {
		if problem.Code != diagnostic.SyntaxError && problem.Code != diagnostic.TypeError {
			continue
		}
		i, ok := indices[cleanPath(problem.Path)]
		if !ok {
			continue
		}
		source := units[i].Source
		if problem.Code == diagnostic.SyntaxError {
			// An unclosed call can consume all remaining block terminators.
			if problem.Span.Start.Offset == len(source) {
				return compiler.CheckIncompleteCall(units, options, units[i])
			}
			// The only other parse failure we handle is a single incomplete
			// interpolation, where the error spans the expression inside #{}.
			if len(problems) != 1 {
				continue
			}
		}
		dot, ok := unfinishedMemberDot(source, problem)
		if !ok {
			continue
		}
		trial := slices.Clone(units)
		trial[i].Source = bytes.Clone(source)
		for j := dot.Start.Offset; j < dot.End.Offset; j++ {
			trial[i].Source[j] = ' '
		}
		project, _ := compiler.NewAnalyzer().AnalyzeCheckedProject(trial, options)
		return project
	}
	return compiler.CheckedProject{}
}

func unfinishedMemberDot(source []byte, problem diagnostic.Diagnostic) (token.Span, bool) {
	start, end := problem.Span.Start.Offset, problem.Span.End.Offset
	if start < 0 || end <= start || end > len(source) {
		return token.Span{}, false
	}
	if problem.Code == diagnostic.SyntaxError &&
		(start < 2 || end == len(source) || string(source[start-2:start]) != "#{" || source[end] != '}') {
		return token.Span{}, false
	}
	expr := source[start:end]
	if !bytes.ContainsRune(expr, '.') {
		return token.Span{}, false
	}
	tokens, ok := lexer.LexFragment(expr, problem.Span.Start)
	if !ok {
		return token.Span{}, false
	}
	// Skip EOF and the closing parentheses of a call like puts(item.).
	// Do not remove a range operator, part of a literal or a dot after
	// an incomplete subexpression.
	i := len(tokens) - 2
	for i > 0 && (tokens[i].Lexeme == ")" || tokens[i].Kind == token.Newline || tokens[i].Kind == token.Comment) {
		i--
	}
	if i < 1 {
		return token.Span{}, false
	}
	dot, receiver := tokens[i], tokens[i-1]
	if dot.Lexeme != "." && dot.Lexeme != "&." ||
		receiver.Kind != token.Identifier && receiver.Lexeme != ")" && receiver.Lexeme != "]" {
		return token.Span{}, false
	}
	return dot.Span, true
}
