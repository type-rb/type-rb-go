package languageservice

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/stdlib"
	"github.com/type-rb/type-rb-go/internal/stringliteral"
	"github.com/type-rb/type-rb-go/internal/token"
	"github.com/type-rb/type-rb-go/internal/types"
)

var keywordDetails = map[string]string{
	"alias":      "declare a transparent type alias",
	"break":      "exit the current loop",
	"case":       "dispatch on an enum",
	"catch":      "recover from a Result error",
	"class":      "declare a reference type",
	"def":        "declare a function or method",
	"do":         "start an iterator block",
	"else":       "add a fallback branch",
	"elsif":      "add a conditional branch",
	"end":        "close a block",
	"enum":       "declare a closed nominal type",
	"false":      "Boolean literal",
	"fn":         "create a typed function value",
	"if":         "start a conditional",
	"implements": "declare implemented interfaces",
	"import":     "import a package",
	"interface":  "declare required methods",
	"module":     "group declarations",
	"mut":        "declare a mutable binding",
	"newtype":    "declare a nominal representation type",
	"next":       "continue the current loop",
	"nil":        "empty value",
	"readonly":   "declare a readonly field",
	"record":     "declare a data value",
	"return":     "return from a function",
	"self":       "current class or instance",
	"then":       "separate a condition from its branch",
	"true":       "Boolean literal",
	"try":        "propagate a Result error",
	"when":       "handle an enum member",
	"while":      "start a loop",
}

var builtInTypes = []string{
	"Any", "Array", "Boolean", "Bytes", "Float", "Hash", "Integer", "Iterable", "Range", "String", "StringBuilder",
}

func Complete(request CompletionRequest) []CompletionItem {
	if request.Cursor < 0 || request.Cursor > len(request.Source) {
		return nil
	}
	var callRequest CompletionRequest
	if !request.ImportPathOnly {
		// An unsubmitted REPL buffer may already contain an import added by
		// another completion. Honor that binding along with checked submissions.
		request.Context = WithVisibleImports(request.Context, request.Candidates, request.Source)
		request.Context = withSourceDeclarations(request.Context, request.Source, request.Cursor, request.Mode)
	}
	// Resolve both the callee and its arguments in the active interpolation.
	// A constrained literal can still offer values inside a quoted argument.
	var region cursorRegion
	request.Source, region = request.Context.cursorSource(request.Source, request.Cursor)
	if region == cursorSymbol {
		return nil
	}
	if !request.ImportPathOnly {
		callRequest = withCallArgumentCandidate(request)
		if items, ok := completeConstrainedArguments(callRequest); ok {
			return items
		}
	}
	if region == cursorText {
		return nil
	}
	replacement := completionRange(request.Source, request.Cursor)
	if request.Context.literalNames[replacement.Start] || request.Context.symbolStart(request.Source[:replacement.Start]) {
		return nil
	}
	if items, active := completeExplicitImport(request, replacement); active || request.ImportPathOnly {
		return items
	}
	prefix := request.Source[replacement.Start:request.Cursor]
	typePosition := typeCompletionPosition(request.Source, replacement.Start)

	if marker, receiver := memberReceiver(request.Source, replacement.Start); marker != "" {
		if strings.HasPrefix(receiver, ":") {
			typePosition = false
		}
		if typePosition && marker != "::" {
			return nil
		}
		request.Context = memberCandidateContext(request, receiver)
		members := completeMembers(receiver, marker, request, replacement)
		if typePosition {
			members = slices.DeleteFunc(members, func(item CompletionItem) bool {
				return item.Kind != CompletionType
			})
		}
		return filterCompletions(members, prefix)
	}

	byName := map[string]Symbol{}
	candidateSymbols := []Symbol{}
	lexical, localNames := lexicalSymbolsWithLocals(request.Source, request.Cursor, request.Context)
	for _, symbol := range lexical {
		byName[symbol.Name] = symbol
	}
	if len(request.Candidates.Symbols) > 0 {
		visible, imports := sourceVisibility(request.Source)
		for _, symbol := range request.Candidates.Symbols {
			if imports.localName(symbol) != "" {
				continue
			}
			if !strings.HasPrefix(symbol.Name, prefix) || visible[symbol.Name] || localNames[symbol.Name] {
				continue
			}
			if _, checked := byName[symbol.Name]; checked && !request.RepairImports {
				continue
			}
			// A current-source import or declaration keeps its checked symbol.
			// Otherwise the candidate replaces a stale checked symbol so accepting
			// completion restores the missing import.
			if request.RepairImports {
				delete(byName, symbol.Name)
			}
			candidateSymbols = append(candidateSymbols, symbol)
		}
	}
	for _, name := range builtInTypes {
		byName[name] = Symbol{Name: name, Kind: CompletionType, Detail: "built-in type", Type: types.FromName(name)}
	}
	byName["puts"] = Symbol{Name: "puts", Kind: CompletionFunction, Detail: "puts(value: Any)", Type: types.FromName("Void"), Call: &CallInfo{
		ParameterCount: 1, Parameters: []CallParameter{{Name: "value", Label: "value: Any"}},
	}}
	for name, detail := range keywordDetails {
		if _, exists := byName[name]; !exists {
			byName[name] = Symbol{Name: name, Kind: CompletionKeyword, Detail: detail}
		}
	}

	capacity := len(byName)
	if prefix != "" {
		capacity = 16
	}
	items := make([]CompletionItem, 0, capacity)
	if !typePosition {
		items = append(items, argumentLabels(callRequest, replacement)...)
	}
	add := func(symbol Symbol) {
		if symbol.Type.Kind == types.Invalid || !strings.HasPrefix(symbol.Name, prefix) {
			return
		}
		if !typePosition || symbol.Kind == CompletionType {
			items = append(items, completionFromSymbol(symbol, replacement, request.Source))
			return
		}
		// Qualify each nested type with the module's local name and
		// preserve the import for the owning module.
		if prefix == "" || symbol.Kind != CompletionModule {
			return
		}
		for _, nested := range symbol.Members {
			if nested.Kind != CompletionType {
				continue
			}
			nested.Name = symbol.Name + "::" + nested.Name
			nested.Import = symbol.Import
			if strings.HasPrefix(request.Source[replacement.End:], "::") {
				nested.Name, nested.Detail = symbol.Name, symbol.Detail
				items = append(items, completionFromSymbol(nested, replacement, request.Source))
				return
			}
			items = append(items, completionFromSymbol(nested, replacement, request.Source))
		}
	}
	for _, symbol := range byName {
		add(symbol)
	}
	for _, symbol := range candidateSymbols {
		if _, shadowed := byName[symbol.Name]; !shadowed {
			add(symbol)
		}
	}
	return filterCompletions(items, prefix)
}

// withCallArgumentCandidate makes only the direct callee candidate available
// to the early literal/reference completion paths. The full candidate set must
// not become part of checked expression resolution.
func withCallArgumentCandidate(request CompletionRequest) CompletionRequest {
	if len(request.Candidates.Symbols) == 0 {
		return request
	}
	tokens, _ := lexer.Lex([]byte(request.Source[:request.Cursor]))
	significant := completionTokens(tokens)
	open := innermostOpenCall(significant)
	if open < 1 || significant[open-1].Kind != token.Identifier {
		return request
	}
	if open >= 3 && (significant[open-2].Lexeme == "." || significant[open-2].Lexeme == "&.") {
		return request
	}
	name := significant[open-1].Lexeme
	var candidate Symbol
	found := false
	for _, symbol := range request.Candidates.Symbols {
		if symbol.Name == name && symbol.Call != nil {
			candidate = symbol
			found = true
			break
		}
	}
	if !found || sourceVisibleNames(request.Source)[name] {
		return request
	}
	_, localNames := lexicalSymbolsWithLocals(request.Source, request.Cursor, request.Context)
	if localNames[name] {
		return request
	}

	result := request.Context
	result.Symbols = append([]Symbol(nil), request.Context.Symbols...)
	for index, current := range result.Symbols {
		if current.Name != name {
			continue
		}
		if !request.RepairImports {
			return request
		}
		result.Symbols[index] = candidate
		request.Context = result
		return request
	}
	result.Symbols = append(result.Symbols, candidate)
	request.Context = result
	return request
}

func memberCandidateContext(request CompletionRequest, receiver string) Context {
	current, candidates, source := request.Context, request.Candidates, request.Source
	tokens, _ := lexer.Lex([]byte(receiver))
	name := ""
	for _, item := range tokens {
		if item.Kind == token.Identifier {
			name = item.Lexeme
			break
		}
	}
	if name == "" {
		return current
	}
	// A parameter, earlier assignment or block binding can get its type
	// from a different name. Only admit declarations actually spelled in
	// the source. A return type hidden inside another package needs no edit.
	names := map[string]bool{}
	raw, _ := lexer.Lex([]byte(source))
	for _, item := range raw {
		if item.Kind == token.Identifier {
			names[item.Lexeme] = true
		}
	}
	var relevant Context
	for _, candidate := range candidates.Symbols {
		if candidate.Name == name || names[candidate.Name] && (candidate.Kind == CompletionType || candidate.Kind == CompletionModule) {
			relevant.Symbols = append(relevant.Symbols, candidate)
		}
	}
	// The checked project table also contains types from other modules.
	// An alias, two competing origins or a lexical type parameter must
	// never leak those members through an unbound spelling.
	hidden := map[string]bool{}
	if len(relevant.Symbols)+len(candidates.ExplicitImports) > 0 {
		visible, imports := sourceVisibility(source)
		if request.RepairImports {
			current = mergeImportBindings(current, relevant, visible, imports, true)
		} else {
			current = MergeContexts(current, mergeImportBindings(Context{}, relevant, visible, imports, true))
		}
		for _, symbol := range relevant.Symbols {
			if local := imports.localName(symbol); local != "" && local != symbol.Name && !visible[symbol.Name] {
				hidden[symbol.Name] = true
			}
		}
		for _, symbol := range candidates.ExplicitImports {
			if imports.localName(symbol) == symbol.Name {
				visible[symbol.Name] = true
			}
		}
		for _, symbol := range candidates.ExplicitImports {
			if names[symbol.Name] && !visible[symbol.Name] && (request.RepairImports || visibleType(current, symbol.Name).Name == "") {
				hidden[symbol.Name] = true
			}
		}
	}
	if strings.Contains(source, "<") {
		lexical, locals := lexicalSymbolsWithLocals(source, request.Cursor, current)
		for _, symbol := range lexical {
			if symbol.Kind == CompletionType && locals[symbol.Name] {
				hidden[symbol.Name] = true
			}
		}
	}
	return withoutHiddenTypes(current, hidden)
}

