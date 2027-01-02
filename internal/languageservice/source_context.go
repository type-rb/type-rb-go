package languageservice

import (
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/identity"
	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/resolver"
	"github.com/type-rb/type-rb-go/internal/token"
	"github.com/type-rb/type-rb-go/internal/types"
)

type cursorRegion uint8

const (
	cursorCode cursorRegion = iota
	cursorText
	cursorSymbol
)

// Retain byte and line offsets for edits within an interpolation. Only the
// query's copy of the context sees the projected literal names. The editor
// converts offsets to UTF-16 against the original document, including emoji.
func (c *Context) cursorSource(source string, cursor int) (string, cursorRegion) {
	prefix := source[:cursor]
	if !strings.ContainsAny(prefix, "\"'\x60#%/") && !strings.Contains(prefix, "<<") {
		return source, cursorCode
	}
	// Each expression can contain another quoted string. Lex it in turn so a
	// comment or literal in the innermost expression still blocks completion.
	text := []byte(source)
	for offset := 0; ; {
		position := lexer.ContextAtEnd(text[offset:cursor])
		if position.ExpressionStart == 0 {
			// An unfinished string may have no parsed interpolations. The
			// projected expression uses the same offsets as the document.
			if offset != 0 {
				c.literalNames = editorLiteralNames(string(text))
			}
			if position.Text {
				return string(text), cursorText
			}
			return string(text), cursorCode
		}
		start := offset + position.StringStart
		// A quoted Symbol stores #{...} as data.
		if c.symbolStart(string(text[:start])) {
			return string(text), cursorSymbol
		}
		offset += position.ExpressionStart
		for i := start; i < offset-1; i++ {
			if text[i] != '\n' && text[i] != '\r' {
				text[i] = ' '
			}
		}
		text[offset-1] = '('
	}
}

// A Symbol with no name yet has no token at the cursor. Parse an empty
// quoted value to distinguish it from an annotation, an argument label,
// a Hash key or a conditional colon. REPL commands are handled by the reader.
func (c Context) symbolStart(prefix string) bool {
	before := strings.TrimRight(prefix, " \t\r")
	return strings.HasSuffix(before, ":") && !strings.HasSuffix(before, "::") &&
		(c.literalNames[len(prefix)] || editorLiteralNames(prefix + `""`)[len(prefix)])
}

// WithoutSources drops checked declarations from edited files. Locals in
// an unchanged caller can still depend on an imported function's old result.
// Recompute those bindings on demand without mutating the shared snapshot.
func (c Context) WithoutSources(changed map[string]bool) Context {
	if len(changed) == 0 {
		return c
	}
	c.checked = nil
	c.iterationParameters = nil
	hidden := map[string]bool{}
	c.Symbols = slices.DeleteFunc(slices.Clone(c.Symbols), func(s Symbol) bool {
		if s.Definition == nil || !changed[s.Definition.Path] {
			return false
		}
		if s.Kind == CompletionType || s.Kind == CompletionModule {
			hidden[s.Name] = true
		}
		return true
	})
	return withoutHiddenTypes(c, hidden)
}

// An open brace block gets a body only when the parser sees its
// closing brace. Use only real delimiters in the query or fragment.
func editorClosingBraces(tokens []token.Token) string {
	depth := 0
	for _, item := range tokens {
		switch item.Lexeme {
		case "{":
			depth++
		case "}":
			if depth == 0 {
				return ""
			}
			depth--
		}
	}
	return strings.Repeat("}", depth)
}

func assignmentOperator(op string) bool {
	switch op {
	case ":=", "=", "+=", "-=", "*=", "/=", "||=", "&&=":
		return true
	}
	return false
}

