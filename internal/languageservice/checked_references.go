package languageservice

import (
	"sort"
	"strings"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/checker"
	"github.com/type-rb/type-rb-go/internal/identity"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/token"
	"github.com/type-rb/type-rb-go/internal/types"
)

// CheckedFile pairs the authored text with the result for the same snapshot.
// The editor index retains locations, not ASTs or checker maps.
type CheckedFile struct {
	Path, Source string
	Result       checker.Result
}

type checkedSource struct {
	path, text string
	names      map[int]checkedOccurrence
	starts     []int
	variables  map[int]types.Type
	typeUses   []typeUse
	hints      []TypeHint
}

type checkedOccurrence struct {
	name   string
	target *DefinitionLocation
}

// A dispatch distinguishes class and instance members, including inherited
// methods. A function uses its own declaration with no member name.
type checkedTarget struct {
	call      identity.Dispatch
	parameter string
}

// A draft may contain two declarations of the same member. Preserve
// ambiguity across subsequent visits, including a third declaration.
func indexUniqueDefinition[K comparable](definitions map[K]*DefinitionLocation, key K, target *DefinitionLocation) {
	if prior, ok := definitions[key]; ok && (prior == nil || target == nil || *prior != *target) {
		target = nil
	}
	definitions[key] = target
}

