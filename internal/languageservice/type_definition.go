package languageservice

import (
	"sort"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/checker"
	"github.com/type-rb/type-rb-go/internal/identity"
	"github.com/type-rb/type-rb-go/internal/token"
)

// A type use has a different destination from an ordinary reference. Keep it
// out of the reference index so renaming a type never rewrites its values.
type typeUse struct {
	origin OffsetRange
	target *DefinitionLocation
}

// TypeDefinition follows a checked value to its source type. A spelling from
// a stale buffer, an ambiguous union or a built-in has no project target.
func TypeDefinition(request SemanticRequest) (DefinitionInfo, bool) {
	s := request.Context.checked
	if !s.matches(request.Path, request.Source) || len(s.typeUses) == 0 || request.Cursor < 0 || request.Cursor > len(request.Source) {
		return DefinitionInfo{}, false
	}
	use, ok := s.typeUseAt(request.Cursor)
	if !ok {
		use, ok = s.unfinishedReceiver(request)
		if !ok {
			return DefinitionInfo{}, false
		}
	}
	info := definitionInfo(use.target)
	if s.text[use.origin.Start] == '@' {
		use.origin.Start++
	}
	info.Origin = &use.origin
	return info, true
}

func (s *checkedSource) typeUseAt(cursor int) (typeUse, bool) {
	i := sort.Search(len(s.typeUses), func(i int) bool {
		return s.typeUses[i].origin.Start > cursor
	}) - 1
	if i < 0 || cursor > s.typeUses[i].origin.End {
		return typeUse{}, false
	}
	return s.typeUses[i], true
}

// A trailing dot can leave a block with no checked body. Follow only a
// bare local receiver to its checked declaration in the current file.
// Preserve the use as the origin of the navigation link.
func (s *checkedSource) unfinishedReceiver(request SemanticRequest) (typeUse, bool) {
	program, _, literals := parseEditorSource(request.Source)
	request.Context.literalNames = literals
	tokens, item, projected, ok := definitionTokenAt(request, program.Tokens)
	if !ok || item.Kind != token.Identifier {
		return typeUse{}, false
	}
	if marker, _ := memberReceiver(projected, item.Span.Start.Offset); marker != "" {
		return typeUse{}, false
	}
	i := sort.Search(len(tokens), func(i int) bool { return tokens[i].Span.Start.Offset >= item.Span.End.Offset })
	tail := tokens[i:]
	if len(tail) > 0 && (tail[0].Kind == token.Comment || tail[0].Kind == token.Newline) &&
		insideCompletionGroup(completionTokens(tokens[:i])) {
		tail = completionTokens(tail)
	}
	if len(tail) == 0 || (tail[0].Lexeme != "." && tail[0].Lexeme != "&.") ||
		len(tail) > 1 && tail[1].Kind == token.Identifier {
		return typeUse{}, false
	}
	local, ok := lexicalDeclaration(tokens, item)
	if !ok {
		return typeUse{}, false
	}
	use, ok := s.typeUseAt(local.Span.Start.Offset)
	if !ok || use.origin != tokenOffsetRange(local.Span) {
		return typeUse{}, false
	}
	use.origin = tokenOffsetRange(item.Span)
	return use, true
}

// The builder lives for one file. Store only exact locations in the
// snapshot so a query cannot keep the checker or its syntax tree alive.
type typeUseIndex struct {
	text        string
	checked     *checker.Result
	definitions map[identity.Declaration]*DefinitionLocation
	uses        map[int]typeUse
	hints       []TypeHint
	spellings   typeSpellings
}

func (s *checkedSource) indexTypes(checked checker.Result, definitions map[identity.Declaration]*DefinitionLocation) {
	x := typeUseIndex{text: s.text, checked: &checked, definitions: definitions, uses: map[int]typeUse{}, spellings: localTypeNames(checked.Resolution)}
	s.variables = x.spellings.variableTypes(checked)
	if len(definitions) > 0 {
		x.declarations()
	}
	x.bindings()
	s.hints = x.sortedHints()
	if len(definitions) == 0 {
		return
	}
	x.references()
	x.values()
	s.typeUses = make([]typeUse, 0, len(x.uses))
	for _, use := range x.uses {
		s.typeUses = append(s.typeUses, use)
	}
	sort.Slice(s.typeUses, func(i, j int) bool { return s.typeUses[i].origin.Start < s.typeUses[j].origin.Start })
}

func (x *typeUseIndex) add(start int, name string, d identity.Declaration) {
	target := x.definitions[d]
	end := start + len(name)
	if target == nil || start < 0 || end > len(x.text) || name == "" || name == "_" || x.text[start:end] != name {
		return
	}
	x.uses[start] = typeUse{OffsetRange{Start: start, End: end}, target}
}

func (x *typeUseIndex) declare(span token.Span, name string, d identity.Declaration) {
	if x.definitions[d] == nil {
		return
	}
	if t, ok := declarationToken(x.checked.Program.Tokens, name, span); ok {
		x.add(t.Span.Start.Offset, name, d)
	}
}

func (x *typeUseIndex) parameters(params []ast.Parameter) {
	for _, p := range params {
		x.declare(p.Span(), p.Name, x.checked.ResolvedTypes[p.Type.Span()].Declaration)
	}
}

func (x *typeUseIndex) method(m *ast.MethodStatement) {
	x.declare(m.Span(), m.Name, x.checked.ResolvedTypes[m.ReturnType.Span()].Declaration)
	x.parameters(m.Parameters)
}