// An unfinished call or array can swallow a later statement, even
// on the right of an assignment. Recover its literal names without
// replacing the original syntax tree.
func recoverStatementLiterals(source string, program *ast.Program, names map[int]bool) {
	tokens := program.Tokens
	for _, island := range program.NativeIslands {
		span := island.Span
		end := span.End.Offset
		last := sort.Search(len(tokens), func(i int) bool { return tokens[i].Span.Start.Offset >= end })
		// Read backwards so each statement gets its own fragment. A
		// newline in a call can also separate arguments. Split only
		// at a clear statement boundary.
		assignment := false
		for i := last - 1; i >= 0 && tokens[i].Span.Start.Offset > span.Start.Offset; i-- {
			item := tokens[i]
			if assignmentOperator(item.Lexeme) {
				assignment = true
			}
			if item.Kind != token.Newline && item.Lexeme != ";" {
				continue
			}
			isReturn := i+1 < last && tokens[i+1].Lexeme == "return"
			if !assignment && !isReturn && item.Lexeme != ";" {
				continue
			}
			start := item.Span.End.Offset
			fragment := source[start:end] + editorClosingBraces(tokens[i+1:last])
			for offset := range parser.SymbolNameOffsets([]byte(fragment)) {
				names[start+offset] = true
			}
			assignment = false
			end = start
			last = i
		}
	}
}

// Repair literal names for editor queries only. Keep the original
// syntax tree, diagnostics and byte offsets for edits.
func parseEditorSource(source string) (*ast.Program, []diagnostic.Diagnostic, map[int]bool) {
	program, problems, names := parser.ParseWithSymbolNames([]byte(source))
	// A malformed expression may be preserved as native code with no diagnostic.
	if (len(problems) == 0 && len(program.NativeIslands) == 0) || !strings.Contains(source, ":") {
		return program, problems, names
	}
	recoverStatementLiterals(source, program, names)
	if braces := editorClosingBraces(program.Tokens); braces != "" {
		closed := source + braces
		repaired, _, more := parser.ParseWithSymbolNames([]byte(closed))
		recoverStatementLiterals(closed, repaired, more)
		maps.Copy(names, more)
	}
	return program, problems, names
}

func editorLiteralNames(source string) map[int]bool {
	if !strings.Contains(source, ":") {
		return nil
	}
	_, _, names := parseEditorSource(source)
	return names
}

// Keep the original byte spans and spelling on a query's own token slice.
// An identifier used as a Symbol or a Hash label is a string value. In
// particular, :end must not close the surrounding lexical scope.
func classifyLiteralNames(tokens []token.Token, literals map[int]bool) {
	if len(literals) == 0 {
		return
	}
	for i, item := range tokens {
		if item.Kind == token.Identifier && literals[item.Span.Start.Offset] {
			tokens[i].Kind = token.String
		}
	}
}

// A file may already end in an unfinished access when the server opens it.
// Use the resolver's source contracts for declarations that have no checked
// snapshot yet. Keep the shared checked context immutable across queries.
// The same parse identifies Symbol names and Hash labels. Their offsets
// are local to this edit, including when no checked program is available.
func withSourceDeclarations(context Context, source string, cursor int, mode string) Context {
	hasVariables := strings.Contains(source, ":=")
	if !strings.Contains(source, ":") && !strings.Contains(source, "end") && !strings.Contains(source, "newtype") && !strings.Contains(source, "alias") && !strings.Contains(source, "class") {
		return context
	}
	program, problems, literals := parseEditorSource(source)
	context.literalNames = literals
	if hasVariables {
		// Checked module types are only valid for the exact source snapshot.
		// A pending buffer gets a single in-memory check with no source root.
		if context.checked != nil && context.checked.text == source {
			context.variables = context.checked.variables
		} else {
			active := program
			if len(problems) > 0 {
				active = variablePrefix(source, cursor, program.Tokens, literals)
			}
			if active != nil {
				checked, diagnostics := checkEditorProgram(active, mode)
				context.variables = localTypeNames(checked.Resolution).variableTypes(checked)
				// The checker retains the first binding after a duplicate.
				// Mark only the rejected declaration. A later use cannot
				// safely take either type until the conflict is resolved.
				for _, d := range diagnostics {
					if d.Code == diagnostic.DuplicateBinding {
						context.variables[d.Span.Start.Offset] = types.Type{Kind: types.Invalid}
					}
				}
			}
		}
	}
	context.enclosingClass = classScopeAt(program.Statements, "", cursor)
	exports := sourceSymbols(program, context.Symbols)
	if len(exports) == 0 {
		return context
	}
	first := len(context.Symbols)
	context.Symbols = slices.Clone(context.Symbols)
	for _, name := range slices.Sorted(maps.Keys(exports)) {
		symbol := exports[name]
		if symbol.Kind == CompletionType {
			symbol.Detail += " " + name
		}
		context.Symbols = append(context.Symbols, symbol)
	}
	linkClassMembers(context.Symbols[first:], func(parent identity.Declaration) Symbol { return visibleType(context, parent.Name) })
	return context
}

