package languageservice

import (
	"slices"
	"sort"
	"strings"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/token"
	"github.com/type-rb/type-rb-go/internal/types"
)

// Hover resolves the checked symbol at a source position without exposing any
// editor-protocol representation to the compiler service.
func Hover(request SemanticRequest) (HoverInfo, bool) {
	if request.Cursor < 0 || request.Cursor > len(request.Source) {
		return HoverInfo{}, false
	}
	request.Context = withSourceDeclarations(request.Context, request.Source, request.Cursor, request.Mode)
	request.Source, _ = request.Context.cursorSource(request.Source, request.Cursor)
	tokens, _ := lexer.Lex([]byte(request.Source))
	item, ok := semanticTokenAt(tokens, request.Cursor)
	if !ok {
		return HoverInfo{}, false
	}
	range_ := OffsetRange{Start: item.Span.Start.Offset, End: item.Span.End.Offset}
	if request.Context.literalNames[item.Span.Start.Offset] {
		return HoverInfo{Range: range_, Detail: "String"}, true
	}
	classifyLiteralNames(tokens, request.Context.literalNames)
	switch item.Kind {
	case token.String:
		return HoverInfo{Range: range_, Detail: "String"}, true
	case token.Number:
		detail := "Integer"
		if strings.Contains(item.Lexeme, ".") {
			detail = "Float"
		}
		return HoverInfo{Range: range_, Detail: detail}, true
	case token.Identifier:
		if item.Lexeme == "true" || item.Lexeme == "false" {
			return HoverInfo{Range: range_, Detail: "Boolean"}, true
		}
		if item.Lexeme == "nil" {
			return HoverInfo{Range: range_, Detail: "nil"}, true
		}
	default:
		return HoverInfo{}, false
	}

	analysisCursor := semanticCursor(tokens, item)
	completionRequest := CompletionRequest{
		Source: request.Source, Cursor: analysisCursor, Mode: request.Mode, Context: request.Context,
	}
	if marker, receiver := memberReceiver(request.Source, item.Span.Start.Offset); marker != "" {
		members := completeMembers(receiver, marker, completionRequest, range_)
		for _, member := range members {
			if member.Label == item.Lexeme {
				detail := member.Detail
				if member.Kind == CompletionField && !strings.HasPrefix(detail, member.Label+":") {
					detail = member.Label + ": " + detail
				}
				return HoverInfo{Range: range_, Detail: detail}, true
			}
		}
		return HoverInfo{}, false
	}
	if label := callArgumentLabel(request, tokens, item); label != nil {
		if label.Label == "" {
			return HoverInfo{}, false
		}
		return HoverInfo{Range: range_, Detail: label.Label}, true
	}
	if len(request.Context.iterationParameters) > 0 {
		if declaration, ok := lexicalDeclaration(tokens, item); ok {
			if binding, found := request.Context.iterationParameters[declaration.Span.Start.Offset]; found && binding.Name == item.Lexeme {
				return HoverInfo{Range: range_, Detail: binding.Name + ": " + displayType(binding.Type)}, true
			}
		}
	}

	if symbol, found := semanticSymbol(item, request.Source, analysisCursor, request.Context); found {
		if symbol.Type.Nullable {
			if typ, ok := checkedExpressionAt(request.Source, request.Mode, item.Span.Start.Offset, false); ok {
				symbol.Type = typ
			}
		}
		return HoverInfo{Range: range_, Detail: semanticDetail(symbol)}, true
	}
	return HoverInfo{}, false
}

