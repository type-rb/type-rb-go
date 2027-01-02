package compilerservice

import (
	"slices"

	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/parser"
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
		masked := parser.MaskIncompleteMember(source, problem)
		if masked == nil {
			continue
		}
		trial := slices.Clone(units)
		trial[i].Source = masked
		project, _ := compiler.NewAnalyzer().AnalyzeCheckedProject(trial, options)
		return project
	}
	return compiler.CheckedProject{}
}