// A class body can be edited before it has a successful check, or before
// its closing end has even been entered. Keep self and private declarations
// in this query's lexical scope, separate from the public import index.
type sourceClassScope struct {
	start      int
	parameters []ast.TypeParameter
	self       Symbol
}

func classScopeAt(statements []ast.Statement, owner string, cursor int) *sourceClassScope {
	for _, statement := range statements {
		if cursor < statement.Span().Start.Offset || cursor > statement.Span().End.Offset {
			continue
		}
		switch node := statement.(type) {
		case *ast.ModuleStatement:
			return classScopeAt(node.Body, qualify(owner, node.Name), cursor)
		case *ast.ClassStatement:
			name := qualify(owner, node.Name)
			if child := classScopeAt(node.Body, name, cursor); child != nil {
				return child
			}
			scope := &sourceClassScope{start: node.Span().Start.Offset, parameters: node.TypeParameters}
			for _, item := range node.Body {
				if method, ok := item.(*ast.MethodStatement); ok && method.Span().Start.Offset < cursor && cursor <= method.Span().End.Offset {
					scope.self = classReceiver(node, name, method.Class)
					break
				}
			}
			return scope
		}
	}
	return nil
}

func classReceiver(node *ast.ClassStatement, name string, static bool) Symbol {
	typ := types.FromName(name)
	for _, param := range node.TypeParameters {
		typ.Args = append(typ.Args, types.FromName(param.Name))
	}
	self := Symbol{Name: "self", Kind: CompletionVariable, Detail: displayType(typ), Type: typ}
	if static {
		self.Kind = CompletionType
	}
	constructor := Symbol{Name: "new", Kind: CompletionMethod, Detail: "new()", Type: typ, Call: &CallInfo{}}
	for _, item := range node.Body {
		switch member := item.(type) {
		case *ast.FieldStatement:
			if !static {
				field := resolver.DeclaredType(member.Type)
				self.Members = append(self.Members, Symbol{Name: strings.TrimPrefix(member.Name, "@"), Kind: CompletionField, Type: field, Detail: displayType(field)})
			}
		case *ast.MethodStatement:
			if member.Name == "" {
				continue
			}
			if member.Name == "initialize" && !member.Class {
				if static {
					constructor = sourceMethod(member)
					constructor.Name = "new"
					constructor.Type = typ
					constructor.Detail = "new" + strings.TrimPrefix(constructor.Detail, "initialize")
				}
			} else if member.Class == static {
				self.Members = append(self.Members, sourceMethod(member))
			}
		}
	}
	if static {
		self.Members = append(self.Members, constructor)
	}
	return self
}

