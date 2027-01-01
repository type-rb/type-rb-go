package languageservice

import (
	"cmp"
	"slices"

	"github.com/type-rb/type-rb-go/internal/token"
	"github.com/type-rb/type-rb-go/internal/types"
)

// TypeHint describes an inferred binding. Offset is the byte immediately
// after its authored name, including for mut declarations and block parameters.
type TypeHint struct {
	Offset int
	Type   string
}

// TypeHints returns the read-only, source-ordered hints for this exact buffer.
func (c Context) TypeHints(path, source string) []TypeHint {
	if !c.MatchesSource(path, source) {
		return nil
	}
	return c.checked.hints
}

func (x *typeUseIndex) binding(span token.Span, name string, typ types.Type, inferred bool) {
	if name == "" || name == "_" {
		return
	}
	t, ok := declarationToken(x.checked.Program.Tokens, name, span)
	if !ok {
		return
	}
	start, end := t.Span.Start.Offset, t.Span.End.Offset
	x.add(start, name, typ.Declaration)
	if !inferred || start < 0 || end != start+len(name) || end > len(x.text) || x.text[start:end] != name {
		return
	}
	if typ.Kind == types.Void || !knownHintType(typ) {
		return
	}
	if base, ok := types.LiteralBase(typ); ok {
		typ = base
	}
	x.hints = append(x.hints, TypeHint{Offset: end, Type: displayType(x.spellings.local(typ))})
}

// A partially checked collection can still have a known outer type.
func knownHintType(typ types.Type) bool {
	switch typ.Kind {
	case "", types.Invalid, types.Any, types.Never:
		return false
	}
	for _, arg := range typ.Args {
		if !knownHintType(arg) {
			return false
		}
	}
	return true
}

func (x *typeUseIndex) sortedHints() []TypeHint {
	hints := x.hints
	slices.SortFunc(hints, func(a, b TypeHint) int { return cmp.Compare(a.Offset, b.Offset) })
	// More than one candidate for the same token in an invalid draft is ambiguous.
	result := hints[:0]
	for i, hint := range hints {
		if i > 0 && hints[i-1].Offset == hint.Offset || i+1 < len(hints) && hints[i+1].Offset == hint.Offset {
			continue
		}
		result = append(result, hint)
	}
	return result
}