// IndexCheckedSources binds source positions in two passes so references
// across modules are independent of file order.
func IndexCheckedSources(contexts map[string]Context, files map[string]CheckedFile) {
	definitions := map[checkedTarget]*DefinitionLocation{}
	typeDefinitions := map[identity.Declaration]*DefinitionLocation{}
	parents := map[identity.Declaration]identity.Declaration{}
	for module, file := range files {
		context := contexts[module]
		source := &checkedSource{path: file.Path, text: file.Source, names: map[int]checkedOccurrence{}}
		context.checked = source
		contexts[module] = context
		checked := file.Result
		declare := func(symbol identity.Dispatch, name string, span token.Span) {
			indexUniqueDefinition(definitions, checkedTarget{call: symbol}, source.declare(checked.Program.Tokens, name, span, false))
		}
		method := func(node *ast.MethodStatement, dispatch identity.Dispatch) {
			declare(dispatch, node.Name, node.Span())
			for _, param := range node.Parameters {
				indexUniqueDefinition(definitions, checkedTarget{dispatch, param.Name}, source.declare(checked.Program.Tokens, param.Name, param.Span(), true))
			}
		}
		for statement, declaration := range checked.Declarations {
			if declaration.Kind.IsType() {
				indexUniqueDefinition(typeDefinitions, declaration, sourceDefinition(file.Path, declaration.LeafName(), statement.Span()))
			}
			switch node := statement.(type) {
			case *ast.MethodStatement:
				method(node, identity.Dispatch{Owner: declaration})
			case *ast.ClassStatement:
				if parent := checked.ExpressionDeclarations[node.Superclass]; parent.Kind == identity.Class {
					parents[declaration] = parent
				}
				for _, element := range node.Body {
					if field, ok := element.(*ast.FieldStatement); ok {
						// Keep the field spelling separate from method dispatch.
						declare(identity.Dispatch{Owner: declaration, Name: field.Name}, field.Name, field.Span())
					}
				}
			case *ast.EnumStatement:
				for _, element := range node.Body {
					variant, ok := element.(*ast.EnumMemberStatement)
					if !ok {
						continue
					}
					dispatch := identity.Dispatch{Owner: declaration, Name: variant.Name, Class: true}
					declare(dispatch, variant.Name, variant.Span())
					for _, param := range variant.Parameters {
						if param.NamedOnly {
							indexUniqueDefinition(definitions, checkedTarget{dispatch, param.Name}, source.declare(checked.Program.Tokens, param.Name, param.Span(), true))
						}
					}
				}
			case *ast.RecordStatement:
				for _, element := range node.Body {
					if field, ok := element.(*ast.RecordFieldStatement); ok {
						declare(identity.Dispatch{Owner: declaration, Name: field.Name}, field.Name, field.Span())
					}
				}
			case *ast.VariableStatement:
				declare(identity.Dispatch{Owner: declaration}, node.Name, node.Span())
			}
		}
		for node, dispatch := range checked.MethodDispatches {
			method(node, dispatch)
		}
	}
	for module, file := range files {
		source := contexts[module].checked
		checked := file.Result
		// In a pattern such as text: text the first identifier names a
		// payload field. The second declares a local scoped to this arm.
		for expr, pattern := range checked.CasePatterns {
			if pattern.Variant.Declaration.Empty() {
				continue
			}
			dispatch := identity.Dispatch{Owner: pattern.Variant.Declaration, Name: pattern.Variant.Name, Class: true}
			source.addExpression(expr, definitions[checkedTarget{call: dispatch}])
			for _, binding := range pattern.Bindings {
				if binding.LabelSpan.End.Offset > 0 {
					label := binding.Field.Name
					source.add(binding.LabelSpan.Start.Offset, label, definitions[checkedTarget{dispatch, label}])
				}
			}
		}
		for identifier, span := range checked.BindingSpans {
			target := source.declare(checked.Program.Tokens, identifier.Name, span, true)
			source.add(identifier.Span().Start.Offset, identifier.Name, target)
		}
		// A call's callee may resolve directly to a declaration without a
		// separate value expression in the checked program.
		for expr, dispatch := range checked.ExpressionDispatches {
			if member, ok := expr.(*ast.MemberExpression); ok && checked.ClassFieldAccesses[member] {
				dispatch.Name = "@" + member.Name
			}
			source.addExpression(expr, definitions[checkedTarget{call: dispatch}])
		}
		for expr, declaration := range checked.ExpressionDeclarations {
			if member, ok := expr.(*ast.MemberExpression); ok && member.Namespace && declaration.Kind == identity.Enum {
				source.addExpression(member, definitions[checkedTarget{call: identity.Dispatch{Owner: declaration, Name: member.Name, Class: true}}])
			} else if declaration.Kind == identity.Function || declaration.Kind == identity.Value {
				source.addExpression(expr, definitions[checkedTarget{call: identity.Dispatch{Owner: declaration}}])
			}
		}
		for expr := range checked.Expressions {
			switch node := expr.(type) {
			case *ast.MemberExpression:
				// The final token belongs to the member, even for an arbitrary
				// checked receiver such as entries[0] or build().
				receiver := checked.Expressions[node.Receiver].Declaration
				if receiver.Kind == identity.Class && checked.ClassFieldAccesses[node] {
					// Local field reads have no dispatch. Follow the checked
					// superclass links, bounded even for a cyclic draft.
					for i := 0; i <= len(parents) && !receiver.Empty(); i++ {
						key := checkedTarget{call: identity.Dispatch{Owner: receiver, Name: "@" + node.Name}}
						if field := definitions[key]; field != nil {
							source.addExpression(node, field)
							break
						}
						receiver = parents[receiver]
					}
				} else if receiver.Kind == identity.Record || receiver.Kind == identity.Class {
					member := identity.Dispatch{Owner: receiver, Name: node.Name}
					source.addExpression(node, definitions[checkedTarget{call: member}])
				}
			case *ast.CallExpression:
				call := checkedDispatch(checked, node.Callee)
				for _, arg := range node.Arguments {
					if arg.Name == "" || arg.NameSpan.End.Offset == 0 {
						continue
					}
					key := checkedTarget{call: call, parameter: arg.Name}
					if record, ok := checked.RecordConstructions[node]; ok {
						key = checkedTarget{call: identity.Dispatch{Owner: record.Declaration, Name: arg.Name}}
					} else if variant, ok := checked.EnumConstructors[node]; ok {
						key.call = identity.Dispatch{Owner: variant.Declaration, Name: variant.Name, Class: true}
					} else if class, ok := checked.ClassConstructions[node]; ok {
						key.call = identity.Dispatch{Owner: class.ResolvedType.Declaration, Name: "initialize"}
					}
					source.add(arg.NameSpan.Start.Offset, arg.Name, definitions[key])
				}
			}
		}
		sort.Ints(source.starts)
		source.indexTypes(checked, typeDefinitions)
	}
}

