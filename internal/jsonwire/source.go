package jsonwire

import _ "embed"

const Path = "trb/runtime/jsonwire"

//go:embed writer.go
var source string

// Source supplies the same writer to generated Go projects.
func Source() []byte { return []byte(source) }
