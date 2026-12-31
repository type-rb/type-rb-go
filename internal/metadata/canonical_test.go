package metadata

import (
	"strings"
	"testing"
)

func TestCanonicalUnicodeAndEscaping(t *testing.T) {
	// U+1F600 sorts before U+E000 in UTF-16, and after it in UTF-8.
	value := map[string]any{"\ue000": 2, "😀": 1, "ascii": "<>&\u2028\u2029\b\t\n\f\r\x00\"\\"}
	got, err := Canonical(value)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"ascii\":\"<>&\u2028\u2029\\b\\t\\n\\f\\r\\u0000\\\"\\\\\",\"😀\":1,\"\ue000\":2}"
	if string(got) != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCanonicalKeepsArrayOrderAndUnicodeSpelling(t *testing.T) {
	got, err := Canonical([]any{map[string]any{"z": true, "a": nil}, "e\u0301", "é"})
	if err != nil || string(got) != `[{"a":null,"z":true},"é","é"]` {
		t.Fatalf("unexpected canonical array: %s, %v", got, err)
	}
	for _, value := range []any{1.5, "\xff", map[string]any{"\xff": 1}, 9007199254740992} {
		if _, err := Canonical(value); err == nil {
			t.Fatalf("accepted invalid model value %v", value)
		}
	}
	if strings.Contains(string(got), `\u00e9`) {
		t.Fatal("canonical strings must keep valid non-control Unicode")
	}
}