// Signatures resolves the innermost call and its active argument using the
// same structured call metadata that powers completion.
func Signatures(request SemanticRequest) (SignatureHelp, bool) {
	if request.Cursor < 0 || request.Cursor > len(request.Source) {
		return SignatureHelp{}, false
	}
	request.Context = withSourceDeclarations(request.Context, request.Source, request.Cursor, request.Mode)
	var region cursorRegion
	request.Source, region = request.Context.cursorSource(request.Source, request.Cursor)
	// A quoted argument keeps its surrounding signature. Interpolation
	// syntax in a quoted Symbol is data, so it has no active call.
	if region == cursorSymbol {
		return SignatureHelp{}, false
	}
	// Keep the active label when the cursor moves into its spelling.
	end := request.Cursor
	word := completionRange(request.Source, request.Cursor)
	if word.Start < word.End {
		colon := len(request.Source) - len(strings.TrimLeft(request.Source[word.End:], " \t"))
		tail := request.Source[colon:]
		if strings.HasPrefix(tail, ":") && !strings.HasPrefix(tail, "::") && !strings.HasPrefix(tail, ":=") {
			end = colon + 1
		}
	}
	tokens, _ := lexer.Lex([]byte(request.Source[:end]))
	if inComment(tokens) {
		return SignatureHelp{}, false
	}
	significant := completionTokens(tokens)
	classifyLiteralNames(significant, request.Context.literalNames)
	open := innermostOpenCall(significant)
	if open < 1 || !inCallArguments(significant[open+1:]) {
		return SignatureHelp{}, false
	}
	call, ok := completionCallSymbol(significant, open, CompletionRequest{
		Source: request.Source, Cursor: request.Cursor, Mode: request.Mode, Context: request.Context,
	})
	if !ok || call.Call == nil {
		return SignatureHelp{}, false
	}

	parameters := make([]SignatureParameter, 0, len(call.Call.Parameters))
	for _, parameter := range call.Call.Parameters {
		label := parameter.Label
		if label == "" {
			label = parameter.Name
		}
		if label != "" {
			parameters = append(parameters, SignatureParameter{Label: label})
		}
	}
	arguments := splitCompletionArguments(significant[open+1:])
	active := activeCallParameter(call.Call, arguments)
	if len(parameters) > 0 && active >= len(parameters) {
		active = len(parameters) - 1
	}
	return SignatureHelp{
		Signatures:      []SignatureInfo{{Label: call.Detail, Parameters: parameters}},
		ActiveSignature: 0,
		ActiveParameter: active,
	}, true
}

// Definition resolves project declarations, imported declarations, receiver
// members, and common lexical bindings to their TypeRB source location.
func Definition(request SemanticRequest) (DefinitionInfo, bool) {
	if request.Cursor < 0 || request.Cursor > len(request.Source) {
		return DefinitionInfo{}, false
	}
	if checked, _, ok := checkedAt(request); ok {
		return definitionInfo(checked), true
	}
	program, _, literals := parseEditorSource(request.Source)
	if definition, found := importModuleDefinition(request, program); found {
		return definition, true
	}
	request.Context.literalNames = literals
	tokens, item, projected, ok := definitionTokenAt(request, program.Tokens)
	if ok && item.Kind == token.JSXLiteral {
		item, ok = parser.JSXComponentIdentifierAt(item, request.Cursor)
	}
	if !ok || item.Kind != token.Identifier {
		return DefinitionInfo{}, false
	}
	analysisCursor := semanticCursor(tokens, item)
	completionRequest := CompletionRequest{
		Source: projected, Cursor: analysisCursor, Mode: request.Mode, Context: request.Context,
	}
	if marker, receiver := memberReceiver(projected, item.Span.Start.Offset); marker != "" {
		for _, member := range memberSymbols(receiver, marker, completionRequest, item.Span.Start.Offset) {
			if member.Name == item.Lexeme && member.Definition != nil {
				return definitionInfo(member.Definition), true
			}
		}
		return DefinitionInfo{}, false
	}
	if param := callArgumentLabel(request, tokens, item); param != nil {
		if param.Definition != nil {
			return definitionInfo(param.Definition), true
		}
		// A label without a known declaration cannot be a same-named local.
		return DefinitionInfo{}, false
	}
	if symbol, found := semanticSymbol(item, request.Source, analysisCursor, request.Context); found && symbol.Definition != nil {
		return definitionInfo(symbol.Definition), true
	}
	if definition, found := declarationAt(request.Context, request.Path, tokens, item); found {
		return definitionInfo(definition), true
	}
	if definition, found := lexicalDefinition(request.Path, tokens, item); found {
		return definitionInfo(definition), true
	}
	if definition, found := enclosingTypeMemberDefinition(request.Context, request.Path, item); found {
		return definitionInfo(definition), true
	}
	return DefinitionInfo{}, false
}

