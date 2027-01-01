package lsp

import (
	"encoding/json"
	"errors"
	"slices"
)

// Checked requests share the already scheduled analysis. Keep them on the
// server event loop so editing, completion and cancellation stay responsive.
type pendingAnalysis struct {
	generation uint64
	versions   map[string]int
	requests   []message
	retryHints map[string]bool
}

// Superseded ranges still receive a null reply. An unchanged caller will
// not trigger another hint request on its own, so remember to refresh it
// once the newest analysis is ready, even if the inferred type is the same.
func (s *Server) hintsToRefresh(next diagnosticRequest) map[string]bool {
	if !s.refreshHints {
		return nil
	}
	retry := s.pending.retryHints
	if s.pending.generation != next.generation {
		for _, request := range s.pending.requests {
			if request.Method != "textDocument/inlayHint" {
				continue
			}
			params, err := decodeParams[documentParams](request.Params)
			if err != nil {
				continue
			}
			path, err := pathFromURI(params.TextDocument.URI)
			if err != nil {
				continue
			}
			if retry == nil {
				retry = make(map[string]bool)
			}
			retry[path] = true
		}
	}
	// Closing a buffer that matches disk can leave the generation unchanged.
	for path := range retry {
		version, open := s.pending.versions[path]
		if !open || !next.targets[path] || next.versions[path] != version {
			delete(retry, path)
		}
	}
	return retry
}

func (s *Server) waitForAnalysis(request message) bool {
	if s.pending.generation == 0 || s.snapshot.Version == s.pending.generation || len(request.ID) == 0 {
		return false
	}
	switch request.Method {
	case "textDocument/definition", "textDocument/typeDefinition", "textDocument/implementation", "textDocument/references",
		"textDocument/prepareRename", "textDocument/rename", "textDocument/codeAction", "textDocument/inlayHint":
		s.pending.requests = append(s.pending.requests, request)
		return true
	}
	return false
}

// A superseded request no longer has a matching source range. Reply once
// with no result instead of applying the old cursor to a newer document.
func (s *Server) finishAnalysisRequests(current bool) error {
	requests := s.pending.requests
	s.pending = pendingAnalysis{}
	for _, request := range requests {
		if !current {
			if err := s.stream.write(success(request.ID, nil)); err != nil {
				return err
			}
			continue
		}
		if _, err := s.handle(request); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) cancelAnalysisRequest(params json.RawMessage) error {
	var cancel struct {
		ID any `json:"id"`
	}
	if len(s.pending.requests) == 0 || json.Unmarshal(params, &cancel) != nil {
		return nil
	}
	switch cancel.ID.(type) {
	case string, float64:
	default:
		return nil
	}
	for i, request := range s.pending.requests {
		var id any
		if json.Unmarshal(request.ID, &id) == nil && id == cancel.ID {
			s.pending.requests = slices.Delete(s.pending.requests, i, i+1)
			return s.stream.write(failure(request.ID, -32800, errors.New("request cancelled")))
		}
	}
	return nil
}
