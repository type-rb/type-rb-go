package languageservice

import (
	"maps"
	"slices"
	"strings"

	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/resolver"
	"github.com/type-rb/type-rb-go/internal/types"
)

// Retain byte and line offsets for edits within an interpolation. The editor
// converts them to UTF-16 against the original document, including any emoji.
func cursorSource(source string, cursor int) (string, bool) {
	prefix := source[:cursor]
	if !strings.ContainsAny(prefix, "\"'\x60#") {
		return source, false
	}
	// Each expression can contain another quoted string. Lex it in turn so a
	// comment or literal in the innermost expression still blocks completion.
	text := []byte(source)
	for offset := 0; ; {
		position := lexer.ContextAtEnd(text[offset:cursor])
		if position.ExpressionStart == 0 {
			return string(text), position.Text
		}
		start := offset + position.StringStart
		offset += position.ExpressionStart
		for i := start; i < offset-1; i++ {
			if text[i] != '\n' && text[i] != '\r' {
				text[i] = ' '
			}
		}
		text[offset-1] = '('
	}
}

// A file may already end in an unfinished access when the server opens it.
// Use the resolver's source contracts for declarations that have no checked
// snapshot yet. Keep the shared checked context immutable across queries.
func withSourceDeclarations(context Context, source string) Context {
	if !strings.Contains(source, "end") && !strings.Contains(source, "newtype") && !strings.Contains(source, "alias") {
		return context
	}
	program, _ := parser.Parse([]byte(source))
	exports := resolver.CollectExports(program.Statements)
	for _, checked := range context.Symbols {
		delete(exports, checked.Name)
	}
	if len(exports) == 0 {
		return context
	}
	context.Symbols = slices.Clone(context.Symbols)
	context.Types = maps.Clone(context.Types)
	if context.Types == nil {
		context.Types = make(map[string]TypeInfo)
	}
	context.TypeMembers = maps.Clone(context.TypeMembers)
	if context.TypeMembers == nil {
		context.TypeMembers = make(map[string][]Symbol)
	}
	for _, name := range slices.Sorted(maps.Keys(exports)) {
		context.Symbols = append(context.Symbols, sourceDeclaration(&context, exports[name]))
	}
	return context
}

func sourceDeclaration(context *Context, exported resolver.Export) Symbol {
	symbol := standardExportSymbol(exported)
	if symbol.Kind == CompletionType {
		symbol.Detail += " " + exported.Name
		info := TypeInfo{TypeParameters: exported.TypeParameters}
		if exported.Kind == resolver.TypeAliasExport {
			info.AliasTarget = &exported.AliasTarget
		}
		context.Types[exported.Name] = info
	}
	var members []Symbol
	for name, member := range exported.Members {
		if member.Class || privateName(name) {
			continue
		}
		item := standardExportMemberSymbol(name, member)
		if item.Kind == CompletionConstant {
			item.Kind = CompletionField
		}
		members = append(members, item)
	}
	if len(members) != 0 {
		sortSymbols(members)
		context.TypeMembers[exported.Name] = members
	}
	switch exported.Kind {
	case resolver.ClassExport:
		detail, call := standardCallDetail("new", nil, exported.Parameters, exported.Type)
		symbol.Members = append(symbol.Members, Symbol{Name: "new", Kind: CompletionMethod, Type: exported.Type, Detail: detail, Call: call})
	case resolver.RecordExport:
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
	sortSymbols(symbol.Members)
	return symbol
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
