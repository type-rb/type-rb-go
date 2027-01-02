package languageservice

import (
	"github.com/type-rb/type-rb-go/internal/token"
	"github.com/type-rb/type-rb-go/internal/types"
)

// Iterations are language expressions, not ordinary zero-argument methods.
// Keep their call shape and block bindings together so the REPL and editor
// suggest the same operations even before the body parses.
type iterationMember struct {
	detail   string
	result   types.Type
	bindings []types.Type
	indexed  bool
}

func (m iterationMember) symbol(name string) Symbol {
	call := &CallInfo{iteration: name, BlockParameters: m.bindings}
	item := Symbol{Name: name, Kind: CompletionMethod, Detail: m.detail, Type: m.result, Call: call}
	if m.indexed {
		indexed := &CallInfo{iteration: name, BlockParameters: []types.Type{m.bindings[0], types.FromName("Integer")}}
		item.Members = []Symbol{{Name: "with_index", Kind: CompletionMethod, Detail: "with_index { |value, index| ... }", Type: m.result, Call: indexed}}
	}
	var parameter CallParameter
	switch name {
	case "each_slice":
		parameter = CallParameter{Name: "size", Label: "size: Integer"}
	case "reduce":
		parameter = CallParameter{Name: "initial", Label: "initial: U"}
	case "concurrent_map":
		parameter = CallParameter{Name: "limit", Label: "limit: Integer = 8", Keyword: true, Optional: true}
	}
	if parameter.Name != "" {
		call.ParameterCount = 1
		call.Parameters = []CallParameter{parameter}
	}
	return item
}

func iterationMembers(receiver types.Type) map[string]iterationMember {
	if receiver.Nullable {
		return nil
	}
	if receiver.Kind == types.Hash && len(receiver.Args) == 2 {
		return map[string]iterationMember{
			"each": {"each { |key, value| ... }", types.FromName("Void"), receiver.Args, false},
		}
	}
	if (receiver.Kind != types.Array && receiver.Kind != types.Range && receiver.Kind != types.Iterable) || len(receiver.Args) != 1 {
		return nil
	}
	element := receiver.Args[0]
	items := []types.Type{element}
	array := types.Type{Kind: types.Array, Name: "Array", Args: items}
	unknown := types.Type{}
	boolean := types.FromName("Boolean")
	void := types.FromName("Void")
	found, index := element, types.FromName("Integer")
	found.Nullable, index.Nullable = true, true
	find := "find { |value| Boolean }"
	if found.Kind != "" {
		find += ": " + displayType(found)
	}
	members := map[string]iterationMember{
		"each":       {"each { |value| ... }", void, items, true},
		"each_slice": {"each_slice(size: Integer) { |slice| ... }", void, []types.Type{array}, true},
		"map":        {"map { |value| U }: Array<U>", unknown, items, true},
		"select":     {"select { |value| Boolean }: " + displayType(array), array, items, true},
		"reduce":     {"reduce(initial: U) { |accumulator, value| U }: U", unknown, []types.Type{unknown, element}, false},
		"find":       {find, found, items, false},
		"find_index": {"find_index { |value| Boolean }: Integer?", index, items, false},
	}
	for _, name := range []string{"any?", "all?", "none?"} {
		members[name] = iterationMember{name + " { |value| Boolean }: Boolean", boolean, items, false}
	}
	if receiver.Kind == types.Array {
		members["concurrent_map"] = iterationMember{"concurrent_map(limit: Integer = 8) { |value| U }: Array<U>", unknown, items, false}
		for _, name := range []string{"sort_by", "sort_by_descending"} {
			members[name] = iterationMember{name + " { |value| ordered key }: " + displayType(receiver), receiver, items, false}
		}
	}
	return members
}

