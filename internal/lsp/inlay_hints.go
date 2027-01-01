package lsp

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/type-rb/type-rb-go/internal/compilerservice"
	"github.com/type-rb/type-rb-go/internal/languageservice"
)

func (s *Server) inlayHints(request message) error {
	// Missing coordinates must not silently become the start of the file.
	missing := position{Line: -1, Character: -1}
	params := inlayHintParams{Range: &rangeValue{Start: missing, End: missing}}
	if err := json.Unmarshal(request.Params, &params); err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	r := params.Range
	if r == nil || r.Start.Line < 0 || r.Start.Character < 0 || r.End.Line < 0 || r.End.Character < 0 ||
		r.End.Line < r.Start.Line || r.End.Line == r.Start.Line && r.End.Character < r.Start.Character {
		return s.stream.write(failure(request.ID, -32602, errors.New("invalid inlay hint range")))
	}
	doc, ok := s.document(path)
	snapshot, current := s.currentAnalyzedSnapshot()
	if !ok || !current {
		return s.stream.write(success(request.ID, []inlayHint{}))
	}
	if _, open := s.documents[path]; s.refreshHints && open {
		doc.hintsRequested = true
		s.documents[path] = doc
	}
	hints := snapshot.NavigationContext(doc.unit.ModulePath).TypeHints(path, string(doc.source))
	return s.stream.write(success(request.ID, protocolTypeHints(doc.source, hints, *r)))
}

func protocolTypeHints(source []byte, hints []languageservice.TypeHint, r rangeValue) []inlayHint {
	const typeKind = 1
	start, end := offsetAt(source, r.Start), offsetAt(source, r.End)
	result := []inlayHint{}
	// Walk the ordered offsets once, including when several hints share a
	// line with non-BMP characters.
	var pos position
	last := 0
	for _, hint := range hints {
		if hint.Offset >= end {
			break
		}
		if hint.Offset < start {
			continue
		}
		delta := positionAt(source[last:hint.Offset], hint.Offset-last)
		if delta.Line == 0 {
			delta.Character += pos.Character
		}
		pos = position{Line: pos.Line + delta.Line, Character: delta.Character}
		result = append(result, inlayHint{Position: pos, Label: ": " + hint.Type, Kind: typeKind})
		last = hint.Offset
	}
	return result
}

// Editors request fresh hints when a document changes. An edit to an
// imported file can also change types in an untouched caller. Only request
// a workspace refresh for changed hints or a superseded hint request.
func (s *Server) inlayHintsChanged(previous, current compilerservice.Snapshot) bool {
	if !s.refreshHints || previous.Version == current.Version {
		return false
	}
	if len(s.pending.retryHints) > 0 {
		return true
	}
	for path, doc := range s.documents {
		if !doc.hintsRequested {
			continue
		}
		source, module := string(doc.source), doc.unit.ModulePath
		before := previous.NavigationContext(module).TypeHints(path, source)
		after := current.NavigationContext(module).TypeHints(path, source)
		if !slices.Equal(before, after) {
			return true
		}
	}
	return false
}