func (x *typeUseIndex) declarations() {
	for stmt, d := range x.checked.Declarations {
		if d.Kind.IsType() {
			x.declare(stmt.Span(), d.LeafName(), d)
		}
		switch node := stmt.(type) {
		case *ast.MethodStatement:
			x.method(node)
		case *ast.RecordStatement:
			for _, entry := range node.Body {
				if field, ok := entry.(*ast.RecordFieldStatement); ok {
					x.declare(field.Span(), field.Name, x.checked.ResolvedTypes[field.Type.Span()].Declaration)
				}
			}
		case *ast.ClassStatement:
			for _, entry := range node.Body {
				if field, ok := entry.(*ast.FieldStatement); ok {
					x.declare(field.Span(), field.Name, x.checked.ResolvedTypes[field.Type.Span()].Declaration)
				}
			}
		case *ast.EnumStatement:
			for _, entry := range node.Body {
				if variant, ok := entry.(*ast.EnumMemberStatement); ok {
					x.declare(variant.Span(), variant.Name, d)
					x.parameters(variant.Parameters)
				}
			}
		}
	}
	for m := range x.checked.MethodDispatches {
		x.method(m)
	}
}

func (x *typeUseIndex) bindings() {
	for variable, typ := range x.checked.Variables {
		x.binding(variable.Span(), variable.Name, typ, variable.Type.Empty())
	}
	for block, bindings := range x.checked.IterationBindings {
		for i, typ := range bindings {
			if block.Block != nil && i < len(block.Block.Parameters) {
				x.binding(block.Block.Span(), block.Block.Parameters[i], typ, true)
			}
		}
	}
	for _, pattern := range x.checked.CasePatterns {
		for _, b := range pattern.Bindings {
			x.binding(b.NameSpan, b.Name, b.Field.Type, true)
			if b.LabelSpan.End.Offset > 0 {
				x.add(b.LabelSpan.Start.Offset, b.Field.Name, b.Field.Type.Declaration)
			}
		}
	}
	for expr, arm := range x.checked.ResultCatches {
		x.binding(expr.Binding.Span(), expr.Binding.Name, arm.ErrorType, true)
	}
}

func (x *typeUseIndex) references() {
	tokens := x.checked.Program.Tokens
	for stmt, imp := range x.checked.Resolution.Imports {
		// An alias can also be the next exported name. Consume each
		// spelling once, in the order written, even for non-type imports.
		remaining := stmt.Span()
		consume := func(name string, d identity.Declaration) {
			if t, ok := declarationToken(tokens, name, remaining); ok {
				x.add(t.Span.Start.Offset, name, d)
				remaining.Start = t.Span.End
			}
		}
		for _, name := range stmt.Symbols {
			local := imp.LocalName(name)
			var d identity.Declaration
			if b, ok := x.checked.Resolution.Symbols[local]; ok && b.Import == imp {
				d = b.DeclarationIdentity()
			}
			consume(name, d)
			if name != local {
				consume(local, d)
			}
		}
	}
	// The first identifier in a type reference can be an import alias. For
	// qualified types select the final component before the type arguments.
	for span, typ := range x.checked.ResolvedTypes {
		if x.definitions[typ.Declaration] == nil {
			continue
		}
		i := sort.Search(len(tokens), func(i int) bool { return tokens[i].Span.Start.Offset >= span.Start.Offset })
		for i+2 < len(tokens) && tokens[i+1].Lexeme == "::" && tokens[i+2].Span.End.Offset <= span.End.Offset {
			i += 2
		}
		if i < len(tokens) && tokens[i].Kind == token.Identifier && tokens[i].Span.End.Offset <= span.End.Offset {
			x.add(tokens[i].Span.Start.Offset, tokens[i].Lexeme, typ.Declaration)
		}
	}
}

func (x *typeUseIndex) expression(expr ast.Expression, d identity.Declaration) {
	if generic, ok := expr.(*ast.GenericExpression); ok {
		expr = generic.Receiver
	}
	switch node := expr.(type) {
	case *ast.Identifier:
		x.add(node.Span().Start.Offset, node.Name, d)
	case *ast.MemberExpression:
		x.add(node.NameSpan.Start.Offset, node.Name, d)
	}
}

func (x *typeUseIndex) arguments(node *ast.CallExpression) {
	for _, arg := range node.Arguments {
		if arg.Name == "" || arg.NameSpan.End.Offset == 0 {
			continue
		}
		for _, field := range x.checked.RecordConstructions[node].Fields {
			if field.Name == arg.Name {
				x.add(arg.NameSpan.Start.Offset, arg.Name, field.Type.Declaration)
			}
		}
		for _, field := range x.checked.EnumConstructors[node].Fields {
			if field.Name == arg.Name {
				x.add(arg.NameSpan.Start.Offset, arg.Name, field.Type.Declaration)
			}
		}
		for _, param := range x.checked.CallSignatures[node] {
			if param.Label == arg.Name {
				x.add(arg.NameSpan.Start.Offset, arg.Name, param.Type.Declaration)
			}
		}
	}
}

func (x *typeUseIndex) values() {
	// ExpressionDeclarations can identify the owner of a field. Only
	// the expression type tells us the type of its value.
	for expr, typ := range x.checked.Expressions {
		switch node := expr.(type) {
		case *ast.LambdaExpression:
			x.parameters(node.Parameters)
		case *ast.CallExpression:
			// The callee's own type can be a function. Navigation from the
			// call follows the result, including a specialized type parameter.
			x.expression(node.Callee, typ.Declaration)
			x.arguments(node)
		default:
			x.expression(expr, typ.Declaration)
		}
	}
}
