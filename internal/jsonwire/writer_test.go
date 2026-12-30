package jsonwire

import (
	"encoding/json"
	"encoding/json/jsontext"
	"math"
	"testing"
)

func TestNumberAndStringSpelling(t *testing.T) {
	for _, v := range []any{
		math.Copysign(0, -1), math.SmallestNonzeroFloat64, math.MaxFloat64,
		1e-7, 1e-6, 1e20, 1e21, math.Nextafter(1e-6, 0), math.Nextafter(1e21, 0),
		int64(-9007199254740991), int64(9007199254740991),
		"\x00\b\t\n\f\r\x1f\x7f\"\\/<>&\u2028\u2029", "\xe2\x82", "\xed\xa0\x80", "\xffX\xfe",
	} {
		input, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		want := jsontext.Value(input)
		if err := want.Canonicalize(); err != nil {
			t.Fatal(err)
		}
		got, failure := Encode(v, func(w *Writer[any], value any) *Error {
			switch x := value.(type) {
			case string:
				w.String(x)
			case int64:
				return w.Integer(x)
			case float64:
				return w.Float(x)
			}
			return nil
		})
		if failure != nil || got != string(want) {
			t.Errorf("%#v: got %q, %v, want %q", v, got, failure, want)
		}
	}
}

func TestObjectOrderUsesUnescapedUTF16Names(t *testing.T) {
	fields := map[string]string{}
	for _, prefix := range []string{"", "shared", "😀"} {
		for _, key := range []string{"", "\r", "1", "10", "2", "\\", "é", "\ud7ff", "\ue000", "～", "\uffff", "𐀀", "😀", "\U0010ffff"} {
			fields[prefix+key] = key
		}
	}
	input, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	want := jsontext.Value(input)
	if err := want.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	w := Writer[string]{write: func(w *Writer[string], s string) *Error {
		w.String(s)
		return nil
	}}
	if err := w.Object(fields); err != nil || string(w.buf) != string(want) {
		t.Errorf("got %s, %v, want %s", w.buf, err, want)
	}
}
