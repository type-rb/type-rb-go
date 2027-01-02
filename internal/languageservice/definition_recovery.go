package languageservice

import (
	"cmp"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/resolver"
	"github.com/type-rb/type-rb-go/internal/token"
)

// MatchesSource reports whether checked locations in this context refer to
// the exact text of this file, even if another module failed to check.
func (c Context) MatchesSource(path, source string) bool {
	return c.checked.matches(path, source)
}

// RecoverDefinition handles a failed project check without consulting prior
// offsets. Use only current checked dispatch for members, and limit syntax
// recovery to lexical bindings, project paths and unambiguous direct calls.
func RecoverDefinition(request SemanticRequest, lookup func(string) (SemanticDocument, bool)) (DefinitionInfo, bool) {
	if request.Path == "" || request.Cursor < 0 || request.Cursor > len(request.Source) {
		return DefinitionInfo{}, false
	}
	program, _, literals := parseEditorSource(request.Source)
	request.Context.literalNames = literals
	for _, statement := range program.Statements {
		node, ok := statement.(*ast.ImportStatement)
		if ok && node.PathSpan.Start.Offset <= request.Cursor && request.Cursor <= node.PathSpan.End.Offset {
			target, found := lookup(node.Path)
			origin := tokenOffsetRange(node.PathSpan)
			return DefinitionInfo{Path: target.Path, Origin: &origin}, found
		}
	}
	tokens, item, projected, ok := definitionTokenAt(request, program.Tokens)
	if !ok || item.Kind != token.Identifier {
		return DefinitionInfo{}, false
	}
	if marker, _ := memberReceiver(projected, item.Span.Start.Offset); marker != "" || callArgumentLabel(request, tokens, item) != nil {
		if checked, _, ok := checkedAt(request); ok {
			return definitionInfo(checked), true
		}
		return DefinitionInfo{}, false
	}
	if local, found := lexicalDefinition(request.Path, tokens, item); found {
		return definitionInfo(local), true
	}
	if !directCall(tokens, item) || classScopeAt(program.Statements, "", request.Cursor) != nil {
		return DefinitionInfo{}, false
	}
	path, name := request.Path, item.Lexeme
	var imported *ast.ImportStatement
	for _, statement := range program.Statements {
		node, ok := statement.(*ast.ImportStatement)
		if !ok {
			continue
		}
		for _, symbol := range node.Symbols {
			if cmp.Or(node.SymbolAliases[symbol], symbol) != item.Lexeme {
				continue
			}
			if imported != nil || privateName(symbol) || symbol == "main" {
				return DefinitionInfo{}, false
			}
			imported, name = node, symbol
		}
	}
	if imported != nil {
		if _, conflict := resolver.CollectExports(program.Statements)[item.Lexeme]; conflict {
			return DefinitionInfo{}, false
		}
		target, found := lookup(imported.Path)
		if !found || target.Path == "" || target.Path == request.Path {
			return DefinitionInfo{}, false
		}
		path = target.Path
		program, _ = parser.Parse([]byte(target.Source))
	}
	var declaration *ast.MethodStatement
	for _, statement := range program.Statements {
		switch node := statement.(type) {
		case *ast.MethodStatement:
			if node.Name != name {
				continue
			}
			if declaration != nil || node.Class {
				return DefinitionInfo{}, false
			}
			declaration = node
		case *ast.VariableStatement:
			if node.Name == name {
				return DefinitionInfo{}, false
			}
		}
	}
	if declaration == nil {
		return DefinitionInfo{}, false
	}
	t, ok := declarationToken(program.Tokens, name, declaration.Span())
	if !ok {
		return DefinitionInfo{}, false
	}
	return definitionInfo(sourceDefinition(path, name, t.Span)), true
}

func directCall(tokens []token.Token, item token.Token) bool {
	for i, t := range tokens {
		if t.Span.Start.Offset == item.Span.Start.Offset {
			previous, next := previousSemanticToken(tokens, i-1), nextSemanticToken(tokens, i+1)
			return next >= 0 && tokens[next].Lexeme == "(" && (previous < 0 || tokens[previous].Lexeme != "def")
		}
	}
	return false
}
