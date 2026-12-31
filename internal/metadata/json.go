// Package metadata defines the JSON input and canonical byte contracts for
// project configuration, package manifests, and package locks.
package metadata

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"
)

// Decode validates the input before binding it to a schema. JSONC permits
// comments, but never trailing commas. RawMessage fields own their payload
// schemas; duplicate keys and invalid Unicode are still rejected everywhere.
func Decode(data []byte, destination any, jsonc bool) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("metadata JSON must be valid UTF-8")
	}
	if bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}) {
		return fmt.Errorf("metadata JSON must not contain a UTF-8 BOM")
	}
	clean, err := prepare(data, jsonc)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(clean))
	decoder.UseNumber()
	value, err := readValue(decoder, 0)
	if err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("trailing JSON content at byte %d", decoder.InputOffset())
	}
	if err := validateSchema(value, reflect.TypeOf(destination), "$", false); err != nil {
		return err
	}
	decoder = json.NewDecoder(bytes.NewReader(clean))
	decoder.DisallowUnknownFields()
	return decoder.Decode(destination)
}

func prepare(data []byte, jsonc bool) ([]byte, error) {
	clean := bytes.Clone(data)
	for i := 0; i < len(clean); i++ {
		if clean[i] == '"' {
			for i++; i < len(clean) && clean[i] != '"'; i++ {
				if clean[i] != '\\' {
					continue
				}
				i++
				if i >= len(clean) || clean[i] != 'u' {
					continue
				}
				first, ok := hexUnit(clean, i+1)
				if !ok {
					continue // The JSON parser diagnoses malformed escapes.
				}
				i += 4
				if first >= 0xdc00 && first <= 0xdfff {
					return nil, fmt.Errorf("isolated Unicode surrogate at byte %d", i-5)
				}
				if first >= 0xd800 && first <= 0xdbff {
					if i+6 >= len(clean) || clean[i+1] != '\\' || clean[i+2] != 'u' {
						return nil, fmt.Errorf("isolated Unicode surrogate at byte %d", i-5)
					}
					second, ok := hexUnit(clean, i+3)
					if !ok || second < 0xdc00 || second > 0xdfff {
						return nil, fmt.Errorf("isolated Unicode surrogate at byte %d", i-5)
					}
					i += 6
				}
			}
			continue
		}
		if !jsonc || clean[i] != '/' || i+1 == len(clean) {
			continue
		}
		if clean[i+1] == '/' {
			for ; i < len(clean) && clean[i] != '\n' && clean[i] != '\r'; i++ {
				clean[i] = ' '
			}
			i--
		} else if clean[i+1] == '*' {
			start := i
			clean[i], clean[i+1] = ' ', ' '
			i += 2
			for i+1 < len(clean) && !(clean[i] == '*' && clean[i+1] == '/') {
				if clean[i] != '\n' && clean[i] != '\r' {
					clean[i] = ' '
				}
				i++
			}
			if i+1 >= len(clean) {
				return nil, fmt.Errorf("unterminated JSONC comment at byte %d", start)
			}
			clean[i], clean[i+1] = ' ', ' '
			i++
		}
	}
	return clean, nil
}

func hexUnit(data []byte, start int) (uint16, bool) {
	if start+4 > len(data) {
		return 0, false
	}
	var value uint16
	for _, c := range data[start : start+4] {
		value <<= 4
		switch {
		case c >= '0' && c <= '9':
			value += uint16(c - '0')
		case c >= 'a' && c <= 'f':
			value += uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			value += uint16(c-'A') + 10
		default:
			return 0, false
		}
	}
	return value, true
}

func readValue(decoder *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, fmt.Errorf("metadata JSON exceeds 128 nesting levels")
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delimiter, container := token.(json.Delim)
	if !container {
		return token, nil
	}
	if delimiter == '{' {
		result := map[string]any{}
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			key, ok := token.(string)
			if !ok {
				return nil, fmt.Errorf("expected JSON object key at byte %d", decoder.InputOffset())
			}
			if _, found := result[key]; found {
				return nil, fmt.Errorf("duplicate JSON key %q at byte %d", key, decoder.InputOffset())
			}
			value, err := readValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			result[key] = value
		}
		_, err := decoder.Token()
		return result, err
	}
	if delimiter == '[' {
		result := []any{}
		for decoder.More() {
			value, err := readValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			result = append(result, value)
		}
		_, err := decoder.Token()
		return result, err
	}
	return nil, fmt.Errorf("unexpected JSON delimiter at byte %d", decoder.InputOffset())
}

var rawMessageType = reflect.TypeOf(json.RawMessage{})
var unmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()

func validateSchema(value any, schema reflect.Type, path string, nonempty bool) error {
	if schema == nil {
		return fmt.Errorf("metadata JSON needs a destination schema")
	}
	for schema.Kind() == reflect.Pointer {
		schema = schema.Elem()
	}
	if schema == rawMessageType {
		return nil
	}
	custom := reflect.PointerTo(schema).Implements(unmarshalerType)
	if value == nil {
		if custom {
			return nil // The explicit union decoder owns nullable variants.
		}
		return fmt.Errorf("%s must not be null", path)
	}
	switch schema.Kind() {
	case reflect.Struct:
		object, ok := value.(map[string]any)
		if !ok {
			if custom {
				return nil // Such as a version string or database URL.
			}
			return fmt.Errorf("%s must be an object", path)
		}
		fields := map[string]reflect.StructField{}
		for i := 0; i < schema.NumField(); i++ {
			field := schema.Field(i)
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if field.PkgPath != "" || name == "-" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			fields[name] = field
		}
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			field, found := fields[key]
			if !found {
				return fmt.Errorf("unknown field %q at %s", key, path)
			}
			if err := validateSchema(object[key], field.Type, path+"."+key, field.Tag.Get("metadata") == "nonempty"); err != nil {
				return err
			}
		}
	case reflect.Map:
		if object, ok := value.(map[string]any); ok {
			keys := make([]string, 0, len(object))
			for key := range object {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				if err := validateSchema(object[key], schema.Elem(), path+"["+key+"]", false); err != nil {
					return err
				}
			}
		}
	case reflect.Slice, reflect.Array:
		if array, ok := value.([]any); ok {
			if nonempty && len(array) == 0 {
				return fmt.Errorf("%s must not be empty", path)
			}
			for i, item := range array {
				if err := validateSchema(item, schema.Elem(), fmt.Sprintf("%s[%d]", path, i), false); err != nil {
					return err
				}
			}
		}
	case reflect.String:
		if nonempty && value == "" {
			return fmt.Errorf("%s must not be empty", path)
		}
	}
	return nil
}