// Source methods preserve authored parameter names and defaults while a
// body is incomplete. Catalog signatures only retain public argument labels.
func sourceSymbols(program *ast.Program, checked []Symbol) map[string]Symbol {
	exports := resolver.CollectExports(program.Statements)
	for _, symbol := range checked {
		delete(exports, symbol.Name)
	}
	if len(exports) == 0 {
		return nil
	}
	symbols := make(map[string]Symbol, len(exports))
	for _, statement := range program.Statements {
		node, ok := statement.(*ast.MethodStatement)
		if !ok {
			continue
		}
		if _, duplicate := symbols[node.Name]; duplicate {
			// Keep the name visible without selecting either signature.
			symbols[node.Name] = Symbol{Name: node.Name, Kind: CompletionFunction}
			continue
		}
		if exports[node.Name].Kind != resolver.FunctionExport {
			continue
		}
		symbol := sourceMethod(node)
		symbol.Kind = CompletionFunction
		symbols[node.Name] = symbol
		delete(exports, node.Name)
	}
	for name, exported := range exports {
		// A repeated field would give the constructor two labels and
		// silently use the last type for all reads.
		if exported.Kind == resolver.RecordExport && len(exported.Fields) > len(exported.Members) {
			seen := map[string]bool{}
			for _, field := range exported.Fields {
				if seen[field.Name] {
					delete(exported.Members, field.Name)
				}
				seen[field.Name] = true
			}
		}
		symbols[name] = standardExportSymbol(exported)
	}
	return symbols
}

func sourceMethod(node *ast.MethodStatement) Symbol {
	result := node.ReturnType
	if !node.Fails.Empty() {
		result = documentResultType(result, node.Fails)
	}
	method := &ir.Method{Name: node.Name, ReturnType: types.FromName("Void")}
	if !result.Empty() {
		method.ReturnType = resolver.DeclaredType(result)
	}
	for _, param := range node.TypeParameters {
		method.TypeParameters = append(method.TypeParameters, param.Name)
	}
	for _, p := range node.Parameters {
		method.Parameters = append(method.Parameters, ir.Parameter{Name: p.Name, Type: resolver.DeclaredType(p.Type),
			Keyword: p.Keyword, NamedOnly: p.NamedOnly, Rest: p.Rest, KeywordRest: p.KeywordRest})
	}
	symbol := methodSymbol(method, CompletionMethod, "")
	for i, p := range node.Parameters {
		symbol.Call.Parameters[i].Optional = p.Default != nil
	}
	return symbol
}

func (s *sourceClassScope) addBindings(known map[string]Symbol, locals map[string]bool, context Context) {
	for _, parameter := range s.parameters {
		name := parameter.Name
		known[name], locals[name] = Symbol{Name: name, Kind: CompletionType, Detail: "type parameter", Type: types.FromName(name)}, true
	}
	if s.self.Name == "" {
		return
	}
	self := s.self
	public := visibleType(context, self.Type.Name)
	if self.Kind == CompletionType {
		self.Members = withInheritedMembers(self.Members, public.Members)
	} else if public.sourceType != nil {
		self.Members = withInheritedMembers(self.Members, public.sourceType.members)
	}
	known["self"], locals["self"] = self, true
	if self.Kind == CompletionType {
		return
	}
	for _, member := range self.Members {
		if member.Kind == CompletionField {
			member.Name = "@" + member.Name
		}
		known[member.Name], locals[member.Name] = member, true
	}
}

func withoutHiddenTypes(context Context, hidden map[string]bool) Context {
	if len(hidden) == 0 {
		return context
	}
	context.Symbols = slices.DeleteFunc(slices.Clone(context.Symbols), func(symbol Symbol) bool {
		return hidden[symbol.Name] && (symbol.Kind == CompletionType || symbol.Kind == CompletionModule)
	})
	blocked := func(name string) bool {
		root, _, _ := strings.Cut(name, "::")
		return hidden[root]
	}
	context.TypeMembers = maps.Clone(context.TypeMembers)
	context.Types = maps.Clone(context.Types)
	maps.DeleteFunc(context.TypeMembers, func(name string, _ []Symbol) bool { return blocked(name) })
	maps.DeleteFunc(context.Types, func(name string, _ TypeInfo) bool { return blocked(name) })
	return context
}

// Resolve only a visible declaration, using its local spelling. Looking
// up the last component alone can select an unrelated type of the same name.
func visibleType(context Context, name string) Symbol {
	symbols := context.Symbols
	var declaration Symbol
	for part := range strings.SplitSeq(name, "::") {
		index := slices.IndexFunc(symbols, func(symbol Symbol) bool {
			return symbol.Name == part && (symbol.Kind == CompletionType || symbol.Kind == CompletionModule)
		})
		if index < 0 {
			return Symbol{}
		}
		declaration = symbols[index]
		symbols = declaration.Members
	}
	return declaration
}

