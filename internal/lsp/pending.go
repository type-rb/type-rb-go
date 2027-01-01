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
	requests   []message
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
