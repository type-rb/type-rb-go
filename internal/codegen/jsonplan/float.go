// Package jsonplan projects checked codecs onto the parts needed while
// converting parsed numbers, before the ordinary typed decoder runs.
package jsonplan

import "github.com/type-rb/type-rb-go/internal/ir"

type Field struct {
	Name  string
	Shape string
}

// FloatShape emits only branches ending in Float. In particular, object
// keys that look like indices must not match an array element, and unknown
// record fields must keep the untyped parser's range checks.
func FloatShape(schema *ir.CodecSchema, emit func(kind, element string, fields []Field) string) string {
	switch schema.Kind {
	case "float":
		return emit(schema.Kind, "", nil)
	case "array", "hash":
		if element := FloatShape(schema.Element, emit); element != "" {
			return emit(schema.Kind, element, nil)
		}
	case "record":
		var fields []Field
		for _, field := range schema.Fields {
			if shape := FloatShape(field.Schema, emit); shape != "" {
				fields = append(fields, Field{field.WireName, shape})
			}
		}
		if len(fields) > 0 {
			return emit(schema.Kind, "", fields)
		}
	}
	return ""
}