// A source export can describe an imported or nested type before checked IR
// exists. Keep instance members separate from the declaration's static API.
type sourceType struct {
	parent  identity.Declaration
	alias   *types.Type
	members []Symbol
}

// Complete each freshly collected class before sharing it with importers.
// Lookup in checked programs uses the declaring module, including through
// an alias. The constructor always belongs to the subclass.
func linkClassMembers(symbols []Symbol, lookup func(identity.Declaration) Symbol) {
	for i := range symbols {
		symbol := &symbols[i]
		if symbol.Kind == CompletionType || symbol.Kind == CompletionModule {
			linkClassMembers(symbol.Members, lookup)
		}
		if symbol.sourceType == nil || symbol.sourceType.parent.Name == "" {
			continue
		}
		seen := map[identity.Declaration]bool{}
		for parent := symbol.sourceType.parent; parent.Name != "" && !seen[parent]; {
			seen[parent] = true
			base := lookup(parent)
			if base.sourceType == nil {
				break
			}
			symbol.Members = withInheritedMembers(symbol.Members, base.Members)
			symbol.sourceType.members = withInheritedMembers(symbol.sourceType.members, base.sourceType.members)
			parent = base.sourceType.parent
		}
	}
}

func withInheritedMembers(own, inherited []Symbol) []Symbol {
	names := map[string]bool{}
	for _, item := range own {
		names[item.Name] = true
	}
	result := slices.Clip(own)
	for _, item := range inherited {
		if item.Name != "new" && !privateName(item.Name) && !names[item.Name] {
			result = append(result, item)
		}
	}
	return result
}

func addSourceConstructor(symbol *Symbol, exported resolver.Export) {
	if member, exists := exported.Members["new"]; exists && member.Class {
		return
	}
	switch exported.Kind {
	case resolver.ClassExport:
		detail, call := standardCallDetail("new", nil, exported.Parameters, exported.Type)
		symbol.Members = append(symbol.Members, Symbol{Name: "new", Kind: CompletionMethod, Type: exported.Type, Detail: detail, Call: call})
	case resolver.RecordExport:
		if len(exported.Fields) > len(exported.Members) {
			return
		}
		var labels []string
		call := &CallInfo{ParameterCount: len(exported.Fields)}
		for _, field := range exported.Fields {
			label := field.Name + ": " + displayType(field.Type)
			if field.HasDefault {
				label += " = ..."
			}
			labels = append(labels, label)
			call.Parameters = append(call.Parameters, CallParameter{Name: field.Name, Label: label, Keyword: true, Optional: field.HasDefault})
		}
		symbol.Members = append(symbol.Members, Symbol{Name: "new", Kind: CompletionMethod, Type: exported.Type,
			Detail: "new(" + strings.Join(labels, ", ") + "): " + exported.Name, Call: call})
	}
}

func applyTypeArguments(symbol Symbol, arguments []types.Type, context Context) (Symbol, bool) {
	if symbol.Kind != CompletionType {
		if symbol.Call == nil || len(symbol.Call.TypeParameters) == 0 {
			return Symbol{}, false
		}
		return instantiateSymbol(symbol, symbol.Call.TypeParameters, arguments), true
	}
	parameters := symbol.typeParameters
	if len(parameters) == 0 {
		parameters = context.Types[symbol.Type.Name].TypeParameters
	}
	if len(parameters) == 0 || len(parameters) != len(arguments) {
		return Symbol{}, false
	}
	symbol = instantiateSymbol(symbol, parameters, arguments)
	symbol.Type.Args = arguments
	for index, member := range symbol.Members {
		if (member.Name == "new" || member.Kind == CompletionEnumMember) && member.Type.Name == symbol.Type.Name {
			symbol.Members[index].Type.Args = arguments
		}
	}
	return symbol, true
}
