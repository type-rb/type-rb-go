package compilerservice

import (
	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/languageservice"
)

// VerifyImport checks the proposed insertion against the current overlays.
// The checked contexts may be from the last valid program. Never publish
// this trial or let an obsolete result update the live session.
func (s *Service) VerifyImport(original Snapshot, path string, use int, edit languageservice.TextEdit) bool {
	at := edit.Range.Start
	if at < 0 || at > use || at != edit.Range.End || edit.NewText == "" {
		return false
	}
	s.mu.Lock()
	if original.Version != s.generation || s.snapshot == nil {
		s.mu.Unlock()
		return false
	}
	units, options := s.currentUnitsLocked(), s.options
	s.mu.Unlock()

	path = cleanPath(path)
	for i, unit := range units {
		if cleanPath(unit.Filename) != path {
			continue
		}
		if unit.CompilerOwned || unit.ExternalPackage || unit.Official || use >= len(unit.Source) {
			return false
		}
		updated := make([]byte, 0, len(unit.Source)+len(edit.NewText))
		updated = append(updated, unit.Source[:at]...)
		updated = append(updated, edit.NewText...)
		units[i].Source = append(updated, unit.Source[at:]...)
		_, err := compiler.AnalyzeProject(units, options)
		for _, next := range diagnosticsFor(err) {
			if next.Severity == diagnostic.Error && !existingImportError(original.Diagnostics, next, path, at, use, len(edit.NewText)) {
				return false
			}
		}
		return s.Generation() == original.Version
	}
	return false
}

// An unrelated diagnostic may remain, shifted by the inserted bytes.
// A new error, including a rejected constructor call, invalidates the fix.
func existingImportError(before []diagnostic.Diagnostic, next diagnostic.Diagnostic, path string, at, use, inserted int) bool {
	for _, prev := range before {
		if prev.Severity != diagnostic.Error || prev.Code != next.Code || prev.Message != next.Message || cleanPath(prev.Path) != cleanPath(next.Path) {
			continue
		}
		offset := prev.Span.Start.Offset
		if cleanPath(prev.Path) == path {
			if offset == use {
				continue
			}
			if offset >= at {
				offset += inserted
			}
		}
		if offset == next.Span.Start.Offset {
			return true
		}
	}
	return false
}
