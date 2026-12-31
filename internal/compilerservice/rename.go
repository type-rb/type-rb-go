package compilerservice

import (
	"bytes"

	"github.com/type-rb/type-rb-go/internal/languageservice"
)

// VerifyRename rechecks a prospective edit in isolation. A successful check
// alone would allow a local to capture an outer binding (or the reverse).
// Require exactly the same references after translating the byte ranges.
func (s *Service) VerifyRename(original Snapshot, refs []languageservice.ReferenceInfo, replacement string) bool {
	if len(refs) == 0 || replacement == "" || original.Stale || original.HasErrors() {
		return false
	}
	s.mu.Lock()
	if original.Version != s.generation || s.snapshot == nil {
		s.mu.Unlock()
		return false
	}
	units, options := s.currentUnitsLocked(), s.options
	s.mu.Unlock()

	byPath := map[string][]int{}
	declaration := -1
	for i, ref := range refs {
		if ref.ID != refs[0].ID {
			return false
		}
		byPath[ref.Path] = append(byPath[ref.Path], i)
		if ref.Declaration {
			if declaration >= 0 {
				return false
			}
			declaration = i
		}
	}
	if declaration < 0 {
		return false
	}
	ranges := make([]languageservice.OffsetRange, len(refs))
	for i, unit := range units {
		path := cleanPath(unit.Filename)
		indexes := byPath[path]
		if len(indexes) == 0 {
			continue
		}
		if unit.CompilerOwned || unit.ExternalPackage || unit.Official {
			return false
		}
		var result bytes.Buffer
		from := 0
		for _, idx := range indexes {
			r := refs[idx].Range
			if r.Start < from || r.End <= r.Start || r.End > len(unit.Source) {
				return false
			}
			result.Write(unit.Source[from:r.Start])
			start := result.Len()
			result.WriteString(replacement)
			ranges[idx] = languageservice.OffsetRange{Start: start, End: result.Len()}
			from = r.End
		}
		result.Write(unit.Source[from:])
		units[i].Source = result.Bytes()
		delete(byPath, path)
	}
	if len(byPath) != 0 {
		return false
	}

	candidate := New(units, options).Analyze()
	if candidate.Stale || candidate.HasErrors() {
		return false
	}
	var request languageservice.SemanticRequest
	docs := make([]languageservice.SemanticDocument, 0, len(units))
	for _, unit := range units {
		path := cleanPath(unit.Filename)
		context, _ := candidate.Context(unit.ModulePath)
		source := string(unit.Source)
		docs = append(docs, languageservice.SemanticDocument{Path: path, Source: source, Mode: options.Mode, Context: context})
		if path == refs[declaration].Path {
			request = languageservice.SemanticRequest{Path: path, Source: source, Cursor: ranges[declaration].Start, Mode: options.Mode, Context: context}
		}
	}
	after, ok := languageservice.References(request, docs, true)
	if !ok || len(after) != len(refs) {
		return false
	}
	for i, ref := range after {
		if ref.Path != refs[i].Path || ref.Range != ranges[i] || ref.Declaration != refs[i].Declaration {
			return false
		}
	}
	return s.Generation() == original.Version
}