// An interpolated string is one token in the outer program. Re-lex its
// expression with the same byte positions used for completion, keeping the
// original buffer for checked occurrences and import ownership.
func definitionTokenAt(request SemanticRequest, tokens []token.Token) ([]token.Token, token.Token, string, bool) {
	projected := request.Source
	item, ok := semanticTokenAt(tokens, request.Cursor)
	if ok && item.Kind == token.String {
		if source, region := request.Context.cursorSource(request.Source, request.Cursor); region == cursorCode && source != request.Source {
			projected = source
			tokens, _ = lexer.Lex([]byte(source))
			item, ok = semanticTokenAt(tokens, request.Cursor)
		}
	}
	classifyLiteralNames(tokens, request.Context.literalNames)
	return tokens, item, projected, ok && !request.Context.literalNames[item.Span.Start.Offset]
}

func importModuleDefinition(request SemanticRequest, program *ast.Program) (DefinitionInfo, bool) {
	for _, statement := range program.Statements {
		imported, ok := statement.(*ast.ImportStatement)
		if !ok || imported.PathSpan.Start.Offset > request.Cursor || request.Cursor > imported.PathSpan.End.Offset {
			continue
		}
		targetPath := request.Context.ModulePaths[imported.Path]
		if targetPath == "" {
			return DefinitionInfo{}, false
		}
		origin := OffsetRange{Start: imported.PathSpan.Start.Offset, End: imported.PathSpan.End.Offset}
		return DefinitionInfo{Path: targetPath, Range: OffsetRange{}, Origin: &origin}, true
	}
	return DefinitionInfo{}, false
}

// Implementations resolves an interface type or method to the concrete class
// declarations that explicitly implement it.
func Implementations(request SemanticRequest) ([]DefinitionInfo, bool) {
	target, ok := Definition(request)
	if !ok {
		return nil, false
	}
	locations := request.Context.Implementations[target.ID]
	if len(locations) == 0 {
		return nil, false
	}
	result := make([]DefinitionInfo, len(locations))
	for index := range locations {
		result[index] = definitionInfo(&locations[index])
	}
	return result, true
}

func enclosingTypeMemberDefinition(context Context, path string, item token.Token) (*DefinitionLocation, bool) {
	var owner *Symbol
	for index := range context.Symbols {
		symbol := &context.Symbols[index]
		definition := symbol.Definition
		if symbol.Kind != CompletionType || definition == nil || definition.Path != path ||
			item.Span.Start.Offset < definition.Range.Start || definition.Range.End < item.Span.End.Offset {
			continue
		}
		if owner == nil || definition.Range.End-definition.Range.Start < owner.Definition.Range.End-owner.Definition.Range.Start {
			owner = symbol
		}
	}
	if owner == nil {
		return nil, false
	}
	members := append([]Symbol(nil), owner.Members...)
	members = append(members, context.TypeMembers[owner.Name]...)
	if owner.Type.Kind != "" {
		members = append(members, context.TypeMembers[owner.Type.String()]...)
	}
	for _, member := range members {
		if member.Name == item.Lexeme && member.Definition != nil {
			return member.Definition, true
		}
	}
	return nil, false
}

func callArgumentLabel(request SemanticRequest, tokens []token.Token, item token.Token) *CallParameter {
	significant := completionTokens(tokens)
	index := 0
	for index < len(significant) && significant[index].Span.Start.Offset < item.Span.Start.Offset {
		index++
	}
	if index < 1 || index+1 >= len(significant) || significant[index+1].Lexeme != ":" || significant[index-1].Lexeme != "(" && significant[index-1].Lexeme != "," {
		return nil
	}
	open := innermostOpenCall(significant[:index])
	if open < 1 || declarationParameterList(significant, open) {
		return nil
	}
	// A variant declaration has no receiver. Its label uses the type
	// written on the enum, before the selector specializes it.
	if isTypeName(significant[open-1].Lexeme) && open >= 2 && significant[open-2].Lexeme != "::" {
		scope := innermostLexicalScope(lexicalScopeRanges(tokens), item.Span.Start.Offset)
		if scope.Kind == "enum" {
			if t, _ := annotatedType(significant, index+2); t.Kind != "" {
				return &CallParameter{Name: item.Lexeme, Label: item.Lexeme + ": " + displayType(t), valueType: t}
			}
		}
	}
	call, ok := completionCallSymbol(significant, open, CompletionRequest{Source: request.Source, Cursor: item.Span.End.Offset, Mode: request.Mode, Context: request.Context})
	if ok && call.Call != nil {
		for _, param := range call.Call.Parameters {
			if param.Keyword && param.Name == item.Lexeme {
				return &param
			}
		}
	}
	// Even without a signature, a keyword label cannot name a local.
	return &CallParameter{Name: item.Lexeme}
}

