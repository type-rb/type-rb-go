package stringliteral

import "testing"

func TestQuoteRoundTrip(t *testing.T) {
	for r := rune(0); r <= 0xff; r++ {
		text := string(r) + "\\#{name} #@ #$ \u200b\ufeff\u2028\u2029😀"
		quoted := Quote(text)
		if got, err := Unquote(quoted); err != nil || got != text {
			t.Fatalf("Unquote(%s) = %q, %v", quoted, got, err)
		}
	}
}
