package compilerservice

import (
	"bytes"
	"slices"

	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/token"
)

// A trailing dot in "#{item.}" prevents the enclosing string from parsing.
// Check the receiver once, preserving byte positions. Only use this result
// for read-only navigation. The live analyzer, diagnostics and edits must
// continue to see the original program.
func interpolationNavigation(units []compiler.SourceUnit, options compiler.Options, problems []diagnostic.Diagnostic) compiler.CheckedProject {
	if len(problems) != 1 || problems[0].Code != diagnostic.SyntaxError {
		return compiler.CheckedProject{}
	}
	problem := problems[0]
	start, end := problem.Span.Start.Offset, problem.Span.End.Offset
	for i, unit := range units {
		if unit.CompilerOwned || unit.Official || unit.ExternalPackage || cleanPath(unit.Filename) != cleanPath(problem.Path) {
			continue
		}
		source := unit.Source
		if start < 2 || end <= start || end >= len(source) || string(source[start-2:start]) != "#{" || source[end] != '}' {
			break
		}
		tokens, ok := lexer.LexFragment(source[start:end], problem.Span.Start)
		if !ok || len(tokens) < 3 {
			break
		}
		// The final token is EOF. Do not remove a range operator, part
		// of a literal, or the dot after an incomplete subexpression.
		dot, receiver := tokens[len(tokens)-2], tokens[len(tokens)-3]
		if dot.Lexeme != "." && dot.Lexeme != "&." ||
			receiver.Kind != token.Identifier && receiver.Lexeme != ")" && receiver.Lexeme != "]" {
			break
		}
		trial := slices.Clone(units)
		trial[i].Source = bytes.Clone(source)
		for j := dot.Span.Start.Offset; j < dot.Span.End.Offset; j++ {
			trial[i].Source[j] = ' '
		}
		project, _ := compiler.NewAnalyzer().AnalyzeCheckedProject(trial, options)
		return project
	}
	return compiler.CheckedProject{}
}
