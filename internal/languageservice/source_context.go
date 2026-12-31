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
	for _, name := range slices.Sorted(maps.Keys(exports)) {
		symbol := standardExportSymbol(exports[name])
		if symbol.Kind == CompletionType {
			symbol.Detail += " " + name
		}
		context.Symbols = append(context.Symbols, symbol)
	}
	return context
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
	alias   *types.Type
	members []Symbol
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
