package compilerservice

import (
	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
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
		// An unclosed call can consume all remaining block terminators.
		// Other syntax errors must identify a single broken interpolation.
		if problem.Code == diagnostic.SyntaxError && problem.Span.Start.Offset != len(units[i].Source) && len(problems) != 1 {
			continue
		}
		if project := compiler.CheckIncompleteMember(units, options, units[i], problem); len(project.Modules) > 0 {
			return project
		}
	}
	return compiler.CheckedProject{}
}