// References resolves only occurrences that bind to the same checked source
// declaration. Textually equal names owned by another type or lexical binding
// are intentionally excluded.
func References(request SemanticRequest, documents []SemanticDocument, includeDeclaration bool) ([]ReferenceInfo, bool) {
	target, ok := Definition(request)
	if !ok {
		return nil, false
	}
	if _, _, checked := checkedAt(request); !checked {
		tokens, _ := lexer.Lex([]byte(request.Source))
		_, origin, _, ok := definitionTokenAt(request, tokens)
		if !ok || origin.Kind != token.Identifier || !sameDefinitionName(origin.Lexeme, target.Name) {
			return nil, false
		}
	}

	declarationRange := OffsetRange{Start: target.Range.Start, End: target.Range.End}
	for _, document := range documents {
		if document.Path == target.Path {
			declarationRange = exactDefinitionRange(document.Source, target)
			break
		}
	}

	result := []ReferenceInfo{}
	for _, document := range documents {
		appendUse := func(r OffsetRange) {
			declaration := document.Path == target.Path && r == declarationRange
			if !declaration || includeDeclaration {
				result = append(result, ReferenceInfo{ID: target.ID, Path: document.Path, Range: r, Declaration: declaration})
			}
		}
		// Interpolated identifiers and labels have individual checked spans,
		// even when the outer lexer returns a single string token.
		source := document.Context.checked
		current := source.matches(document.Path, document.Source)
		if current {
			for _, start := range source.starts {
				use := source.names[start]
				if use.target.ID == target.ID {
					appendUse(use.rangeAt(start))
				}
			}
		}
		documentTokens, _ := lexer.Lex([]byte(document.Source))
		// An unchecked buffer has no index for names inside strings.
		// Collect candidates from the expressions only. Resolve each one
		// at its original position so shadowed locals stay separate.
		if !current {
			for i := 0; i < len(documentTokens); i++ {
				for _, span := range lexer.InterpolationSpans(documentTokens[i]) {
					body := document.Source[span.Start.Offset:span.End.Offset]
					if tokens, ok := lexer.LexFragment([]byte(body), span.Start); ok {
						documentTokens = append(documentTokens, tokens...)
					}
				}
			}
		}
		for _, item := range documentTokens {
			if item.Kind != token.Identifier || !sameDefinitionName(item.Lexeme, target.Name) {
				continue
			}
			if current {
				if _, known := source.names[item.Span.Start.Offset]; known {
					continue
				}
			}
			resolved, found := Definition(SemanticRequest{
				Path: document.Path, Source: document.Source, Cursor: item.Span.Start.Offset,
				Mode: document.Mode, Context: document.Context,
			})
			if found && resolved.ID == target.ID {
				appendUse(identifierRange(item, target.Name))
			}
		}
	}
	sort.Slice(result, func(left, right int) bool {
		if result[left].Path != result[right].Path {
			return result[left].Path < result[right].Path
		}
		return result[left].Range.Start < result[right].Range.Start
	})
	return slices.Compact(result), true
}

func semanticTokenAt(tokens []token.Token, cursor int) (token.Token, bool) {
	// Editor requests commonly place the cursor immediately after a symbol.
	// Prefer that identifier over adjacent punctuation beginning at the same
	// offset, such as the opening parenthesis in method(...).
	for _, item := range tokens {
		if item.Kind == token.Identifier && item.Span.End.Offset == cursor {
			return item, true
		}
	}
	for _, item := range tokens {
		if item.Kind == token.Comment || item.Kind == token.Newline || item.Kind == token.EOF {
			continue
		}
		if item.Span.Start.Offset <= cursor && cursor < item.Span.End.Offset {
			return item, true
		}
	}
	for _, item := range tokens {
		if item.Kind != token.Comment && item.Kind != token.Newline && item.Kind != token.EOF && item.Span.End.Offset == cursor {
			return item, true
		}
	}
	return token.Token{}, false
}

func definitionInfo(location *DefinitionLocation) DefinitionInfo {
	return DefinitionInfo{ID: location.ID, Name: location.Name, Path: location.Path, Range: location.Range}
}

