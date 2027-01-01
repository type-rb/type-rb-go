package orm

import (
	"fmt"

	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/token"
)

type providerDiagnosticError struct {
	diagnostics []diagnostic.Diagnostic
}

func (e *providerDiagnosticError) Error() string {
	if e == nil || len(e.diagnostics) == 0 {
		return "ORM declaration analysis failed"
	}
	return e.diagnostics[0].Message
}

// Diagnostics exposes provider failures to the compiler without coupling the
// provider interface to one diagnostic implementation.
func (e *providerDiagnosticError) Diagnostics() []diagnostic.Diagnostic {
	if e == nil {
		return nil
	}
	return append([]diagnostic.Diagnostic(nil), e.diagnostics...)
}

func missingModelReference(module, name string, span token.Span) error {
	return &providerDiagnosticError{diagnostics: []diagnostic.Diagnostic{{
		Code: diagnostic.TypeError, Severity: diagnostic.Error,
		Path: module, Span: span,
		Message: fmt.Sprintf("name %s is not declared or imported", name),
	}}}
}
