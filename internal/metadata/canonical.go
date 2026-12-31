package metadata

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// Canonical emits RFC 8785 bytes for the metadata model: objects, arrays,
// strings, booleans, null and integers in the portable safe-integer range.
// It deliberately does not expose a general floating-point JSON API.
func Canonical(value any) ([]byte, error) {
	var buffer bytes.Buffer
	if err := writeValue(&buffer, value); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func writeValue(buffer *bytes.Buffer, value any) error {
	switch value := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(value))
		for key := range value {
			if !utf8.ValidString(key) {
				return fmt.Errorf("invalid UTF-8 metadata key")
			}
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool { return utf16Less(keys[i], keys[j]) })
		buffer.WriteByte('{')
		for i, key := range keys {
			if i != 0 {
				buffer.WriteByte(',')
			}
			writeString(buffer, key)
			buffer.WriteByte(':')
			if err := writeValue(buffer, value[key]); err != nil {
				return err
			}
		}
		buffer.WriteByte('}')
	case []any:
		buffer.WriteByte('[')
		for i, item := range value {
			if i != 0 {
				buffer.WriteByte(',')
			}
			if err := writeValue(buffer, item); err != nil {
				return err
			}
		}
		buffer.WriteByte(']')
	case string:
		if !utf8.ValidString(value) {
			return fmt.Errorf("invalid UTF-8 metadata string")
		}
		writeString(buffer, value)
	case int:
		if int64(value) < -9007199254740991 || int64(value) > 9007199254740991 {
			return fmt.Errorf("metadata integer outside safe range")
		}
		buffer.WriteString(strconv.Itoa(value))
	case bool:
		buffer.WriteString(strconv.FormatBool(value))
	case nil:
		buffer.WriteString("null")
	default:
		return fmt.Errorf("unsupported metadata model value %T", value)
	}
	return nil
}

func utf16Less(left, right string) bool {
	a, b := utf16.Encode([]rune(left)), utf16.Encode([]rune(right))
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

func writeString(buffer *bytes.Buffer, value string) {
	const hex = "0123456789abcdef"
	buffer.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"', '\\':
			buffer.WriteByte('\\')
			buffer.WriteRune(r)
		case '\b':
			buffer.WriteString(`\b`)
		case '\t':
			buffer.WriteString(`\t`)
		case '\n':
			buffer.WriteString(`\n`)
		case '\f':
			buffer.WriteString(`\f`)
		case '\r':
			buffer.WriteString(`\r`)
		default:
			if r < 0x20 {
				buffer.WriteString(`\u00`)
				buffer.WriteByte(hex[r>>4])
				buffer.WriteByte(hex[r&15])
			} else {
				buffer.WriteRune(r)
			}
		}
	}
	buffer.WriteByte('"')
}
