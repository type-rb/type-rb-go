package codegen

import (
	"sort"

	"github.com/type-rb/type-rb-go/internal/codegen/effectplan"
	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/jsonwire"
	"github.com/type-rb/type-rb-go/internal/nativefs"
)

// SupportFile is a compiler-owned target source, not a portable source module
// and not a provider artifact. Path is relative to the generated project root.
type SupportFile struct {
	Path   string
	Output []byte
}

func nativeSupport(programs []*ir.Program) ([]SupportFile, map[string]string) {
	if len(programs) == 0 || programs[0].Mode != "go" {
		return nil, nil
	}
	usesJSONWire := func(name string) bool {
		switch name {
		case "trb.internal.json.stringify", "trb.internal.json.parse", "trb.internal.json.parse_jsonc":
			return true
		}
		return false
	}
	var locks, json bool
	plan := effectplan.Analyze(programs, effectplan.Options{Intrinsic: func(name string) bool {
		return name == "trb.std.dir.try_lock" || usesJSONWire(name)
	}})
	for call := range plan.Calls {
		name := anchoredIntrinsic(call.Callee)
		locks = locks || name == "trb.std.dir.try_lock"
		json = json || usesJSONWire(name)
	}
	var files []SupportFile
	if json {
		files = append(files, SupportFile{Path: jsonwire.Path + "/writer.go", Output: jsonwire.Source()})
	}
	if !locks {
		return files, nil
	}
	sources := nativefs.Sources()
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		files = append(files, SupportFile{Path: "trb/runtime/nativefs/" + name, Output: sources[name]})
	}
	return files, map[string]string{nativefs.ModulePath: nativefs.ModuleVersion}
}