func declarationAt(context Context, path string, tokens []token.Token, item token.Token) (*DefinitionLocation, bool) {
	var best *DefinitionLocation
	var consider func([]Symbol)
	consider = func(symbols []Symbol) {
		for _, symbol := range symbols {
			definition := symbol.Definition
			if definition != nil && definition.Path == path &&
				exactDefinitionRangeFromTokens(tokens, definitionInfo(definition)) == identifierRange(item, definition.Name) {
				if best == nil || definition.Range.End-definition.Range.Start < best.Range.End-best.Range.Start {
					best = definition
				}
			}
			consider(symbol.Members)
		}
	}
	consider(context.Symbols)
	for _, members := range context.TypeMembers {
		consider(members)
	}
	return best, best != nil
}

func exactDefinitionRange(source string, definition DefinitionInfo) OffsetRange {
	tokens, _ := lexer.Lex([]byte(source))
	return exactDefinitionRangeFromTokens(tokens, definition)
}

func exactDefinitionRangeFromTokens(tokens []token.Token, definition DefinitionInfo) OffsetRange {
	start := max(definition.Range.Start, 0)
	end := definition.Range.End
	for _, item := range tokens {
		if item.Kind == token.Identifier && start <= item.Span.Start.Offset && item.Span.End.Offset <= end && sameDefinitionName(item.Lexeme, definition.Name) {
			return identifierRange(item, definition.Name)
		}
	}
	return OffsetRange{Start: start, End: end}
}

func identifierRange(item token.Token, definitionName string) OffsetRange {
	start := item.Span.Start.Offset
	if strings.HasPrefix(item.Lexeme, "@") && !strings.HasPrefix(definitionName, "@") {
		start++
	}
	return OffsetRange{Start: start, End: item.Span.End.Offset}
}

func sameDefinitionName(sourceName, definitionName string) bool {
	return strings.TrimPrefix(sourceName, "@") == strings.TrimPrefix(definitionName, "@")
}

func lexicalDefinition(path string, tokens []token.Token, reference token.Token) (*DefinitionLocation, bool) {
	if path == "" {
		return nil, false
	}
	declaration, ok := lexicalDeclaration(tokens, reference)
	if !ok {
		return nil, false
	}
	return sourceDefinition(path, declaration.Lexeme, declaration.Span), true
}

func lexicalDeclaration(tokens []token.Token, reference token.Token) (token.Token, bool) {
	scopes := lexicalScopeRanges(tokens)
	assignments := lexicalAssignments(completionTokens(tokens), activeInitializers(tokens, scopes, reference.Span.Start.Offset))
	var found token.Token
	matched := false
	foundScopeSize := 0
	for index, item := range tokens {
		if item.Span.Start.Offset > reference.Span.Start.Offset {
			break
		}
		if item.Kind != token.Identifier || item.Lexeme != reference.Lexeme {
			continue
		}
		scope := innermostLexicalScope(scopes, item.Span.Start.Offset)
		if _, declared := assignments[item.Span.Start.Offset]; !declared && !lexicalParameterDeclaration(tokens, index) && !lexicalBlockDeclaration(tokens, index) && !scope.Pattern.declares(item) {
			continue
		}
		if reference.Span.Start.Offset < scope.Start || scope.End < reference.Span.End.Offset {
			continue
		}
		scopeSize := scope.End - scope.Start
		if !matched || scopeSize < foundScopeSize || scopeSize == foundScopeSize && found.Span.Start.Offset < item.Span.Start.Offset {
			found, matched = item, true
			foundScopeSize = scopeSize
		}
	}
	return found, matched
}

type lexicalScopeRange struct {
	Kind    string
	Pattern *lexicalPattern
	Closed  bool
	Start   int
	End     int
}

type lexicalScopeFrame struct {
	Opening  int
	Selector []token.Token
	Close    string
	Scope    int
	Branches bool
}