func (s *checkedSource) addExpression(expr ast.Expression, target *DefinitionLocation) {
	switch node := expr.(type) {
	case *ast.Identifier:
		s.add(node.Span().Start.Offset, node.Name, target)
	case *ast.MemberExpression:
		s.add(node.NameSpan.Start.Offset, node.Name, target)
	}
}

func checkedDispatch(checked checker.Result, expr ast.Expression) identity.Dispatch {
	if dispatch := checked.ExpressionDispatches[expr]; !dispatch.Empty() {
		return dispatch
	}
	// Direct construction binds its labels to initialize. ClassConstructions
	// holds the resolved target for aliases rather than ordinary Class.new.
	if member, ok := expr.(*ast.MemberExpression); ok && member.Name == "new" {
		if owner := checked.Expressions[member.Receiver].Declaration; owner.Kind == identity.Class {
			return identity.Dispatch{Owner: owner, Name: "initialize"}
		}
	}
	return identity.Dispatch{Owner: checked.ExpressionDeclarations[expr]}
}

// A declaration span may include modifiers or a complete block parameter
// list. Select the exact name token before assigning a lexical identity.
func (s *checkedSource) declare(tokens []token.Token, name string, span token.Span, lexical bool) *DefinitionLocation {
	t, ok := declarationToken(tokens, name, span)
	if !ok {
		return nil
	}
	start := t.Span.Start.Offset
	if existing, ok := s.names[start]; ok {
		return existing.target
	}
	if lexical {
		span = t.Span
	}
	target := sourceDefinition(s.path, strings.TrimPrefix(name, "@"), span)
	s.add(start, name, target)
	return target
}

func declarationToken(tokens []token.Token, name string, span token.Span) (token.Token, bool) {
	i := sort.Search(len(tokens), func(i int) bool { return tokens[i].Span.Start.Offset >= span.Start.Offset })
	// A checked block or local can be inside an interpolation. Lex only its
	// declaration span, excluding literal text and neighboring expressions
	// that might use the same name.
	if i > 0 && tokens[i-1].Kind == token.String {
		outer := tokens[i-1]
		start := span.Start.Offset - outer.Span.Start.Offset
		end := span.End.Offset - outer.Span.Start.Offset
		if start > 0 && start < end && end < len(outer.Lexeme) {
			inner, ok := lexer.LexFragment([]byte(outer.Lexeme[start:end]), span.Start)
			if !ok {
				return token.Token{}, false
			}
			tokens, i = inner, 0
		}
	}
	for ; i < len(tokens) && tokens[i].Span.End.Offset <= span.End.Offset; i++ {
		t := tokens[i]
		if t.Kind == token.Identifier && t.Lexeme == name {
			return t, true
		}
	}
	return token.Token{}, false
}

func (s *checkedSource) add(start int, name string, target *DefinitionLocation) {
	if target == nil || !sameDefinitionName(name, target.Name) || name == "_" || start < 0 || start+len(name) > len(s.text) || s.text[start:start+len(name)] != name {
		return
	}
	if _, ok := s.names[start]; ok {
		return
	}
	s.starts = append(s.starts, start)
	s.names[start] = checkedOccurrence{name: name, target: target}
}

func (s *checkedSource) matches(path, source string) bool {
	return s != nil && s.path == path && s.text == source
}

func checkedAt(request SemanticRequest) (*DefinitionLocation, OffsetRange, bool) {
	s := request.Context.checked
	if !s.matches(request.Path, request.Source) {
		return nil, OffsetRange{}, false
	}
	index := sort.Search(len(s.starts), func(i int) bool { return s.starts[i] > request.Cursor }) - 1
	if index < 0 {
		return nil, OffsetRange{}, false
	}
	start := s.starts[index]
	use := s.names[start]
	end := start + len(use.name)
	if request.Cursor > end {
		return nil, OffsetRange{}, false
	}
	return use.target, use.rangeAt(start), true
}

func (use checkedOccurrence) rangeAt(start int) OffsetRange {
	end := start + len(use.name)
	if strings.HasPrefix(use.name, "@") {
		start++
	}
	return OffsetRange{Start: start, End: end}
}