func typeCompletionPosition(source string, wordStart int) bool {
	tokens, _ := lexer.Lex([]byte(source[:wordStart]))
	significant := completionTokens(tokens)
	// Determine the position at the root of a qualified spelling. A
	// module can provide both value calls and nested type declarations.
	for len(significant) >= 2 && significant[len(significant)-2].Kind == token.Identifier {
		separator := significant[len(significant)-1].Lexeme
		if separator != "::" && separator != "." && separator != "&." {
			break
		}
		significant = significant[:len(significant)-2]
	}
	if len(significant) == 0 {
		return false
	}
	last := significant[len(significant)-1].Lexeme
	switch last {
	case "implements", "->":
		return true
	case "|":
		// A closing block-parameter pipe starts the body, not a union.
		for i := len(significant) - 2; i > 0; i-- {
			switch significant[i].Lexeme {
			case "|":
				previous := significant[i-1].Lexeme
				return previous != "do" && previous != "{" && previous != "catch"
			case ",":
			default:
				if significant[i].Kind != token.Identifier {
					return true
				}
			}
		}
		return true
	case "=":
		return currentLineStartsWith(significant, "alias") || currentLineStartsWith(significant, "newtype")
	case ":":
		if unclosedDelimiter(significant, "{", "}") >= 0 {
			return false
		}
		open := unclosedDelimiter(significant, "(", ")")
		if open < 0 {
			// In a conditional the colon introduces another expression.
			// Predicate names include their suffix in the identifier token.
			for i := len(significant) - 2; i >= 0 && significant[i].Span.End.Line == significant[len(significant)-1].Span.Start.Line; i-- {
				switch significant[i].Lexeme {
				case "?":
					return false
				case ":=", "=":
					return true
				}
			}
			return true
		}
		return declarationParameterList(significant, open)
	case "<", ",":
		return unclosedTypeArguments(significant)
	default:
		return false
	}
}

func currentLineStartsWith(tokens []token.Token, lexeme string) bool {
	for index := len(tokens) - 1; index >= 0; index-- {
		if index > 0 && tokens[index-1].Span.End.Line < tokens[index].Span.Start.Line {
			return tokens[index].Lexeme == lexeme
		}
	}
	return len(tokens) > 0 && tokens[0].Lexeme == lexeme
}

func unclosedDelimiter(tokens []token.Token, opening, closing string) int {
	depth := 0
	for index := len(tokens) - 1; index >= 0; index-- {
		switch tokens[index].Lexeme {
		case closing:
			depth++
		case opening:
			if depth == 0 {
				return index
			}
			depth--
		}
	}
	return -1
}

func declarationParameterList(tokens []token.Token, open int) bool {
	name := open - 1
	if name < 0 {
		return false
	}
	if tokens[name].Lexeme == "fn" {
		return true
	}
	if tokens[name].Lexeme == ">" {
		name--
		for name > 0 && tokens[name].Lexeme != "<" {
			if tokens[name].Kind != token.Identifier && tokens[name].Lexeme != "," {
				return false
			}
			name--
		}
		name--
	}
	return name >= 1 && tokens[name].Kind == token.Identifier &&
		(tokens[name-1].Lexeme == "def" ||
			name >= 3 && tokens[name-1].Lexeme == "." && tokens[name-2].Lexeme == "self" && tokens[name-3].Lexeme == "def")
}

func unclosedTypeArguments(tokens []token.Token) bool {
	depth, groups := 0, 0
	for index := len(tokens) - 1; index >= 0; index-- {
		op := tokens[index].Lexeme
		switch op {
		case ")", "]", "}":
			groups++
		case "(", "[", "{":
			if groups == 0 {
				return false
			}
			groups--
			continue
		}
		if groups != 0 {
			continue
		}
		switch op {
		case ">", ">>":
			depth += len(op)
		case "<":
			if depth > 0 {
				depth--
				continue
			}
			if index == 0 || tokens[index-1].Kind != token.Identifier {
				return false
			}
			// A spaced comparison such as Limit < n at the start of a
			// call argument leaves the following slot open for a value.
			if index >= 2 && (tokens[index-2].Lexeme == "(" || tokens[index-2].Lexeme == ",") &&
				tokens[index-1].Span.End.Offset < tokens[index].Span.Start.Offset {
				return false
			}
			name := tokens[index-1].Lexeme
			first, _ := utf8.DecodeRuneInString(name)
			return unicode.IsUpper(first) || slices.Contains(builtInTypes, name)
		}
	}
	return false
}

func completeConstrainedArguments(request CompletionRequest) ([]CompletionItem, bool) {
	tokens, _ := lexer.Lex([]byte(request.Source[:request.Cursor]))
	if inComment(tokens) {
		return nil, true
	}
	significant := completionTokens(tokens)
	open := innermostOpenCall(significant)
	if open < 1 {
		return nil, false
	}
	if patternCall(significant, open) {
		replacement := completionRange(request.Source, request.Cursor)
		return filterCompletions(argumentLabels(request, replacement), request.Source[replacement.Start:request.Cursor]), true
	}
	call, ok := completionCallSymbol(significant, open, request)
	if !ok || call.Call == nil {
		return nil, false
	}
	arguments := splitCompletionArguments(significant[open+1:])
	position := len(arguments) - 1
	current := arguments[position]
	keyword, valueTokens := completionKeywordArgument(current)
	values := callLiteralValues(call.Call, position, keyword, arguments[:position])
	literalArrays, literalArrayElements := callLiteralArrayValues(call.Call, position, keyword)
	if len(values) == 0 && (len(literalArrays) > 0 || len(literalArrayElements) > 0) {
		items, active := completeLiteralArrayArgument(request, call.Name, valueTokens, literalArrays, literalArrayElements)
		if active {
			return items, true
		}
	}
	if len(values) == 0 {
		return nil, false
	}
	prefix, replacement, before, after, active := literalCompletionContext(request.Source, request.Cursor, valueTokens, keyword != "")
	if !active {
		return nil, false
	}
	items := make([]CompletionItem, 0, len(values))
	for _, value := range values {
		items = append(items, CompletionItem{
			Label: value, InsertText: before + value + after, Kind: CompletionValue,
			Detail: call.Name + "() literal", Replacement: replacement,
		})
	}
	return filterCompletions(items, prefix), true
}

func callLiteralArrayValues(call *CallInfo, position int, keyword string) ([][]string, []string) {
	if keyword != "" {
		for _, parameter := range call.Parameters {
			if parameter.Keyword && parameter.Name == keyword {
				return parameter.LiteralArrays, parameter.LiteralArrayElements
			}
		}
		return nil, nil
	}
	positional := 0
	for _, parameter := range call.Parameters {
		if parameter.Keyword {
			continue
		}
		if positional == position {
			return parameter.LiteralArrays, parameter.LiteralArrayElements
		}
		positional++
	}
	return nil, nil
}

func completeLiteralArrayArgument(request CompletionRequest, callName string, tokens []token.Token, exact [][]string, elements []string) ([]CompletionItem, bool) {
	if len(tokens) == 0 {
		arrays := exact
		if len(arrays) == 0 {
			arrays = make([][]string, len(elements))
			for index, element := range elements {
				arrays[index] = []string{element}
			}
		}
		items := make([]CompletionItem, 0, len(arrays))
		for _, array := range arrays {
			labels := make([]string, len(array))
			for index, value := range array {
				labels[index] = ":" + value
			}
			value := "[" + strings.Join(labels, ", ") + "]"
			items = append(items, CompletionItem{
				Label: value, InsertText: value, Kind: CompletionValue, Detail: callName + "() literal array",
				Replacement: OffsetRange{Start: request.Cursor, End: request.Cursor},
			})
		}
		return items, true
	}
	if tokens[0].Lexeme != "[" {
		return nil, false
	}
	parts := splitCompletionArguments(tokens[1:])
	current := parts[len(parts)-1]
	completed := make([]string, 0, len(parts)-1)
	for _, part := range parts[:len(parts)-1] {
		value, ok := completionArgumentLiteral(part)
		if !ok {
			return nil, false
		}
		completed = append(completed, value)
	}
	allowed := map[string]bool{}
	if len(exact) > 0 {
		for _, candidate := range exact {
			if len(candidate) <= len(completed) || !slices.Equal(candidate[:len(completed)], completed) {
				continue
			}
			allowed[candidate[len(completed)]] = true
		}
	} else {
		for _, candidate := range elements {
			if !slices.Contains(completed, candidate) {
				allowed[candidate] = true
			}
		}
	}
	if len(allowed) == 0 {
		return nil, false
	}
	prefix, replacement, before, after, active := literalCompletionContext(request.Source, request.Cursor, current, true)
	if !active {
		return nil, false
	}
	items := make([]CompletionItem, 0, len(allowed))
	for value := range allowed {
		items = append(items, CompletionItem{
			Label: value, InsertText: before + value + after, Kind: CompletionValue,
			Detail: callName + "() literal array element", Replacement: replacement,
		})
	}
	return filterCompletions(items, prefix), true
}

