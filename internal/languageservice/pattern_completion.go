package languageservice

import (
	"slices"

	"github.com/type-rb/type-rb-go/internal/stdlib"
	"github.com/type-rb/type-rb-go/internal/token"
	"github.com/type-rb/type-rb-go/internal/types"
)

// Keep the selector attached to each arm, including when an earlier arm
// has already closed and the enclosing case has no end yet.
type lexicalPattern struct {
	selector, head []token.Token
	bindings       []lexicalPatternBinding
}

type lexicalPatternBinding struct {
	label string
	name  token.Token
}

func readLexicalPattern(tokens, selector []token.Token) *lexicalPattern {
	empty := &lexicalPattern{selector: selector}
	for i := 0; i < len(tokens); i++ {
		item := tokens[i]
		if item.Lexeme == "<" {
			if close := completionMatchingTypeClose(tokens, i); close > i {
				i = close
				continue
			}
		}
		switch item.Kind {
		case token.Newline, token.EOF:
			return empty
		}
		if item.Lexeme != "(" {
			continue
		}
		head := completionTokens(tokens[:i])
		if len(head) == 0 || !isTypeName(head[0].Lexeme) || len(head) > 1 && (len(head) < 3 || head[len(head)-2].Lexeme != "::") {
			return empty
		}
		pattern := &lexicalPattern{selector: selector, head: head}
		close := completionMatchingClose(tokens, i)
		if close < 0 || tokens[close].Lexeme != ")" {
			return pattern
		}
		for _, part := range splitCompletionArguments(completionTokens(tokens[i+1 : close])) {
			if len(part) == 0 {
				continue
			}
			label, arg := completionKeywordArgument(part)
			if len(arg) != 1 || arg[0].Kind != token.Identifier {
				return empty
			}
			pattern.bindings = append(pattern.bindings, lexicalPatternBinding{label: label, name: arg[0]})
		}
		return pattern
	}
	return empty
}

func (p *lexicalPattern) declares(item token.Token) bool {
	return p != nil && item.Lexeme != "_" && slices.ContainsFunc(p.bindings, func(b lexicalPatternBinding) bool {
		return b.name.Span.Start.Offset == item.Span.Start.Offset
	})
}

func (p *lexicalPattern) collect(cursor int, known map[string]Symbol, context Context, locals map[string]bool) {
	if len(p.bindings) == 0 {
		return
	}
	params := p.parameters(known, context)
	for i, b := range p.bindings {
		name := b.name.Lexeme
		if name == "_" || b.name.Span.Start.Offset >= cursor {
			continue
		}
		var typ types.Type
		if b.label != "" {
			for _, param := range params {
				if param.NamedOnly && param.Name == b.label {
					typ = param.valueType
					break
				}
			}
		} else if i < len(params) && !params[i].NamedOnly {
			typ = params[i].valueType
		}
		// Missing payload metadata must still shadow a same-named outer local.
		known[name] = Symbol{Name: name, Kind: CompletionVariable, Detail: displayType(typ), Type: typ}
		locals[name] = true
	}
}

func (p *lexicalPattern) parameters(known map[string]Symbol, context Context) []CallParameter {
	lookup := func(name string) (Symbol, bool) { s, ok := known[name]; return s, ok }
	if len(p.head) == 1 {
		if len(p.bindings) == 1 {
			return []CallParameter{{valueType: types.FromName(p.head[0].Lexeme)}}
		}
		return nil
	}
	variant, ok := p.variant(lookup, context)
	if !ok {
		return nil
	}
	return variant.Call.Parameters
}

// A pattern has binding slots, unlike a constructor that takes expressions.
// Use the selector's arguments for labels, signatures and the arm's locals.
func patternCall(tokens []token.Token, open int) bool {
	if open < 3 || tokens[open-2].Lexeme != "::" {
		return false
	}
	first := receiverTokenStart(tokens[:open])
	return first > 0 && tokens[first-1].Lexeme == "when"
}

func patternSelector(tokens []token.Token, when int) []token.Token {
	if when < 0 || tokens[when].Lexeme != "when" {
		return nil
	}
	scopes := lexicalScopeRanges(tokens[:when+1])
	last := scopes[len(scopes)-1]
	if last.Pattern != nil && last.Start == tokens[when].Span.Start.Offset {
		return last.Pattern.selector
	}
	return nil
}

func patternVariant(tokens []token.Token, open int, request CompletionRequest) (Symbol, bool) {
	first := receiverTokenStart(tokens[:open])
	if first == 0 {
		return Symbol{}, false
	}
	p := lexicalPattern{head: tokens[first:open], selector: patternSelector(tokens, first-1)}
	// A partial binding list cannot shadow the selector with a new name.
	return p.variant(checkedSymbolLookup(request.Source, tokens[first-1].Span.Start.Offset, request.Context), request.Context)
}

func (p *lexicalPattern) variant(lookup func(string) (Symbol, bool), context Context) (Symbol, bool) {
	if len(p.head) < 3 {
		return Symbol{}, false
	}
	prefix := p.head[:len(p.head)-2]
	owner, ok := resolveCompletionTokens(prefix, lookup, context)
	if !ok || owner.Kind != CompletionType {
		return Symbol{}, false
	}
	owner = specializePatternOwner(owner, p.selector, lookup, context)
	variant, ok := completionMember(owner, p.head[len(p.head)-1].Lexeme, context)
	if !ok || variant.Kind != CompletionEnumMember || variant.Call == nil {
		return Symbol{}, false
	}
	return variant, true
}

func specializePatternOwner(owner Symbol, selector []token.Token, lookup func(string) (Symbol, bool), context Context) Symbol {
	// A pattern may omit the enum arguments or name a transparent alias.
	// Match the selector before specialization so an unrelated generic
	// cannot supply its arguments to this variant.
	typ := owner.Type
	if len(typ.Args) == 0 {
		if selected, found := resolveCompletionTokens(selector, lookup, context); found {
			for _, candidate := range []types.Type{selected.Type, patternTarget(selected.Type, context)} {
				if len(candidate.Args) > 0 && samePatternOwner(typ, candidate) {
					typ.Args = candidate.Args
					break
				}
			}
		}
	}
	if target := patternTarget(typ, context); target.Name != typ.Name {
		owner = visibleType(context, target.Name)
		typ = target
	}
	if len(typ.Args) > 0 && len(owner.Type.Args) == 0 {
		if applied, ok := applyTypeArguments(owner, typ.Args, context); ok {
			return applied
		}
	}
	return owner
}

func samePatternOwner(owner, selected types.Type) bool {
	if !owner.Declaration.Empty() && !selected.Declaration.Empty() {
		return owner.Declaration == selected.Declaration
	}
	return owner.Name == selected.Name
}

func patternTarget(typ types.Type, context Context) types.Type {
	seen := map[string]bool{}
	for !seen[typ.Name] {
		seen[typ.Name] = true
		target, ok := aliasTarget(typ, context)
		if !ok {
			break
		}
		typ = target
	}
	return typ
}

func caughtErrorType(value types.Type, context Context) (types.Type, bool) {
	value = patternTarget(value, context)
	expected := stdlib.ResultType(types.Type{}, types.Type{}).Declaration
	if value.Declaration.Empty() {
		value.Declaration = visibleType(context, value.Name).Type.Declaration
	}
	if len(value.Args) == 2 && value.Declaration == expected {
		return value.Args[1], true
	}
	return types.Type{}, false
}
