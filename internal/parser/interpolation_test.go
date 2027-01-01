package parser

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestIncompleteStringExpressionReportsItsSourceRange(t *testing.T) {
	for _, inner := range []string{"name.", "name +", "read(", " ", "📚"} {
		source := "text := \"📚 #{name} #{" + inner + "}\"\n"
		_, diagnostics := Parse([]byte(source))
		if len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Message, "string interpolation") {
			t.Errorf("%q: %v", inner, diagnostics)
			continue
		}
		span := diagnostics[0].Span
		start := strings.LastIndex(source, "#{") + 2
		if span.Start.Offset != start || span.End.Offset != start+len(inner) || span.Start.Column != utf8.RuneCountInString(source[:start])+1 ||
			span.End.Column != span.Start.Column+utf8.RuneCountInString(inner) {
			t.Errorf("%q: diagnostic at %#v", inner, span)
		}
	}
}