func lexicalScopeRanges(tokens []token.Token) []lexicalScopeRange {
	end := 0
	if len(tokens) > 0 {
		end = tokens[len(tokens)-1].Span.End.Offset
	}
	scopes := []lexicalScopeRange{{Start: 0, End: end}}
	frames := []lexicalScopeFrame{}
	for index, item := range tokens {
		if item.Kind == token.String {
			continue
		}
		if len(frames) > 0 && frames[len(frames)-1].Branches && (item.Lexeme == "else" || item.Lexeme == "elsif" || item.Lexeme == "when") {
			// Each arm has its own locals, even before the closing end exists.
			frame := &frames[len(frames)-1]
			scopes[frame.Scope].Closed = true
			scopes[frame.Scope].End = item.Span.Start.Offset
			frame.Scope = len(scopes)
			arm := lexicalScopeRange{Start: item.Span.Start.Offset, End: end}
			if item.Lexeme == "when" && tokens[frame.Opening].Lexeme == "case" {
				if frame.Selector == nil {
					frame.Selector = completionTokens(tokens[frame.Opening+1 : index])
				}
				arm.Pattern = readLexicalPattern(tokens[index+1:], frame.Selector)
			}
			scopes = append(scopes, arm)
			continue
		}
		if item.Kind == token.Identifier && lexicalEndBlockOpener(item.Lexeme) {
			if item.Lexeme == "if" && index > 0 && tokens[index-1].Span.Start.Line == item.Span.Start.Line && tokens[index-1].Kind != token.Newline {
				switch tokens[index-1].Lexeme {
				case ":=", "=", "(", ",", "return", "then", ";", "|":
				default:
					continue
				}
			}
			scopes = append(scopes, lexicalScopeRange{Kind: item.Lexeme, Start: item.Span.Start.Offset, End: end})
			frames = append(frames, lexicalScopeFrame{Opening: index, Close: "end", Scope: len(scopes) - 1, Branches: item.Lexeme == "if" || item.Lexeme == "case"})
			continue
		}
		if item.Lexeme == "{" {
			scopeIndex := -1
			if lexicalBraceBlock(tokens, index) {
				scopes = append(scopes, lexicalScopeRange{Kind: "{", Start: item.Span.Start.Offset, End: end})
				scopeIndex = len(scopes) - 1
			}
			frames = append(frames, lexicalScopeFrame{Close: "}", Scope: scopeIndex})
			continue
		}
		if len(frames) == 0 || item.Lexeme != frames[len(frames)-1].Close {
			continue
		}
		frame := frames[len(frames)-1]
		frames = frames[:len(frames)-1]
		if frame.Scope >= 0 {
			scopes[frame.Scope].Closed = true
			scopes[frame.Scope].End = item.Span.End.Offset
		}
	}
	return scopes
}

func lexicalEndBlockOpener(name string) bool {
	switch name {
	case "case", "catch", "class", "def", "do", "enum", "fn", "if", "interface", "module", "record", "while":
		return true
	default:
		return false
	}
}

func lexicalBraceBlock(tokens []token.Token, index int) bool {
	next := nextSemanticToken(tokens, index+1)
	return next >= 0 && tokens[next].Lexeme == "|"
}

func innermostLexicalScope(scopes []lexicalScopeRange, offset int) lexicalScopeRange {
	result := scopes[0]
	for _, scope := range scopes[1:] {
		if scope.Start <= offset && offset <= scope.End && scope.End-scope.Start <= result.End-result.Start {
			result = scope
		}
	}
	return result
}

type initializerState uint8

const (
	readingInitializer initializerState = iota + 1
	interruptedInitializer
)

// A local becomes visible after its initializer. Track the active := in
// each argument, collection and block so a continued value can still read
// an outer binding. A new statement inside an unclosed argument or
// collection leaves the local's type unknown, but still hides that binding.
func activeInitializers(tokens []token.Token, scopes []lexicalScopeRange, cursor int) map[int]initializerState {
	type frame struct {
		operator int
		group    bool
	}
	active := []frame{{operator: -1}}
	states := make(map[int]initializerState)
	nextScope := 1
	for index, item := range tokens {
		start := item.Span.Start.Offset
		if start >= cursor {
			break
		}
		if item.Kind == token.String || item.Kind == token.Comment {
			continue
		}
		top := &active[len(active)-1]
		if nextScope < len(scopes) && scopes[nextScope].Start == start {
			kind := scopes[nextScope].Kind
			nextScope++
			if kind != "" {
				active = append(active, frame{operator: -1})
			} else {
				top.operator = -1 // next branch of if or case
			}
			continue
		}

		if statementBoundary(item) {
			// A statement inside a block belongs to that block.
			for i := len(active) - 1; i > 0 && active[i].group; i-- {
				parent := &active[i-1]
				if parent.operator >= 0 {
					states[tokens[parent.operator].Span.Start.Offset] = interruptedInitializer
					parent.operator = -1
				}
			}
		}
		switch {
		case item.Lexeme == ":=":
			top.operator = index
		case item.Kind == token.Newline || item.Lexeme == ";":
			if op := top.operator; op >= 0 {
				if item.Kind == token.Newline && parser.ContinuesExpression(tokens[op+1:index]) {
					continue
				}
				if previousSemanticToken(tokens, index-1) == op {
					states[tokens[op].Span.Start.Offset] = interruptedInitializer
				}
				top.operator = -1
			}
		case item.Lexeme == "(" || item.Lexeme == "[" || item.Lexeme == "{":
			active = append(active, frame{operator: -1, group: true})
		case item.Lexeme == ")" || item.Lexeme == "]" || item.Lexeme == "}" || item.Lexeme == "end":
			if len(active) > 1 {
				active = active[:len(active)-1]
			}
		}
	}
	for _, entry := range active {
		if entry.operator >= 0 {
			states[tokens[entry.operator].Span.Start.Offset] = readingInitializer
		}
	}
	return states
}