// The current submission may be unfinished. Use the same typed receiver
// lookup as dotted completion, without checking or executing a block body.
func collectBlockParameters(tokens []token.Token, block int, symbols map[string]Symbol, context Context, locals map[string]bool) {
	if block+2 >= len(tokens) || tokens[block+1].Lexeme != "|" {
		return
	}
	parameters := blockParameters(tokens[:block], symbols, context, tokens[block].Lexeme == "catch")
	position := 0
	for _, binding := range tokens[block+2:] {
		if binding.Lexeme == "|" {
			break
		}
		if binding.Lexeme == "," {
			continue
		}
		if binding.Kind != token.Identifier {
			return
		}
		// A discard consumes its position but cannot be read in the block.
		if binding.Lexeme == "_" {
			position++
			continue
		}
		var typ types.Type
		if position < len(parameters) {
			typ = parameters[position]
		} else if checked, ok := context.iterationParameters[binding.Span.Start.Offset]; ok && checked.Name == binding.Lexeme {
			typ = checked.Type
		}
		// Even an unresolved parameter shadows the outer binding.
		symbols[binding.Lexeme] = Symbol{Name: binding.Lexeme, Kind: CompletionParameter, Detail: displayType(typ), Type: typ}
		locals[binding.Lexeme] = true
		position++
	}
}

func blockParameters(tokens []token.Token, symbols map[string]Symbol, context Context, handler bool) []types.Type {
	lookup := func(name string) (Symbol, bool) {
		s, ok := symbols[name]
		return s, ok
	}
	if len(tokens) == 0 {
		return nil
	}
	callee := tokens[receiverTokenStart(tokens):]
	fn, ok := resolveCompletionTokens(callee, lookup, context)
	if !ok {
		return nil
	}
	if handler {
		if errorType, ok := caughtErrorType(fn.Type, context); ok {
			return []types.Type{errorType}
		}
		return nil
	}
	if fn.Call != nil {
		return fn.Call.BlockParameters
	}
	return nil
}

// Specialize only the current call. Subsequent completions must not observe
// the accumulator type chosen by a previous reduce invocation.
func specializeReduce(fn Symbol, args []token.Token, lookup func(string) (Symbol, bool), context Context) Symbol {
	initial, ok := resolveCompletionTokens(args, lookup, context)
	if !ok {
		return fn
	}
	call := *fn.Call
	call.BlockParameters = []types.Type{initial.Type, call.BlockParameters[1]}
	fn.Call = &call
	fn.Type = initial.Type
	return fn
}

// A completed brace block can itself be a receiver. For map, infer the
// element of a simple expression body under the block's local bindings.
func iterationResult(fn Symbol, body []token.Token, lookup func(string) (Symbol, bool), context Context) (Symbol, bool) {
	if fn.Call.iteration != "map" && fn.Call.iteration != "concurrent_map" {
		return Symbol{Type: fn.Type}, fn.Type.Kind != ""
	}
	if len(body) < 4 || body[0].Lexeme != "|" {
		return Symbol{}, false
	}
	bindings := map[string]Symbol{}
	i, argument := 1, 0
	for i < len(body) && body[i].Lexeme != "|" {
		if body[i].Kind != token.Identifier || argument >= len(fn.Call.BlockParameters) {
			return Symbol{}, false
		}
		name := body[i].Lexeme
		if name != "_" {
			bindings[name] = Symbol{Name: name, Kind: CompletionParameter, Type: fn.Call.BlockParameters[argument]}
		}
		argument++
		i++
		if i < len(body) && body[i].Lexeme == "," {
			i++
		}
	}
	if i >= len(body) || argument != len(fn.Call.BlockParameters) {
		return Symbol{}, false
	}
	expr := body[i+1:]
	if len(expr) == 0 || receiverTokenStart(expr) != 0 {
		return Symbol{}, false
	}
	value, ok := resolveCompletionTokens(expr, func(name string) (Symbol, bool) {
		if binding, found := bindings[name]; found {
			return binding, true
		}
		return lookup(name)
	}, context)
	if !ok || value.Type.Kind == "" || value.Type.Kind == types.Void {
		return Symbol{}, false
	}
	return Symbol{Type: types.Type{Kind: types.Array, Name: "Array", Args: []types.Type{value.Type}, Nullable: fn.Type.Nullable}}, true
}
