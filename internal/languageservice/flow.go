package languageservice

import (
	"slices"
	"strings"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/checker"
	"github.com/type-rb/type-rb-go/internal/identity"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/resolver"
	"github.com/type-rb/type-rb-go/internal/types"
)

// Import aliases are local to the file. Match by declaration, including
// the owning module, so a same-named local record keeps its own members.
type typeSpellings map[identity.Declaration]string

func localTypeNames(resolution resolver.Result) typeSpellings {
	var names typeSpellings
	for local, binding := range resolution.Symbols {
		d := binding.DeclarationIdentity()
		if (!d.Kind.IsType() && d.Kind != identity.Module) || d.Name == local {
			continue
		}
		if names == nil {
			names = make(typeSpellings)
		}
		if _, duplicate := names[d]; duplicate {
			names[d] = ""
		} else {
			names[d] = local
		}
	}
	return names
}

func (names typeSpellings) local(t types.Type) types.Type {
	if len(names) == 0 {
		return t
	}
	if t.Kind == types.Named && !t.TypeParameter {
		d := t.Declaration
		if name := names[d]; name != "" {
			t.Name = name
		} else if root, tail, ok := strings.Cut(d.Name, "::"); ok {
			if name := names[identity.Declaration{Module: d.Module, Name: root, Kind: identity.Module}]; name != "" {
				t.Name = name + "::" + tail
			}
		}
	}
	// The checked type arguments can be shared with the defining module.
	t.Args = slices.Clone(t.Args)
	for i, arg := range t.Args {
		t.Args[i] = names.local(arg)
	}
	return t
}

// An isolated draft check can leave the element of an imported array
// unresolved. Let lexical inference try the current import in that case.
// Explicitly heterogeneous containers still have usable collection types.
func incompleteBindingType(typ types.Type) bool {
	return typ.Kind == "" || typ.Kind == types.Invalid || slices.ContainsFunc(typ.Args, incompleteBindingType)
}

// Keep the declaration's inferred type at the byte offset where its
// statement starts. In particular, the first operand of a conditional
// or comparison is not a reliable approximation of its result.
func (names typeSpellings) variableTypes(checked checker.Result) map[int]types.Type {
	result := make(map[int]types.Type, len(checked.Variables))
	for variable, typ := range checked.Variables {
		if typ.Kind == types.Any || incompleteBindingType(typ) {
			continue
		}
		if base, ok := types.LiteralBase(typ); ok {
			typ = base
		}
		result[variable.Span().Start.Offset] = names.local(typ)
	}
	return result
}

// An unfinished call can prevent parsing the file around the cursor.
// Keep complete preceding statements and close only the pending blocks
// in this query. No declarations after the cursor enter lexical scope.
func variablePrefix(source string, cursor int, literals map[int]bool) *ast.Program {
	if cursor < 0 || cursor > len(source) {
		return nil
	}
	end := strings.LastIndexByte(source[:cursor], '\n')
	if end < 0 || !strings.Contains(source[:end], ":=") {
		return nil
	}
	prefix := source[:end]
	tokens, _ := lexer.Lex([]byte(prefix))
	classifyLiteralNames(tokens, literals)
	scopes := lexicalScopeRanges(tokens)
	suffix := strings.Builder{}
	for _, scope := range scopes[1:] {
		if !scope.Closed {
			suffix.WriteString("\nend")
		}
	}
	program, problems := parser.Parse([]byte(prefix + suffix.String()))
	if len(problems) != 0 {
		return nil
	}
	return program
}

func checkEditorProgram(program *ast.Program, mode string) checker.Result {
	resolution, _ := resolver.Resolve(program, resolver.Options{Mode: mode})
	checked, _ := checker.CheckWithOptions(program, resolution, checker.Options{InteractiveTopLevel: true, AllowUnusedImports: true})
	return checked
}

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
	checked := checkEditorProgram(program, mode)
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