func statementBoundary(item token.Token) bool {
	return item.Kind != token.String && (assignmentOperator(item.Lexeme) || item.Lexeme == "return" || item.Lexeme == ";")
}

type lexicalAssignment struct {
	operator   int
	annotation types.Type
}

// Work from each := so that a type name cannot become a second binding,
// even if the annotation is still missing a closing >. Both callers pass
// significant tokens. Key by byte offset for use with the original stream.
func lexicalAssignments(tokens []token.Token, initializers map[int]initializerState) map[int]lexicalAssignment {
	bindings := make(map[int]lexicalAssignment)
	for op, item := range tokens {
		if item.Lexeme != ":=" || op == 0 || initializers[item.Span.Start.Offset] == readingInitializer {
			continue
		}
		name := op - 1
		if tokens[name].Span.End.Line != item.Span.Start.Line {
			continue
		}
		var typ types.Type
		if colon := localAnnotationColon(tokens[:op]); colon > 0 {
			var ok bool
			typ, ok = completionType(parser.ExpandGenericClosers(tokens[colon+1 : op]))
			if !ok {
				// The binding still shadows an outer name while its type is incomplete.
				typ = types.Type{Kind: types.Invalid}
			}
			name = colon - 1
		}
		if initializers[item.Span.Start.Offset] == interruptedInitializer {
			typ = types.Type{Kind: types.Invalid}
		}
		if tokens[name].Kind == token.Identifier {
			bindings[tokens[name].Span.Start.Offset] = lexicalAssignment{operator: op, annotation: typ}
		}
	}
	return bindings
}

func localAnnotationColon(left []token.Token) int {
	for i := len(left) - 1; i > 0; i-- {
		switch left[i].Lexeme {
		case ":":
			return i
		case ")":
			// Parameter lists in function types can span multiple lines.
			i = matchingCallOpen(left, i)
			if i <= 0 {
				return -1
			}
		case ";", ":=", "(", "{", "}", "do", "catch":
			return -1
		}
		if left[i-1].Span.End.Line < left[i].Span.Start.Line && !parser.ContinuesExpression(left[:i]) {
			break
		}
	}
	return -1
}

func lexicalParameterDeclaration(tokens []token.Token, index int) bool {
	if next := nextSemanticToken(tokens, index+1); next < 0 || tokens[next].Lexeme != ":" {
		return false
	}
	depth := 0
	for previous := index - 1; previous >= 0; previous-- {
		switch tokens[previous].Lexeme {
		case ")":
			depth++
		case "(":
			if depth > 0 {
				depth--
				continue
			}
			return declarationParameterList(tokens, previous)
		}
	}
	return false
}

func lexicalBlockDeclaration(tokens []token.Token, index int) bool {
	left := previousSemanticToken(tokens, index-1)
	for left >= 0 && tokens[left].Kind != token.Newline && tokens[left].Lexeme != "|" {
		left = previousSemanticToken(tokens, left-1)
	}
	if left < 0 || tokens[left].Lexeme != "|" {
		return false
	}
	// Bitwise expressions and union types also use vertical bars.
	opener := previousSemanticToken(tokens, left-1)
	if opener < 0 || tokens[opener].Lexeme != "{" && tokens[opener].Lexeme != "do" && tokens[opener].Lexeme != "catch" {
		return false
	}
	right := nextSemanticToken(tokens, index+1)
	for right >= 0 && right < len(tokens) && tokens[right].Kind != token.Newline && tokens[right].Lexeme != "|" {
		right = nextSemanticToken(tokens, right+1)
	}
	return right >= 0 && right < len(tokens) && tokens[right].Lexeme == "|"
}

