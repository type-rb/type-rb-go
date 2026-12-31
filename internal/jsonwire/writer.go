// Package jsonwire writes TypeRB JSON from generated and interpreted values.
package jsonwire

import (
	"encoding/json/jsontext"
	"math"
	"slices"
	"strconv"
	"strings"
)

type Error struct {
	Message string
	Path    string
}

// Writer borrows the caller's values. The adapter only unpacks one tag at a
// time, so neither backend needs to copy the document into an intermediate tree.
type Writer[T any] struct {
	write func(*Writer[T], T) *Error
	buf   []byte
	keys  []string
}

func Encode[T any](value T, write func(*Writer[T], T) *Error) (string, *Error) {
	w := Writer[T]{write: write, buf: make([]byte, 0, 128)}
	if err := write(&w, value); err != nil {
		return "", err
	}
	return string(w.buf), nil
}

func (w *Writer[T]) Null() {
	w.buf = append(w.buf, "null"...)
}

func (w *Writer[T]) Boolean(b bool) {
	w.buf = strconv.AppendBool(w.buf, b)
}

func (w *Writer[T]) Integer(n int64) *Error {
	if n < -9007199254740991 || n > 9007199254740991 {
		return &Error{Message: "JSON integer is outside the portable range"}
	}
	w.buf = strconv.AppendInt(w.buf, n, 10)
	return nil
}

func (w *Writer[T]) Float(f float64) *Error {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return &Error{Message: "JSON Float must be finite"}
	}
	if f == 0 {
		w.buf = append(w.buf, '0')
	} else if a := math.Abs(f); a >= 1e-6 && a < 1e21 {
		w.buf = strconv.AppendFloat(w.buf, f, 'f', -1, 64)
	} else {
		w.buf = strconv.AppendFloat(w.buf, f, 'e', -1, 64)
		// strconv pads single-digit exponents, e.g. e-07.
		if n := len(w.buf); w.buf[n-4] == 'e' && w.buf[n-2] == '0' {
			w.buf[n-2] = w.buf[n-1]
			w.buf = w.buf[:n-1]
		}
	}
	return nil
}

func (w *Writer[T]) String(s string) {
	// AppendQuote completes the string even on invalid UTF-8, replacing
	// each invalid byte with U+FFFD as required by the existing codec.
	w.buf, _ = jsontext.AppendQuote(w.buf, s)
}

func (w *Writer[T]) Array(items []T) *Error {
	w.buf = append(w.buf, '[')
	for i, item := range items {
		if i > 0 {
			w.buf = append(w.buf, ',')
		}
		if err := w.write(w, item); err != nil {
			err.Path = "/" + strconv.Itoa(i) + err.Path
			return err
		}
	}
	w.buf = append(w.buf, ']')
	return nil
}

func (w *Writer[T]) Object(fields map[string]T) *Error {
	// Keep parent keys live while reusing the tail for sibling objects.
	base := len(w.keys)
	w.keys = slices.Grow(w.keys, len(fields))
	for key := range fields {
		w.keys = append(w.keys, key)
	}
	slices.SortFunc(w.keys[base:], compareNames)
	w.buf = append(w.buf, '{')
	for i, key := range w.keys[base:] {
		if i > 0 {
			w.buf = append(w.buf, ',')
		}
		w.String(key)
		w.buf = append(w.buf, ':')
		if err := w.write(w, fields[key]); err != nil {
			err.Path = "/" + strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1") + err.Path
			return err
		}
	}
	w.keys = w.keys[:base]
	w.buf = append(w.buf, '}')
	return nil
}

// ObjectKeys orders decoded keys before converting any child or escaping its path.
func ObjectKeys(fields map[string]any) []string {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, compareNames)
	return keys
}

// At the first differing UTF-8 byte, supplementary characters sort before
// U+E000..U+FFFF in UTF-16. All other pairs of valid strings agree.
func compareNames(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		x, y := a[i], b[i]
		if x == y {
			continue
		}
		if x >= 0xee && y >= 0xee && (x >= 0xf0) != (y >= 0xf0) {
			if x >= 0xf0 {
				return -1
			}
			return 1
		}
		return int(x) - int(y)
	}
	return len(a) - len(b)
}