func inComment(tokens []token.Token) bool {
	// The lexer always appends EOF, even for an incomplete prefix.
	return len(tokens) >= 2 && tokens[len(tokens)-2].Kind == token.Comment
}

func completionTokens(tokens []token.Token) []token.Token {
	result := make([]token.Token, 0, len(tokens))
	for _, item := range tokens {
		if item.Kind == token.Comment || item.Kind == token.Newline || item.Kind == token.EOF {
			continue
		}
		result = append(result, item)
	}
	return result
}

func innermostOpenCall(tokens []token.Token) int {
	type opening struct {
		index  int
		lexeme string
	}
	stack := []opening{}
	for index, item := range tokens {
		switch item.Lexeme {
		case "(", "[", "{":
			stack = append(stack, opening{index: index, lexeme: item.Lexeme})
		case ")", "]", "}":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	for index := len(stack) - 1; index >= 0; index-- {
		if stack[index].lexeme == "(" {
			return stack[index].index
		}
	}
	return -1
}

func completionCallSymbol(tokens []token.Token, open int, request CompletionRequest) (Symbol, bool) {
	if patternCall(tokens, open) {
		return patternVariant(tokens, open, request)
	}
	callee := tokens[open-1]
	if callee.Lexeme == ">" || callee.Lexeme == ">>" {
		start := receiverTokenStart(tokens[:open])
		if request.Context.literalNames[tokens[start].Span.Start.Offset] {
			return Symbol{}, false
		}
		return resolveCompletionTokens(tokens[start:open], checkedSymbolLookup(request.Source, request.Cursor, request.Context), request.Context)
	}
	if callee.Kind != token.Identifier || request.Context.literalNames[callee.Span.Start.Offset] {
		return Symbol{}, false
	}
	lookup := checkedSymbolLookup(request.Source, request.Cursor, request.Context)
	if open < 3 || tokens[open-2].Lexeme != "." && tokens[open-2].Lexeme != "&." && tokens[open-2].Lexeme != "::" {
		return lookup(callee.Lexeme)
	}
	receiverEnd := tokens[open-2].Span.Start.Offset
	receiverStart := receiverStart(request.Source, receiverEnd)
	receiver, ok := resolveCompletionExpression(request.Source[receiverStart:receiverEnd], lookup, request.Context)
	if !ok {
		return Symbol{}, false
	}
	return completionAccess(receiver, tokens[open-2].Lexeme, callee.Lexeme, request.Context)
}

func checkedSymbolLookup(source string, cursor int, context Context) func(string) (Symbol, bool) {
	return symbolLookup(lexicalSymbols(source, cursor, context), context)
}

func symbolLookup(lexical []Symbol, context Context) func(string) (Symbol, bool) {
	return func(name string) (Symbol, bool) {
		for _, symbol := range lexical {
			if symbol.Name == name && (symbol.Kind == CompletionVariable || symbol.Kind == CompletionParameter || symbol.Kind == CompletionConstant || symbol.Kind == CompletionMethod || symbol.Kind == CompletionField || symbol.Name == "self") {
				return symbol, true
			}
		}
		for _, symbol := range context.Symbols {
			if symbol.Name == name {
				return symbol, true
			}
		}
		for _, symbol := range lexical {
			if symbol.Name == name {
				return symbol, true
			}
		}
		for _, builtIn := range builtInTypes {
			if builtIn == name {
				return Symbol{Name: name, Kind: CompletionType, Detail: "built-in type", Type: types.FromName(name)}, true
			}
		}
		if name == "puts" {
			return Symbol{
				Name: "puts", Kind: CompletionFunction, Detail: "puts(value: Any)", Type: types.FromName("Void"),
				Call: &CallInfo{ParameterCount: 1, Parameters: []CallParameter{{Name: "value", Label: "value: Any"}}},
			}, true
		}
		return Symbol{}, false
	}
}

func splitCompletionArguments(tokens []token.Token) [][]token.Token {
	return parser.SplitArguments(tokens)
}

func completionKeywordArgument(tokens []token.Token) (string, []token.Token) {
	if len(tokens) >= 2 && tokens[0].Kind == token.Identifier && tokens[1].Lexeme == ":" {
		return tokens[0].Lexeme, tokens[2:]
	}
	return "", tokens
}

func callLiteralValues(call *CallInfo, position int, keyword string, previous [][]token.Token) []string {
	allowed := map[string]bool{}
	if keyword != "" {
		for _, parameter := range call.Parameters {
			if parameter.Keyword && parameter.Name == keyword {
				for _, value := range parameter.LiteralValues {
					allowed[value] = true
				}
			}
		}
	} else if len(call.Alternatives) > 0 {
		for _, signature := range call.Alternatives {
			if position >= len(signature.Parameters) || !completionSignatureMatches(signature, previous) {
				continue
			}
			for _, value := range signature.Parameters[position].LiteralValues {
				allowed[value] = true
			}
		}
	} else {
		positional := 0
		for _, parameter := range call.Parameters {
			if parameter.Keyword {
				continue
			}
			if positional == position {
				for _, value := range parameter.LiteralValues {
					allowed[value] = true
				}
				break
			}
			positional++
		}
	}
	values := make([]string, 0, len(allowed))
	for value := range allowed {
		values = append(values, value)
	}
	sort.Strings(values)
	return values
}

func completionSignatureMatches(signature CallSignature, previous [][]token.Token) bool {
	for index, argument := range previous {
		if index >= len(signature.Parameters) {
			return false
		}
		constraints := signature.Parameters[index].LiteralValues
		if len(constraints) == 0 {
			continue
		}
		value, ok := completionArgumentLiteral(argument)
		if !ok {
			continue
		}
		matched := false
		for _, candidate := range constraints {
			matched = matched || candidate == value
		}
		if !matched {
			return false
		}
	}
	return true
}

func completionArgumentLiteral(tokens []token.Token) (string, bool) {
	_, tokens = completionKeywordArgument(tokens)
	if len(tokens) == 1 && tokens[0].Kind == token.String {
		value, err := stringliteral.Unquote(tokens[0].Lexeme)
		return value, err == nil
	}
	if len(tokens) == 2 && tokens[0].Lexeme == ":" && tokens[1].Kind == token.Identifier {
		return tokens[1].Lexeme, true
	}
	return "", false
}

func literalCompletionContext(source string, cursor int, tokens []token.Token, keyword bool) (string, OffsetRange, string, string, bool) {
	if len(tokens) == 0 {
		if keyword {
			return "", OffsetRange{Start: cursor, End: cursor}, ":", "", true
		}
		return "", OffsetRange{Start: cursor, End: cursor}, "\"", "\"", true
	}
	first := tokens[0]
	if first.Kind == token.String && len(first.Lexeme) > 0 {
		quote := first.Lexeme[0]
		if len(first.Lexeme) >= 2 && first.Lexeme[len(first.Lexeme)-1] == quote {
			return "", OffsetRange{}, "", "", false
		}
		start := first.Span.Start.Offset + 1
		end := cursor
		for end < len(source) && source[end] != quote {
			end++
		}
		after := string(quote)
		if end < len(source) && source[end] == quote {
			after = ""
		}
		return source[start:cursor], OffsetRange{Start: start, End: end}, "", after, true
	}
	if first.Lexeme == ":" {
		start := cursor
		if len(tokens) > 1 && tokens[1].Kind == token.Identifier {
			start = tokens[1].Span.Start.Offset
		}
		end := completionRange(source, cursor).End
		return source[start:cursor], OffsetRange{Start: start, End: end}, "", "", true
	}
	start := first.Span.Start.Offset
	end := completionRange(source, cursor).End
	before, after := "\"", "\""
	if keyword {
		before, after = ":", ""
	}
	return source[start:cursor], OffsetRange{Start: start, End: end}, before, after, true
}

func completeMembers(receiver, marker string, request CompletionRequest, replacement OffsetRange) []CompletionItem {
	return completionItems(memberSymbols(receiver, marker, request, replacement.Start), replacement, request.Source)
}

func memberSymbols(receiver, marker string, request CompletionRequest, at int) []Symbol {
	lookup := checkedSymbolLookup(request.Source, request.Cursor, request.Context)

	symbol, ok := resolveCompletionExpression(receiver, lookup, request.Context)
	if symbol.Type.Kind == types.Invalid {
		return nil
	}
	if ok && marker == "::" && symbol.Kind == CompletionType {
		raw, _ := lexer.Lex([]byte(request.Source[:at]))
		part := completionTokens(raw)
		if len(part) > 1 && part[len(part)-1].Lexeme == "::" {
			first := receiverTokenStart(part[:len(part)-1])
			if selector := patternSelector(part, first-1); len(selector) > 0 {
				symbol = specializePatternOwner(symbol, selector, lookup, request.Context)
			}
		}
	}
	compound := strings.HasPrefix(receiver, "(") && strings.ContainsAny(receiver, "?+-*/%<>=&|")
	// A lexical pass cannot know the result of every control expression,
	// anonymous function or access through self. Use the checked occurrence
	// where it is available, just as for a narrowed nullable binding.
	unresolved := !ok || symbol.Type.Kind == "" || symbol.Type.Kind == types.Any
	if (marker == "." || marker == "&.") && (unresolved || symbol.Type.Nullable || compound) {
		if typ, found := checkedExpressionAt(request.Source, request.Mode, at, true); found {
			symbol, ok = Symbol{Type: typ, Import: symbol.Import}, true
			if symbol.Import == nil {
				symbol.Import = receiverImport(typ, request.Context)
			}
		}
	}
	if ok {
		if marker == "&." {
			symbol.Type.Nullable = false
		}
		if marker == "::" || symbol.Kind == CompletionModule || symbol.Kind == CompletionType || (symbol.Kind == CompletionMethod || symbol.Name == "self") && len(symbol.Members) > 0 {
			members := slices.Clone(symbol.Members)
			if slices.ContainsFunc(members, func(member Symbol) bool { return member.Kind == CompletionEnumMember }) {
				members = slices.DeleteFunc(members, func(member Symbol) bool {
					return (marker == "::") != (member.Kind == CompletionEnumMember)
				})
			}
			return members
		}
		members := append([]Symbol(nil), symbol.Members...)
		if symbol.Type.Kind != "" {
			members = append(members, receiverMembers(symbol.Type, request.Context)...)
		}
		if symbol.Import != nil {
			for i := range members {
				members[i].Import = symbol.Import
			}
		}
		return members
	}
	return nil
}

func resolveCompletionExpression(source string, lookup func(string) (Symbol, bool), context Context) (Symbol, bool) {
	tokens, _ := lexer.Lex([]byte(source))
	return resolveCompletionTokens(completionTokens(tokens), lookup, context)
}

func resolveCompletionTokens(tokens []token.Token, lookup func(string) (Symbol, bool), context Context) (Symbol, bool) {
	if len(tokens) == 0 {
		return Symbol{}, false
	}
	var current Symbol
	var ok bool
	first := tokens[0]
	index := 1
	if first.Lexeme == "[" || first.Lexeme == "(" || first.Lexeme == "{" {
		close := completionMatchingClose(tokens, 0)
		if close < 0 {
			return Symbol{}, false
		}
		index = close + 1
		switch first.Lexeme {
		case "[", "{":
			current.Type = completionCollection(tokens[:index], lookup, context)
			ok = true
		case "(":
			inner := tokens[1:close]
			if slices.ContainsFunc(inner, func(t token.Token) bool { return t.Lexeme == ".." || t.Lexeme == "..." }) {
				var rangeText strings.Builder
				for _, t := range tokens[:index] {
					rangeText.WriteString(t.Lexeme)
				}
				current.Type, ok = integerRangeLiteralType(rangeText.String())
			} else {
				current, ok = resolveCompletionTokens(inner, lookup, context)
			}
		}
	} else if (first.Lexeme == "-" || first.Lexeme == "+") && len(tokens) > 1 && tokens[1].Kind == token.Number {
		current, ok = Symbol{Type: simpleTokenType(tokens[1])}, true
		index++
	} else if first.Lexeme == ":" && len(tokens) > 1 && (tokens[1].Kind == token.Identifier || tokens[1].Kind == token.String) {
		current, ok = Symbol{Type: types.FromName("String")}, true
		index++
	} else if scalar := simpleTokenType(first); scalar.Kind != "" {
		current, ok = Symbol{Name: first.Lexeme, Type: scalar}, true
	} else if first.Kind == token.Identifier {
		current, ok = lookup(first.Lexeme)
		if ok && current.Import == nil && current.Kind != CompletionType && current.Kind != CompletionModule {
			current.Import = receiverImport(current.Type, context)
		}
	}
	// Preserve a conflicting binding across grouping and chained calls.
	// Returning an unresolved receiver would retry the first binding.
	if !ok || current.Type.Kind == types.Invalid {
		return current, ok
	}
	for index < len(tokens) {
		if tokens[index].Span.Start.Line > tokens[index-1].Span.End.Line && tokens[index].Lexeme != "." && tokens[index].Lexeme != "&." {
			break
		}
		if tokens[index].Lexeme == "[" {
			close := completionMatchingClose(tokens, index)
			// A nullable receiver must first be narrowed. The checked
			// occurrence can still recover the type inside a guard.
			if close < 0 || current.Type.Nullable {
				return Symbol{}, false
			}
			required := current.Import
			switch t := current.Type; {
			case t.Kind == types.Array && len(t.Args) == 1:
				current = Symbol{Type: t.Args[0]}
			case t.Kind == types.Hash && len(t.Args) == 2:
				current = Symbol{Type: t.Args[1]}
			case t.Kind == types.String:
				current = Symbol{Type: types.FromName("String")}
			default:
				return Symbol{}, false
			}
			current.Import = required
			index = close + 1
			continue
		}
		if tokens[index].Lexeme == "<" && (current.Kind == CompletionType || current.Call != nil && len(current.Call.TypeParameters) > 0) {
			next := completionMatchingTypeClose(tokens, index)
			if next < 0 {
				return current, true
			}
			application := parser.ExpandGenericClosers(tokens[index+1 : next+1])
			arguments, parsed := completionTypeArguments(application[:len(application)-1])
			if !parsed {
				return Symbol{}, false
			}
			current, ok = applyTypeArguments(current, arguments, context)
			if !ok {
				return Symbol{}, false
			}
			index = next + 1
			continue
		}
		if tokens[index].Lexeme == "(" {
			next := completionMatchingClose(tokens, index)
			if next < 0 {
				return current, true
			}
			if current.Call == nil && !current.Type.Nullable {
				if _, result, callable := types.FunctionSignature(current.Type); callable {
					current = Symbol{Type: result, Import: current.Import}
				}
			}
			if current.Call != nil && current.Call.iteration == "reduce" {
				current = specializeReduce(current, tokens[index+1:next], lookup, context)
			}
			index = next + 1
			continue
		}
		if tokens[index].Lexeme == "{" && current.Call != nil && current.Call.iteration != "" {
			next := completionMatchingClose(tokens, index)
			if next < 0 {
				return Symbol{}, false
			}
			current, ok = iterationResult(current, tokens[index+1:next], lookup, context)
			if !ok {
				return Symbol{}, false
			}
			index = next + 1
			continue
		}
		if tokens[index].Lexeme == "?" {
			// An unverified conditional has no result type yet. Do not
			// offer the condition's methods for the entire expression.
			return Symbol{}, false
		}
		if tokens[index].Lexeme != "." && tokens[index].Lexeme != "&." && tokens[index].Lexeme != "::" {
			break
		}
		if index+1 >= len(tokens) || tokens[index+1].Kind != token.Identifier {
			return Symbol{}, false
		}
		current, ok = completionAccess(current, tokens[index].Lexeme, tokens[index+1].Lexeme, context)
		if !ok {
			return Symbol{}, false
		}
		index += 2
	}
	return current, true
}

func completionMatchingClose(tokens []token.Token, open int) int {
	depth := 0
	for index := open; index < len(tokens); index++ {
		switch tokens[index].Lexeme {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
			if depth == 0 {
				return index
			}
		}
	}
	return -1
}

func completionMatchingTypeClose(tokens []token.Token, open int) int {
	depth := 0
	for index := open; index < len(tokens); index++ {
		switch tokens[index].Lexeme {
		case "<":
			depth++
		case ">", ">>":
			depth -= len(tokens[index].Lexeme)
			if depth == 0 {
				return index
			}
		}
	}
	return -1
}

func completionTypeArguments(tokens []token.Token) ([]types.Type, bool) {
	parts := splitCompletionTypeArguments(tokens)
	result := make([]types.Type, 0, len(parts))
	for _, part := range parts {
		argument, ok := completionType(part)
		if !ok {
			return nil, false
		}
		result = append(result, argument)
	}
	return result, len(result) > 0
}

func splitCompletionTypeArguments(tokens []token.Token) [][]token.Token {
	result := [][]token.Token{{}}
	depth := 0
	for _, item := range tokens {
		switch item.Lexeme {
		case "<", "(", "[", "{":
			depth++
		case ">", ")", "]", "}":
			if depth > 0 {
				depth--
			}
		case ",":
			if depth == 0 {
				result = append(result, []token.Token{})
				continue
			}
		}
		result[len(result)-1] = append(result[len(result)-1], item)
	}
	return result
}

func completionType(tokens []token.Token) (types.Type, bool) {
	if len(tokens) == 0 {
		return types.Type{}, false
	}
	if tokens[0].Lexeme == "(" {
		close := completionMatchingClose(tokens, 0)
		if close < 1 || close+2 >= len(tokens) || tokens[close+1].Lexeme != "->" {
			return types.Type{}, false
		}
		var params []types.Type
		if close > 1 {
			parsed, ok := completionTypeArguments(tokens[1:close])
			if !ok {
				return types.Type{}, false
			}
			params = parsed
		}
		result, ok := completionType(tokens[close+2:])
		if !ok {
			return types.Type{}, false
		}
		return types.FunctionOf(params, result), true
	}
	nullable := tokens[len(tokens)-1].Lexeme == "?"
	if nullable {
		tokens = tokens[:len(tokens)-1]
	}
	depth := 0
	unionStart := 0
	var alternatives []types.Type
	for index, item := range tokens {
		switch item.Lexeme {
		case "<", "(", "[", "{":
			depth++
		case ">", ")", "]", "}":
			depth--
		case "|":
			if depth == 0 {
				alternative, ok := completionType(tokens[unionStart:index])
				if !ok {
					return types.Type{}, false
				}
				alternatives = append(alternatives, alternative)
				unionStart = index + 1
			}
		}
	}
	if len(alternatives) > 0 {
		last, ok := completionType(tokens[unionStart:])
		if !ok {
			return types.Type{}, false
		}
		result := types.UnionOf(append(alternatives, last)...)
		result.Nullable = nullable
		return result, true
	}
	if len(tokens) == 0 || tokens[0].Kind != token.Identifier && tokens[0].Kind != token.String && tokens[0].Kind != token.Number {
		return types.Type{}, false
	}
	array := len(tokens) > 2 && tokens[len(tokens)-2].Lexeme == "[" && tokens[len(tokens)-1].Lexeme == "]"
	if array {
		tokens = tokens[:len(tokens)-2]
	}
	name := tokens[0].Lexeme
	index := 1
	for index+1 < len(tokens) && tokens[index].Lexeme == "::" && tokens[index+1].Kind == token.Identifier {
		name += "::" + tokens[index+1].Lexeme
		index += 2
	}
	result := types.FromName(name)
	if index < len(tokens) {
		if tokens[index].Lexeme != "<" {
			return types.Type{}, false
		}
		close := completionMatchingTypeClose(tokens, index)
		if close != len(tokens)-1 {
			return types.Type{}, false
		}
		arguments, ok := completionTypeArguments(tokens[index+1 : close])
		if !ok {
			return types.Type{}, false
		}
		result.Args = arguments
	}
	result.Nullable = nullable
	if array {
		result = types.Type{Kind: types.Array, Name: "Array", Args: []types.Type{result}, Nullable: nullable}
	}
	return result, true
}

// A safe call checks the underlying type and widens only its result.
func completionAccess(receiver Symbol, marker, name string, context Context) (Symbol, bool) {
	safe := marker == "&." && receiver.Type.Nullable
	if safe {
		receiver.Type.Nullable = false
	}
	member, ok := completionMember(receiver, name, context)
	if ok && receiver.Import != nil {
		member.Import = receiver.Import
	}
	if safe && ok && member.Type.Kind != types.Void {
		member.Type.Nullable = true
	}
	return member, ok
}

func completionMember(receiver Symbol, name string, context Context) (Symbol, bool) {
	if len(receiver.Members) > 0 {
		for _, member := range receiver.Members {
			if member.Name == name {
				return member, true
			}
		}
	}
	if receiver.Kind != CompletionType && receiver.Kind != CompletionModule && receiver.Type.Kind != "" {
		if member, ok := resolveReceiverMember(receiver.Type, name, context, map[string]bool{}); ok {
			return member, true
		}
	}
	return Symbol{}, false
}

// Carry one unambiguous import along a resolved receiver chain. Unrelated
// declarations in the same buffer must not contribute additional edits.
func receiverImport(receiver types.Type, context Context) *Import {
	var required *Import
	seen := map[string]bool{}
	var visit func(types.Type) bool
	visit = func(typ types.Type) bool {
		if typ.Kind == types.Named && !seen[typ.Name] {
			if candidate := visibleType(context, typ.Name).Import; candidate != nil {
				if required != nil && *required != *candidate {
					return false
				}
				required = candidate
			} else if target, ok := aliasTarget(typ, context); ok {
				seen[typ.Name] = true
				if !visit(target) {
					return false
				}
			}
		}
		for _, arg := range typ.Args {
			if !visit(arg) {
				return false
			}
		}
		return true
	}
	if visit(receiver) {
		return required
	}
	return nil
}

func receiverMembers(receiver types.Type, context Context) []Symbol {
	return receiverMembersSeen(receiver, context, map[string]bool{})
}

func receiverMembersSeen(receiver types.Type, context Context, seen map[string]bool) []Symbol {
	if receiver.Nullable {
		return nil
	}
	key := receiver.String()
	if seen[key] {
		return nil
	}
	seen[key] = true
	defer delete(seen, key)
	if target, ok := aliasTarget(receiver, context); ok {
		return receiverMembersSeen(target, context, seen)
	}
	receiver = completionScalar(receiver)
	if receiver.Kind == types.Union {
		return commonReceiverMembers(receiver.Args, context, seen)
	}
	result := directReceiverMembers(receiver, context)
	sortSymbols(result)
	return result
}

func directReceiverMembers(receiver types.Type, context Context) []Symbol {
	info := context.Types[receiver.Name]
	members := context.TypeMembers[receiver.Name]
	if receiver.Kind == types.Named {
		declaration := visibleType(context, receiver.Name)
		if receiver.Declaration.Empty() {
			receiver.Declaration = declaration.Type.Declaration
		}
		if declaration.sourceType != nil {
			members = declaration.sourceType.members
			info.TypeParameters = declaration.typeParameters
		}
	}
	result := slices.Clone(members)
	if len(info.TypeParameters) > 0 {
		result = instantiateSymbols(result, info.TypeParameters, receiver.Args)
	}
	for _, method := range stdlib.ReceiverMethods(receiver) {
		symbol := standardLibrarySymbol(method)
		if owner := receiver.Declaration.Name; owner != "" && owner != receiver.Name {
			symbol.Type = localizeType(symbol.Type, owner, receiver.Name)
		}
		symbol.Kind = CompletionMethod
		// Receiver type arguments have already specialized the contract, so
		// callers never author explicit type arguments for a receiver method.
		symbol.Call.ExplicitTypeArguments = false
		result = append(result, symbol)
	}
	for name, member := range iterationMembers(receiver) {
		result = append(result, member.symbol(name))
	}
	byName := map[string]Symbol{}
	for _, symbol := range result {
		byName[symbol.Name] = symbol
	}
	result = result[:0]
	for _, symbol := range byName {
		result = append(result, symbol)
	}
	return result
}

// Match the checker: literal alternatives with the same base can call
// scalar methods. Other unions expose data shared across the alternatives.
func completionScalar(receiver types.Type) types.Type {
	if base, ok := types.LiteralBase(receiver); ok {
		return base
	}
	if base, ok := types.LiteralUnionBase(receiver); ok {
		return base
	}
	return receiver
}

func commonReceiverMembers(alternatives []types.Type, context Context, seen map[string]bool) []Symbol {
	if len(alternatives) == 0 {
		return nil
	}
	common := map[string]Symbol{}
	for _, member := range receiverMembersSeen(alternatives[0], context, seen) {
		if member.Kind == CompletionField {
			common[member.Name] = member
		}
	}
	for _, alternative := range alternatives[1:] {
		current := map[string]Symbol{}
		for _, member := range receiverMembersSeen(alternative, context, seen) {
			current[member.Name] = member
		}
		for name, member := range common {
			candidate, ok := current[name]
			if !ok || candidate.Kind != CompletionField {
				delete(common, name)
				continue
			}
			common[name] = mergeMemberSymbols(member, candidate)
		}
	}
	result := make([]Symbol, 0, len(common))
	for _, member := range common {
		result = append(result, member)
	}
	sortSymbols(result)
	return result
}

func resolveReceiverMember(receiver types.Type, name string, context Context, seen map[string]bool) (Symbol, bool) {
	if receiver.Nullable {
		return Symbol{}, false
	}
	key := receiver.String() + "." + name
	if seen[key] {
		return Symbol{}, false
	}
	seen[key] = true
	defer delete(seen, key)
	if target, ok := aliasTarget(receiver, context); ok {
		return resolveReceiverMember(target, name, context, seen)
	}
	receiver = completionScalar(receiver)
	if receiver.Kind == types.Union {
		var result Symbol
		found := false
		for _, alternative := range receiver.Args {
			member, ok := resolveReceiverMember(alternative, name, context, seen)
			if !ok || member.Kind != CompletionField {
				continue
			}
			if found {
				result = mergeMemberSymbols(result, member)
			} else {
				result = member
				found = true
			}
		}
		return result, found
	}
	for _, member := range directReceiverMembers(receiver, context) {
		if member.Name == name {
			return member, true
		}
	}
	return Symbol{}, false
}

func aliasTarget(receiver types.Type, context Context) (types.Type, bool) {
	info := context.Types[receiver.Name]
	if receiver.Kind == types.Named {
		declaration := visibleType(context, receiver.Name)
		if declaration.sourceType != nil {
			info = TypeInfo{TypeParameters: declaration.typeParameters, AliasTarget: declaration.sourceType.alias}
		}
	}
	if info.AliasTarget == nil {
		return types.Type{}, false
	}
	target := substituteCompletionType(*info.AliasTarget, completionTypeSubstitutions(info.TypeParameters, receiver.Args))
	target.Nullable = target.Nullable || receiver.Nullable
	target.Readonly = target.Readonly || receiver.Readonly
	return target, true
}

func instantiateSymbols(symbols []Symbol, parameters []string, arguments []types.Type) []Symbol {
	result := make([]Symbol, len(symbols))
	for index, symbol := range symbols {
		result[index] = instantiateSymbol(symbol, parameters, arguments)
	}
	return result
}

func instantiateSymbol(symbol Symbol, parameters []string, arguments []types.Type) Symbol {
	result := symbol
	substitutions := completionTypeSubstitutions(parameters, arguments)
	result.Type = substituteCompletionType(symbol.Type, substitutions)
	result.Detail = specializeDetail(symbol.Detail, substitutions)
	result.Members = instantiateSymbols(symbol.Members, parameters, arguments)
	if symbol.Call != nil {
		call := *symbol.Call
		call.Parameters = slices.Clone(symbol.Call.Parameters)
		for index, parameter := range call.Parameters {
			call.Parameters[index].Label = specializeDetail(parameter.Label, substitutions)
			call.Parameters[index].valueType = substituteCompletionType(parameter.valueType, substitutions)
		}
		call.BlockParameters = make([]types.Type, len(symbol.Call.BlockParameters))
		for index, parameter := range symbol.Call.BlockParameters {
			call.BlockParameters[index] = substituteCompletionType(parameter, substitutions)
		}
		result.Call = &call
	}
	return result
}

// Replace complete type tokens, preserving method and parameter names and
// quoted defaults even when their spelling matches a type parameter.
func specializeDetail(detail string, substitutions map[string]types.Type) string {
	if len(substitutions) == 0 || detail == "" {
		return detail
	}
	tokens, _ := lexer.Lex([]byte(detail))
	var result strings.Builder
	start := 0
	for i, item := range tokens {
		replacement, ok := substitutions[item.Lexeme]
		if !ok || item.Kind != token.Identifier {
			continue
		}
		if i+1 < len(tokens) && (tokens[i+1].Lexeme == ":" || tokens[i+1].Lexeme == "(" || tokens[i+1].Lexeme == "::") ||
			i > 0 && tokens[i-1].Lexeme == "::" {
			continue
		}
		result.WriteString(detail[start:item.Span.Start.Offset])
		result.WriteString(displayType(replacement))
		start = item.Span.End.Offset
	}
	if start == 0 {
		return detail
	}
	result.WriteString(detail[start:])
	return result.String()
}

func completionTypeSubstitutions(parameters []string, arguments []types.Type) map[string]types.Type {
	result := map[string]types.Type{}
	for index, parameter := range parameters {
		if index < len(arguments) {
			result[parameter] = arguments[index]
		}
	}
	return result
}

func substituteCompletionType(input types.Type, substitutions map[string]types.Type) types.Type {
	if replacement, ok := substitutions[input.Name]; ok && input.Kind == types.Named && len(input.Args) == 0 {
		replacement.Nullable = replacement.Nullable || input.Nullable
		replacement.Readonly = replacement.Readonly || input.Readonly
		return replacement
	}
	result := input
	result.Args = make([]types.Type, len(input.Args))
	for index, argument := range input.Args {
		result.Args[index] = substituteCompletionType(argument, substitutions)
	}
	return result
}

func mergeMemberSymbols(left, right Symbol) Symbol {
	result := left
	if left.Type.Kind == "" {
		result.Type = right.Type
	} else if right.Type.Kind != "" && !types.Equivalent(left.Type, right.Type) {
		result.Type = types.UnionOf(left.Type, right.Type)
	}
	if result.Kind == CompletionField && result.Type.Kind != "" {
		result.Detail = displayType(result.Type)
	}
	if result.Call != nil && right.Call != nil && len(result.Call.BlockParameters) == 0 && len(right.Call.BlockParameters) > 0 {
		call := *result.Call
		call.BlockParameters = append([]types.Type(nil), right.Call.BlockParameters...)
		result.Call = &call
	}
	return result
}

func completionItems(symbols []Symbol, replacement OffsetRange, source string) []CompletionItem {
	result := make([]CompletionItem, 0, len(symbols))
	for _, symbol := range symbols {
		result = append(result, completionFromSymbol(symbol, replacement, source))
	}
	return result
}

// A newline in an expression group is trivia. A block starts its own
// statements even when the surrounding call is still open.
func insideCompletionGroup(tokens []token.Token) bool {
	open := max(unclosedDelimiter(tokens, "(", ")"), unclosedDelimiter(tokens, "[", "]"))
	brace := unclosedDelimiter(tokens, "{", "}")
	if brace > open {
		// A hash can continue its value across a newline.
		return !hasPostfixReceiver(tokens, brace) && !lexicalBraceBlock(tokens, brace)
	}
	return open >= 0
}

func completionCallFollows(source string, end int) bool {
	suffix := strings.TrimLeft(source[end:], " \t")
	if strings.HasPrefix(suffix, "(") {
		return true
	}
	// Skip only trivia adjacent to the word. The next statement's
	// opening parenthesis cannot supply this call's arguments.
	for {
		suffix = strings.TrimLeft(suffix, " \t\r\n")
		if !strings.HasPrefix(suffix, "#") {
			break
		}
		_, suffix, _ = strings.Cut(suffix, "\n")
	}
	if !strings.HasPrefix(suffix, "(") {
		return false
	}
	before, _ := lexer.Lex([]byte(source[:end]))
	return insideCompletionGroup(before)
}

func completionFromSymbol(symbol Symbol, replacement OffsetRange, source string) CompletionItem {
	insertText := symbol.Name
	if symbol.Call != nil && symbol.Call.iteration == "" && symbol.Call.ParameterCount == 0 && !symbol.Call.ExplicitTypeArguments && !completionCallFollows(source, replacement.End) {
		insertText += "()"
	}
	item := CompletionItem{Label: symbol.Name, InsertText: insertText, Kind: symbol.Kind, Detail: symbol.Detail, Replacement: replacement}
	item.AdditionalEdits = importEdits(source, symbol.Import)
	return item
}

func importEdits(source string, required *Import) []TextEdit {
	if required != nil {
		if edit, ok := autoImportEdit(source, *required); ok {
			return []TextEdit{edit}
		}
	}
	return nil
}

func autoImportEdit(source string, required Import) (TextEdit, bool) {
	program, _ := parser.Parse([]byte(source))
	newline := "\n"
	if strings.Contains(source, "\r\n") {
		newline = "\r\n"
	}
	lastImportEnd := -1
	var merge *ast.ImportStatement
	for _, statement := range program.Statements {
		imported, ok := statement.(*ast.ImportStatement)
		if !ok {
			continue
		}
		if required.Symbol == "" && len(imported.Symbols) == 0 && imported.Path == required.Path {
			return TextEdit{}, false
		}
		for _, name := range imported.Symbols {
			if imported.Path == required.Path && name == required.Symbol {
				return TextEdit{}, false
			}
		}
		span := imported.Span()
		lastImportEnd = lineEnd(source, span.End.Offset)
		if required.Symbol != "" && imported.Path == required.Path && len(imported.Symbols) > 0 {
			merge = imported
		}
	}
	if merge != nil {
		if edit, ok := appendImportName(source, merge, required.Symbol, newline); ok {
			return edit, true
		}
	}
	text := "import " + required.Path + newline
	if required.Symbol != "" {
		text = "import { " + required.Symbol + " } from " + required.Path + newline
	}
	if lastImportEnd >= 0 {
		return TextEdit{Range: OffsetRange{Start: lastImportEnd, End: lastImportEnd}, NewText: text}, true
	}
	insertion := 0
	for _, statement := range program.Statements {
		switch statement.(type) {
		case *ast.CommentStatement, *ast.BlankStatement:
			continue
		default:
			insertion = strings.LastIndexByte(source[:statement.Span().Start.Offset], '\n') + 1
		}
		break
	}
	return TextEdit{Range: OffsetRange{Start: insertion, End: insertion}, NewText: text}, true
}

func lineEnd(source string, offset int) int {
	if offset < 0 {
		return 0
	}
	if offset > len(source) {
		offset = len(source)
	}
	if next := strings.IndexByte(source[offset:], '\n'); next >= 0 {
		return offset + next + 1
	}
	return len(source)
}

func filterCompletions(items []CompletionItem, prefix string) []CompletionItem {
	filtered := items[:0]
	seen := map[string]bool{}
	for _, item := range items {
		key := completionItemKey(item)
		if !strings.HasPrefix(item.Label, prefix) || seen[key] {
			continue
		}
		seen[key] = true
		filtered = append(filtered, item)
	}
	sort.SliceStable(filtered, func(left, right int) bool {
		if filtered[left].Kind != filtered[right].Kind {
			return completionPriority(filtered[left].Kind) < completionPriority(filtered[right].Kind)
		}
		if filtered[left].Label != filtered[right].Label {
			return filtered[left].Label < filtered[right].Label
		}
		if filtered[left].Detail != filtered[right].Detail {
			return filtered[left].Detail < filtered[right].Detail
		}
		return filtered[left].InsertText < filtered[right].InsertText
	})
	return filtered
}

func completionItemKey(item CompletionItem) string {
	var result strings.Builder
	result.WriteString(string(item.Kind))
	result.WriteByte(0)
	result.WriteString(item.Label)
	result.WriteByte(0)
	result.WriteString(item.InsertText)
	result.WriteByte(0)
	result.WriteString(item.Detail)
	for _, edit := range item.AdditionalEdits {
		result.WriteByte(0)
		result.WriteString(strconv.Itoa(edit.Range.Start))
		result.WriteByte(':')
		result.WriteString(strconv.Itoa(edit.Range.End))
		result.WriteByte(':')
		result.WriteString(edit.NewText)
	}
	return result.String()
}

func completionRange(source string, cursor int) OffsetRange {
	start := cursor
	for start > 0 {
		r, width := utf8.DecodeLastRuneInString(source[:start])
		if !completionRune(r) {
			break
		}
		start -= width
	}
	end := cursor
	first, _ := utf8.DecodeRuneInString(source[start:])
	for end < len(source) {
		r, width := utf8.DecodeRuneInString(source[end:])
		// Uppercase identifiers end before a nullable suffix. For a
		// predicate such as even? the suffix belongs to the method name.
		if !completionRune(r) || (r == '?' || r == '!') && unicode.IsUpper(first) {
			break
		}
		end += width
	}
	return OffsetRange{Start: start, End: end}
}

func completionRune(value rune) bool {
	return value == '_' || value == '@' || value == '?' || value == '!' || unicode.IsLetter(value) || unicode.IsDigit(value)
}

func memberReceiver(source string, wordStart int) (string, string) {
	// Ignore horizontal space around the access token for lookup only.
	// The replacement itself still starts at the first character of the word.
	wordStart = len(strings.TrimRight(source[:wordStart], " \t"))
	if wordStart > 0 && source[wordStart-1] == '\n' {
		raw, _ := lexer.Lex([]byte(source[:wordStart]))
		tokens := completionTokens(raw)
		if !insideCompletionGroup(tokens) {
			return "", ""
		}
		wordStart = tokens[len(tokens)-1].Span.End.Offset
	}
	marker := ""
	receiverEnd := wordStart
	switch {
	case wordStart >= 2 && source[wordStart-2:wordStart] == "::":
		marker = "::"
		receiverEnd -= 2
	case wordStart >= 2 && source[wordStart-2:wordStart] == "&.":
		marker = "&."
		receiverEnd -= 2
	case wordStart >= 1 && source[wordStart-1:wordStart] == ".":
		marker = "."
		receiverEnd--
	default:
		return "", ""
	}
	start := receiverStart(source, receiverEnd)
	return marker, strings.TrimSpace(source[start:receiverEnd])
}

func receiverStart(source string, end int) int {
	tokens, _ := lexer.Lex([]byte(source[:end]))
	items := completionTokens(tokens)
	if len(items) == 0 {
		return end
	}
	first := receiverTokenStart(items)
	// Include the colon only for a Symbol. An unquoted Symbol can have
	// the same spelling as a variable of a completely different type.
	if first > 0 && items[first-1].Lexeme == ":" && editorLiteralNames(source[:end])[items[first].Span.Start.Offset] {
		first--
	}
	return items[first].Span.Start.Offset
}

// A spaced call or index is still part of the receiver. A grouping or
// array literal after a control keyword starts a new expression.
func hasPostfixReceiver(tokens []token.Token, start int) bool {
	if start == 0 || tokens[start-1].Span.End.Line != tokens[start].Span.Start.Line {
		return false
	}
	prev := tokens[start-1]
	switch prev.Lexeme {
	case ")", "]", "}", "self":
		return true
	case ">", ">>":
		return !parser.ContinuesExpression(tokens[:start])
	}
	if prev.Kind != token.Identifier {
		return false
	}
	_, keyword := keywordDetails[prev.Lexeme]
	return !keyword || start > 1 && (tokens[start-2].Lexeme == "." || tokens[start-2].Lexeme == "&." || tokens[start-2].Lexeme == "::")
}

// Walk complete receiver tokens so whitespace, escapes and delimiters inside
// quoted strings never split a receiver. Stop at the surrounding expression.
func receiverTokenStart(tokens []token.Token) int {
	start := len(tokens)
	for start > 0 {
		start--
		switch tokens[start].Lexeme {
		case ")", "]", "}":
			close := tokens[start].Lexeme
			open := map[string]string{")": "(", "]": "[", "}": "{"}[close]
			depth := 1
			for start > 0 && depth > 0 {
				start--
				if tokens[start].Lexeme == close {
					depth++
				} else if tokens[start].Lexeme == open {
					depth--
				}
			}
			if start > 0 && open == "{" && start+1 < len(tokens) && tokens[start+1].Lexeme == "|" {
				continue
			}
			if hasPostfixReceiver(tokens, start) {
				continue
			}
		case ">", ">>":
			depth := len(tokens[start].Lexeme)
			for start > 0 && depth > 0 {
				start--
				switch tokens[start].Lexeme {
				case ">", ">>":
					depth += len(tokens[start].Lexeme)
				case "<":
					depth--
				}
			}
			continue
		}
		if start < 2 || (tokens[start-1].Lexeme != "." && tokens[start-1].Lexeme != "&." && tokens[start-1].Lexeme != "::") {
			break
		}
		start--
	}
	return start
}

func integerRangeLiteralType(source string) (types.Type, bool) {
	program, diagnostics := parser.Parse([]byte(source))
	if len(diagnostics) > 0 || len(program.Statements) != 1 {
		return types.Type{}, false
	}
	statement, ok := program.Statements[0].(*ast.ExpressionStatement)
	if !ok {
		return types.Type{}, false
	}
	rangeExpression, ok := statement.Expression.(*ast.RangeExpression)
	if !ok || !integerLiteralExpression(rangeExpression.Start) || !integerLiteralExpression(rangeExpression.End) {
		return types.Type{}, false
	}
	return types.Type{Kind: types.Range, Name: "Range", Args: []types.Type{types.FromName("Integer")}}, true
}

func integerLiteralExpression(expression ast.Expression) bool {
	switch node := expression.(type) {
	case *ast.Literal:
		return node.Kind == ast.IntegerLiteral
	case *ast.UnaryExpression:
		return (node.Operator == "+" || node.Operator == "-") && integerLiteralExpression(node.Operand)
	default:
		return false
	}
}

func lexicalSymbols(source string, cursor int, context Context) []Symbol {
	result, _ := lexicalSymbolsWithLocals(source, cursor, context)
	return result
}

func lexicalSymbolsWithLocals(source string, cursor int, context Context) ([]Symbol, map[string]bool) {
	return lexicalSymbolsAt(source, cursor, cursor, context)
}

// On the declared name itself, read ahead to infer its type. Resolve names
// in the initializer at the actual query position.
func lexicalSymbolsAt(source string, cursor, readUntil int, context Context) ([]Symbol, map[string]bool) {
	tokens, _ := lexer.Lex([]byte(source))
	classifyLiteralNames(tokens, context.literalNames)
	significant := make([]token.Token, 0, len(tokens))
	// Ignore locals from closed scopes, including a nested block that
	// temporarily shadowed the receiver. Keep completed declarations visible.
	scopes := lexicalScopeRanges(tokens)
	initializers := activeInitializers(tokens, scopes, cursor)
	closedUntil, nextScope := 0, 1
	inScope := make([]bool, 0, len(tokens))
	visibleOwner := make([]bool, 0, len(tokens))
	patterns := map[int]*lexicalPattern{}
	for _, item := range tokens {
		start := item.Span.Start.Offset
		if start >= readUntil || item.Kind == token.Comment || item.Kind == token.Newline || item.Kind == token.EOF {
			continue
		}
		// A declaration is visible in its enclosing scope, while its
		// parameters are visible only within the declaration itself.
		visibleOwner = append(visibleOwner, start >= closedUntil)
		if nextScope < len(scopes) && scopes[nextScope].Start == start {
			scope := scopes[nextScope]
			nextScope++
			if scope.Pattern != nil {
				patterns[len(significant)] = scope.Pattern
			}
			if scope.Closed && scope.End <= cursor {
				closedUntil = max(closedUntil, scope.End)
			}
		}
		inScope = append(inScope, start >= closedUntil)
		significant = append(significant, item)
	}
	known := map[string]Symbol{}
	locals := map[string]bool{}
	for _, symbol := range context.Symbols {
		known[symbol.Name] = symbol
	}
	assignments := lexicalAssignments(significant, initializers)
	for index, item := range significant {
		if !visibleOwner[index] {
			continue
		}
		if inScope[index] && (item.Lexeme == "{" || item.Lexeme == "do" || item.Lexeme == "catch") {
			collectBlockParameters(significant, index, known, context, locals)
			continue
		}
		if item.Kind != token.Identifier {
			continue
		}
		switch item.Lexeme {
		case "when":
			if pattern := patterns[index]; inScope[index] && pattern != nil {
				pattern.collect(cursor, known, context, locals)
			}
		case "class", "record", "enum", "interface", "alias", "newtype":
			if name, ok := tokenAt(significant, index+1); ok && name.Kind == token.Identifier {
				if known[name.Lexeme].Kind != CompletionType {
					known[name.Lexeme] = Symbol{Name: name.Lexeme, Kind: CompletionType, Detail: item.Lexeme, Type: types.FromName(name.Lexeme)}
				}
				if scope := context.enclosingClass; scope != nil && scope.start == item.Span.Start.Offset && inScope[index] {
					// A superclass clause also starts with < and has no closing >.
					scope.addBindings(known, locals, context)
				} else if inScope[index] && (item.Lexeme != "alias" && item.Lexeme != "newtype" || item.Span.Start.Line == significant[len(significant)-1].Span.Start.Line) {
					collectTypeParameters(significant, index+2, known, locals)
				}
			}
		case "module":
			if name, ok := tokenAt(significant, index+1); ok && name.Kind == token.Identifier {
				if known[name.Lexeme].Kind != CompletionModule {
					known[name.Lexeme] = Symbol{Name: name.Lexeme, Kind: CompletionModule, Detail: "module"}
				}
			}
		case "def":
			if name, ok := tokenAt(significant, index+1); ok && name.Kind == token.Identifier {
				scope := context.enclosingClass
				if fn := known[name.Lexeme]; (scope == nil || item.Span.Start.Offset < scope.start) && name.Lexeme != "self" && (fn.Kind != CompletionFunction || fn.Call == nil) {
					known[name.Lexeme] = Symbol{Name: name.Lexeme, Kind: CompletionFunction, Detail: "function"}
				}
				if inScope[index] {
					start := index + 2
					if name.Lexeme == "self" && start < len(significant) && significant[start].Lexeme == "." {
						start += 2
					}
					collectTypeParameters(significant, start, known, locals)
					collectParameters(significant, start, known, locals)
				}
			}
		case "fn":
			if inScope[index] {
				collectParameters(significant, index+1, known, locals)
			}
		case "import":
			collectImportedNames(significant, index+1, known)
		default:
			if assignment, declared := assignments[item.Span.Start.Offset]; declared && inScope[index] && !strings.HasPrefix(item.Lexeme, "@") {
				collectVariable(significant, index, known, context, locals, assignment)
			}
		}
	}
	result := make([]Symbol, 0, len(known))
	for _, symbol := range known {
		result = append(result, symbol)
	}
	sortSymbols(result)
	return result, locals
}

func matchingCallOpen(tokens []token.Token, close int) int {
	depth := 0
	for index := close; index >= 0; index-- {
		switch tokens[index].Lexeme {
		case ")":
			depth++
		case "(":
			depth--
			if depth == 0 {
				return index
			}
		}
	}
	return -1
}

func collectTypeParameters(tokens []token.Token, start int, symbols map[string]Symbol, locals map[string]bool) {
	if start >= len(tokens) || tokens[start].Lexeme != "<" {
		return
	}
	for index := start + 1; index < len(tokens) && tokens[index].Lexeme != ">"; index++ {
		if tokens[index].Kind != token.Identifier {
			continue
		}
		name := tokens[index].Lexeme
		symbols[name] = Symbol{Name: name, Kind: CompletionType, Detail: "type parameter", Type: types.FromName(name)}
		locals[name] = true
	}
}

// A parameter annotation can contain commas and parentheses of its own.
// Advance one complete type before looking for the next parameter or :=.
func annotatedType(tokens []token.Token, start int) (types.Type, int) {
	end := start
	for end < len(tokens) {
		if tokens[end].Lexeme == "(" {
			close := completionMatchingClose(tokens, end)
			if close < 0 || close+1 >= len(tokens) || tokens[close+1].Lexeme != "->" {
				return types.Type{}, start
			}
			end = close + 2
			continue
		}
		if tokens[end].Kind != token.Identifier && tokens[end].Kind != token.String && tokens[end].Kind != token.Number {
			return types.Type{}, start
		}
		end++
		for end+1 < len(tokens) && tokens[end].Lexeme == "::" && tokens[end+1].Kind == token.Identifier {
			end += 2
		}
		if end < len(tokens) && tokens[end].Lexeme == "<" {
			if close := completionMatchingTypeClose(tokens, end); close > 0 {
				end = close + 1
			}
		}
		if end+1 < len(tokens) && tokens[end].Lexeme == "[" && tokens[end+1].Lexeme == "]" {
			end += 2
		}
		if end < len(tokens) && tokens[end].Lexeme == "?" {
			end++
		}
		if end >= len(tokens) || tokens[end].Lexeme != "|" {
			break
		}
		end++
	}
	if typ, ok := completionType(parser.ExpandGenericClosers(tokens[start:end])); ok {
		return typ, end
	}
	return types.Type{}, start
}

func collectParameters(tokens []token.Token, start int, symbols map[string]Symbol, locals map[string]bool) {
	if start < len(tokens) && tokens[start].Lexeme == "<" {
		close := completionMatchingTypeClose(tokens, start)
		if close < 0 {
			return
		}
		start = close + 1
	}
	if start >= len(tokens) || tokens[start].Lexeme != "(" {
		return
	}
	finish := completionMatchingClose(tokens, start)
	if finish < 0 {
		finish = len(tokens)
	}
	for _, part := range parser.SplitParameters(tokens[start+1 : finish]) {
		if len(part) > 0 && part[0].Lexeme == "mut" {
			part = part[1:]
		}
		name, annotation := completionKeywordArgument(part)
		if name == "" || name == "_" || len(annotation) == 0 {
			continue
		}
		typ, _ := annotatedType(annotation, 0)
		symbols[name] = Symbol{Name: name, Kind: CompletionParameter, Detail: displayType(typ), Type: typ}
		locals[name] = true
	}
}

func collectImportedNames(tokens []token.Token, start int, symbols map[string]Symbol) {
	if start >= len(tokens) || tokens[start].Lexeme != "{" {
		return
	}
	for index := start + 1; index < len(tokens) && tokens[index].Lexeme != "}"; index++ {
		if tokens[index].Kind != token.Identifier {
			continue
		}
		name := tokens[index].Lexeme
		if index+2 < len(tokens) && tokens[index+1].Lexeme == "as" && tokens[index+2].Kind == token.Identifier {
			index += 2
			name = tokens[index].Lexeme
		}
		if _, exists := symbols[name]; exists {
			continue
		}
		kind := CompletionFunction
		if isTypeName(name) {
			kind = CompletionType
		}
		symbols[name] = Symbol{Name: name, Kind: kind, Detail: "imported name", Type: inferredNamedType(name, kind)}
	}
}

func collectVariable(tokens []token.Token, index int, symbols map[string]Symbol, context Context, locals map[string]bool, assignment lexicalAssignment) {
	name := tokens[index].Lexeme
	if _, keyword := keywordDetails[name]; keyword || name == "_" || index > 0 && tokens[index-1].Lexeme == "def" {
		return
	}
	typ := assignment.annotation
	statement := index
	if statement > 0 && tokens[statement-1].Lexeme == "mut" {
		statement--
	}
	if checked := context.variables[tokens[statement].Span.Start.Offset]; checked.Kind == types.Invalid || typ.Kind == "" {
		typ = checked
		if typ.Kind == "" {
			expr := initializerExpression(tokens[assignment.operator+1:])
			typ = inferLexicalValue(expr, symbols, context)
		}
	}
	kind := CompletionVariable
	if isConstantName(name) {
		kind = CompletionConstant
	}
	symbols[name] = Symbol{Name: name, Kind: kind, Detail: displayType(typ), Type: typ}
	locals[name] = true
}

// The lexical stream omits comments and newlines. A name on the next
// statement must not complete a trailing dot in the initializer.
func initializerExpression(tokens []token.Token) []token.Token {
	for i := 0; i < len(tokens); i++ {
		if i > 0 && tokens[i-1].Span.End.Line < tokens[i].Span.Start.Line && !parser.ContinuesExpression(tokens[:i]) {
			return tokens[:i]
		}
		switch tokens[i].Lexeme {
		case ";", "}", "end":
			return tokens[:i]
		case "(", "[", "{":
			i = completionMatchingClose(tokens, i)
			if i < 0 {
				return tokens
			}
		}
	}
	return tokens
}

func inferLexicalValue(tokens []token.Token, symbols map[string]Symbol, context Context) types.Type {
	lookup := func(name string) (Symbol, bool) {
		value, ok := symbols[name]
		return value, ok
	}
	if resolved, ok := resolveCompletionTokens(tokens, lookup, context); ok && resolved.Type.Kind != "" {
		return resolved.Type
	}
	// A constructor can be visible before its declaration is checked.
	// Its type only describes the local if the initializer ends there.
	if len(tokens) >= 3 && tokens[0].Kind == token.Identifier && tokens[1].Lexeme == "." && tokens[2].Lexeme == "new" {
		if len(tokens) == 3 || tokens[3].Lexeme == "(" && completionMatchingClose(tokens, 3) == len(tokens)-1 {
			return types.FromName(tokens[0].Lexeme)
		}
	}
	// An unknown initializer still introduces a local. Leave its type
	// empty so that only a real Any annotation or result displays Any.
	return types.Type{}
}

// Resolve complete literal elements without treating commas in calls or
// nested literals as separators. Unknown values cannot justify a member.
func completionCollection(tokens []token.Token, lookup func(string) (Symbol, bool), context Context) types.Type {
	hash := tokens[0].Lexeme == "{"
	var key, value types.Type
	unknown := false
	join := func(t, other types.Type) types.Type {
		if t.Kind == "" {
			return other
		}
		if common, ok := types.CommonType(t, other); ok {
			return common
		}
		return types.UnionOf(t, other)
	}
	for _, element := range splitCompletionArguments(tokens[1 : len(tokens)-1]) {
		if len(element) == 0 {
			continue
		}
		if hash {
			if len(element) < 3 || element[1].Lexeme != ":" && element[1].Lexeme != "=>" {
				key, value = types.FromName("Any"), types.FromName("Any")
				break
			}
			k := simpleTokenType(element[0])
			if element[1].Lexeme == ":" && element[0].Kind == token.Identifier {
				k = types.FromName("String")
			} else if keySymbol, ok := lookup(element[0].Lexeme); ok && element[0].Kind == token.Identifier {
				k = keySymbol.Type
			}
			key = join(key, k)
			element = element[2:]
		}
		symbol, ok := resolveCompletionTokens(element, lookup, context)
		if !ok || symbol.Type.Kind == "" {
			// Leave the element unresolved, including through an index
			// or a generic method. The collection and its key still exist.
			value, unknown = types.Type{}, true
			break
		}
		value = join(value, symbol.Type)
	}
	if !unknown && value.Kind == "" {
		value = types.FromName("Any")
	}
	if hash {
		if key.Kind == "" {
			key = types.FromName("Any")
		}
		return types.Type{Kind: types.Hash, Name: "Hash", Args: []types.Type{key, value}}
	}
	return types.Type{Kind: types.Array, Name: "Array", Args: []types.Type{value}}
}

func simpleTokenType(item token.Token) types.Type {
	switch item.Kind {
	case token.String:
		return types.FromName("String")
	case token.Number:
		if strings.Contains(item.Lexeme, ".") {
			return types.FromName("Float")
		}
		return types.FromName("Integer")
	case token.Identifier:
		if item.Lexeme == "true" || item.Lexeme == "false" {
			return types.FromName("Boolean")
		}
	}
	return types.Type{}
}

func tokenAt(tokens []token.Token, index int) (token.Token, bool) {
	if index < 0 || index >= len(tokens) {
		return token.Token{}, false
	}
	return tokens[index], true
}

func isTypeName(name string) bool {
	first, _ := utf8.DecodeRuneInString(name)
	return unicode.IsUpper(first) && !isConstantName(name)
}

func isConstantName(name string) bool {
	if name == "" {
		return false
	}
	hasLetter := false
	for _, value := range name {
		if unicode.IsLetter(value) {
			hasLetter = true
			if unicode.IsLower(value) {
				return false
			}
			continue
		}
		if !unicode.IsDigit(value) && value != '_' {
			return false
		}
	}
	return hasLetter
}