func previousSemanticToken(tokens []token.Token, index int) int {
	for index >= 0 {
		if tokens[index].Kind != token.Comment {
			return index
		}
		index--
	}
	return -1
}

func nextSemanticToken(tokens []token.Token, index int) int {
	for index < len(tokens) {
		if tokens[index].Kind != token.Comment {
			return index
		}
		index++
	}
	return -1
}

// Read through a declaration's annotation or initializer, but keep a use
// inside its own lexical scope even when the closing brace is on this line.
func semanticCursor(tokens []token.Token, item token.Token) int {
	offset := item.Span.End.Offset
	i := sort.Search(len(tokens), func(i int) bool { return tokens[i].Span.Start.Offset >= offset })
	if i == len(tokens) || tokens[i].Lexeme != ":" && tokens[i].Lexeme != ":=" {
		return offset
	}
	for _, next := range tokens[i:] {
		if next.Kind == token.Newline || next.Kind == token.EOF || next.Lexeme == ";" {
			return next.Span.Start.Offset
		}
	}
	return offset
}

func semanticSymbol(item token.Token, source string, readUntil int, context Context) (Symbol, bool) {
	name := item.Lexeme
	lexical, _ := lexicalSymbolsAt(source, item.Span.End.Offset, readUntil, context)
	if symbol, ok := symbolLookup(lexical, context)(name); ok {
		return symbol, symbol.Type.Kind != types.Invalid
	}
	if detail, keyword := keywordDetails[name]; keyword {
		return Symbol{Name: name, Kind: CompletionKeyword, Detail: detail}, true
	}
	return Symbol{}, false
}

func semanticDetail(symbol Symbol) string {
	switch symbol.Kind {
	case CompletionVariable, CompletionParameter, CompletionConstant, CompletionField:
		if symbol.Type.Kind != "" {
			return symbol.Name + ": " + displayType(symbol.Type)
		}
	case CompletionType:
		if symbol.Detail == "built-in type" {
			return "type " + symbol.Name
		}
	}
	if symbol.Detail != "" {
		return symbol.Detail
	}
	if symbol.Type.Kind != "" {
		return symbol.Type.String()
	}
	return symbol.Name
}

// A new statement cannot be an argument to an unfinished call. A
// declaration inside a completed block belongs to that block instead.
func inCallArguments(tokens []token.Token) bool {
	if unclosedDelimiter(tokens, "[", "]") >= 0 || unclosedDelimiter(tokens, "{", "}") >= 0 {
		return false
	}
	var scopes []lexicalScopeRange
	for _, item := range tokens {
		if !statementBoundary(item) {
			continue
		}
		if scopes == nil {
			scopes = lexicalScopeRanges(tokens)
		}
		if !innermostLexicalScope(scopes, item.Span.Start.Offset).Closed {
			return false
		}
	}
	return true
}

func activeCallParameter(call *CallInfo, arguments [][]token.Token) int {
	if call == nil || len(call.Parameters) == 0 || len(arguments) == 0 {
		return 0
	}
	currentKeyword, _ := completionKeywordArgument(arguments[len(arguments)-1])
	if currentKeyword != "" {
		for index, parameter := range call.Parameters {
			if parameter.Keyword && parameter.Name == currentKeyword {
				return index
			}
		}
	}

	position := 0
	used := make(map[string]bool)
	for _, argument := range arguments[:len(arguments)-1] {
		if keyword, _ := completionKeywordArgument(argument); keyword != "" {
			used[keyword] = true
		} else {
			position++
		}
	}
	positional := 0
	for index, parameter := range call.Parameters {
		if parameter.Keyword {
			continue
		}
		if positional == position {
			return index
		}
		positional++
	}
	// At the comma after a named field, show the next unused field.
	// A partial name can select a later parameter before the colon.
	prefix := ""
	if current := arguments[len(arguments)-1]; len(current) == 1 && current[0].Kind == token.Identifier {
		prefix = current[0].Lexeme
	}
	next := -1
	for i, parameter := range call.Parameters {
		if !parameter.Keyword || used[parameter.Name] {
			continue
		}
		if strings.HasPrefix(parameter.Name, prefix) {
			return i
		}
		if next < 0 {
			next = i
		}
	}
	if next >= 0 {
		return next
	}
	return min(position, len(call.Parameters)-1)
}
