package languageservice

import (
	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/checker"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/resolver"
	"github.com/type-rb/type-rb-go/internal/types"
)

// The type of a nullable local can change at each use. Ask the checker for
// that occurrence instead of inferring flow from nearby assignments. A
// missing method after a dot only needs an identifier to parse. The checker
// records the receiver even when it rejects the unfinished member itself.
// This query has no source root, so it cannot load imports from the disk.
func checkedExpressionAt(source, mode string, at int, member bool) (types.Type, bool) {
	if member && completionRange(source, at).End == at {
		source = source[:at] + "member" + source[at:]
	}
	program, problems := parser.Parse([]byte(source))
	if len(problems) > 0 {
		return types.Type{}, false
	}
	resolution, _ := resolver.Resolve(program, resolver.Options{Mode: mode})
	checked, _ := checker.CheckWithOptions(program, resolution, checker.Options{InteractiveTopLevel: true, AllowUnusedImports: true})
	for expr, typ := range checked.Expressions {
		if member {
			access, ok := expr.(*ast.MemberExpression)
			if !ok || access.Span().End.Offset-len(access.Name) != at {
				continue
			}
			typ = checked.Expressions[access.Receiver]
		} else if id, ok := expr.(*ast.Identifier); !ok || id.Span().Start.Offset != at {
			continue
		}
		if base, ok := types.LiteralBase(typ); ok {
			typ = base
		}
		return typ, typ.Kind != "" && typ.Kind != types.Invalid && typ.Kind != types.Any
	}
	return types.Type{}, false
}
