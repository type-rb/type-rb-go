package metadata

import (
	"encoding/json"
	"strings"
	"testing"
)

type inputSchema struct {
	Name    string                     `json:"name"`
	Modes   []string                   `json:"modes" metadata:"nonempty"`
	Options map[string]json.RawMessage `json:"options"`
}

func TestDecodeStrictInput(t *testing.T) {
	cases := []struct {
		name, source string
		jsonc        bool
		want         string
	}{
		{"duplicate", `{"name":"a","name":"b"}`, false, "duplicate"},
		{"escaped duplicate", `{"name":"a","n\u0061me":"b"}`, false, "duplicate"},
		{"opaque duplicate", `{"options":{"x":{"item":1,"item":2}}}`, false, "duplicate"},
		{"case", `{"NAME":"a"}`, false, "unknown field"},
		{"unknown", `{"extra":1}`, false, "unknown field"},
		{"null", `{"modes":null}`, false, "must not be null"},
		{"empty", `{"modes":[]}`, false, "must not be empty"},
		{"trailing", `{} {}`, false, "trailing JSON"},
		{"trailing null", `{} null`, true, "trailing JSON"},
		{"unterminated comment", `{} /*`, true, "unterminated"},
		{"comment in JSON", `{} // comment`, false, "trailing JSON"},
		{"trailing comma", `{"name":"a",}`, true, "invalid character"},
		{"joined tokens", `{"name":1/*comment*/2}`, true, "invalid character"},
		{"high surrogate", `{"name":"\ud800"}`, false, "surrogate"},
		{"low surrogate", `{"name":"\udc00"}`, false, "surrogate"},
		{"bad pair", `{"name":"\ud800\u0041"}`, false, "surrogate"},
		{"BOM", "\xef\xbb\xbf{}", false, "BOM"},
		{"invalid UTF8", "{\"name\":\"\xff\"}", false, "UTF-8"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var result inputSchema
			err := Decode([]byte(test.source), &result, test.jsonc)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want error containing %q", err, test.want)
			}
		})
	}
}

func TestDecodeJSONCAndOpaquePayload(t *testing.T) {
	source := "/* before */ {\n\"name\":\"/*literal*/ \\ud83d\\ude00\", // comment\n\"options\":{\"x\":{\"Unowned\":1,\"nullable\":null}}}\n// after"
	var result inputSchema
	if err := Decode([]byte(source), &result, true); err != nil {
		t.Fatal(err)
	}
	if result.Name != "/*literal*/ 😀" || !strings.Contains(string(result.Options["x"]), "Unowned") {
		t.Fatalf("unexpected decoded value: %#v", result)
	}
	if err := Decode([]byte(`{"name":"\\ud800"}`), &result, false); err != nil || result.Name != `\ud800` {
		t.Fatalf("escaped backslash was interpreted as Unicode: %q, %v", result.Name, err)
	}
}
