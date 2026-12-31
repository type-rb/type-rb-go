package languageservice

import (
	"slices"
	"strings"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/token"
)

// WithoutSourceImports excludes already bound declarations by identity, even
// when an alias changed the local spelling. The original catalog is shared by
// sessions and must remain available after a failed or canceled submission.
func WithoutSourceImports(candidates Context, source string) Context {
	if !strings.Contains(source, "import") {
		return candidates
	}
	_, imported := sourceVisibility(source)
	bound := func(symbol Symbol) bool { return imported.localName(symbol) != "" }
	candidates.Symbols = slices.DeleteFunc(slices.Clone(candidates.Symbols), bound)
	candidates.ExplicitImports = slices.DeleteFunc(slices.Clone(candidates.ExplicitImports), bound)
	return candidates
}

// HasGenericImport reports whether the unambiguous candidate can take
// type arguments. A generic application alone is not evidence that a
// declaration with the same spelling would repair it.
func (c Context) HasGenericImport(name string) bool {
	for _, candidate := range c.Symbols {
		if candidate.Name == name && candidate.Import != nil {
			return len(candidate.typeParameters) > 0 || (candidate.Call != nil && len(candidate.Call.TypeParameters) > 0)
		}
	}
	return false
}

// Explicit imports need plain spelling, never call parentheses or a second
// import edit. Use tokens on both sides of the cursor because the path that
// disambiguates a name often follows the text being edited.
func completeExplicitImport(request CompletionRequest, word OffsetRange) ([]CompletionItem, bool) {
	source, cursor := request.Source, request.Cursor
	line := importAtCursor(source, cursor)
	if len(line) == 0 {
		return nil, false
	}
	selection, ok := selectImport(source, cursor, line, word)
	if !ok || request.ImportPathOnly && selection.inNames {
		return nil, true
	}

	// A second binding of the same declaration is invalid even with a
	// different alias. Keep the active import editable, including its suffix.
	candidates := WithoutSourceImports(request.Candidates, source[:line[0].Span.Start.Offset]+source[line[len(line)-1].Span.End.Offset:])
	type exports struct {
		root  bool
		names map[string]Symbol
	}
	packages := map[string]*exports{}
	for _, symbol := range slices.Concat(candidates.Symbols, candidates.ExplicitImports) {
		if symbol.Import == nil || symbol.Import.Path == "" {
			continue
		}
		origin := symbol.Import.Path
		if packages[origin] == nil {
			packages[origin] = &exports{names: map[string]Symbol{}}
		}
		group := packages[origin]
		group.root = group.root || symbol.Import.Symbol == ""
		group.names[symbol.Name] = symbol
	}

	var items []CompletionItem
packagesLoop:
	for origin, group := range packages {
		if selection.names == nil && !group.root {
			continue
		}
		if selection.inNames && selection.path != "" && origin != selection.path {
			continue
		}
		for name := range selection.names {
			if _, exported := group.names[name]; !exported {
				continue packagesLoop
			}
		}
		if !selection.inNames {
			items = append(items, CompletionItem{Label: origin, InsertText: origin, Kind: CompletionModule, Detail: "import path", Replacement: selection.word})
			continue
		}
		for name, symbol := range group.names {
			if !selection.names[name] {
				items = append(items, CompletionItem{Label: name, InsertText: name, Kind: symbol.Kind, Detail: origin, Replacement: selection.word})
			}
		}
	}
	return filterCompletions(items, source[selection.word.Start:cursor]), true
}

type importSelection struct {
	word    OffsetRange
	path    string
	names   map[string]bool // nil for a bare path
	inNames bool
}

// An alias belongs to the author. Only a declaration name immediately
// after a separator, or the entire path, may be replaced.
func selectImport(source string, cursor int, line []token.Token, word OffsetRange) (importSelection, bool) {
	pathStart := 1
	named := len(line) > 1 && line[1].Lexeme == "{"
	var names map[string]bool
	inNames := false
	if named {
		names = map[string]bool{}
		close := 2
		for ; close < len(line) && line[close].Lexeme != "}"; close++ {
			item := line[close]
			if item.Kind == token.Identifier && item.Span.Start.Offset != word.Start && importSeparator(line[close-1]) {
				names[item.Lexeme] = true
			}
		}
		inNames = close == len(line) || cursor <= line[close].Span.Start.Offset
		if inNames {
			previous := line[1]
			for _, item := range line[2:close] {
				if item.Span.Start.Offset >= word.Start {
					break
				}
				previous = item
			}
			if word.Start < previous.Span.End.Offset || !importSeparator(previous) {
				return importSelection{}, false
			}
		}
		if close+1 >= len(line) || line[close+1].Lexeme != "from" {
			if !inNames {
				return importSelection{}, false
			}
			pathStart = len(line)
		} else {
			pathStart = close + 2
		}
	}

	path := ""
	if pathStart < len(line) {
		pathEnd := pathStart + 1
		for pathEnd < len(line) && line[pathEnd].Lexeme != "as" {
			pathEnd++
		}
		span := OffsetRange{Start: line[pathStart].Span.Start.Offset, End: line[pathEnd-1].Span.End.Offset}
		path = source[span.Start:span.End]
		if !inNames {
			if cursor < span.Start || cursor > span.End || line[pathStart].Kind == token.String {
				return importSelection{}, false
			}
			word = span
		}
	} else if !inNames && cursor <= line[pathStart-1].Span.End.Offset {
		return importSelection{}, false
	}

	return importSelection{word: word, path: path, names: names, inNames: inNames}, true
}

func importSeparator(item token.Token) bool {
	return item.Lexeme == "{" || item.Lexeme == ","
}

// A newline ends an import unless it is inside the declaration list. Keep
// incomplete lists available and ignore import-like text in comments/strings.
func importAtCursor(source string, cursor int) []token.Token {
	if !strings.Contains(source[:cursor], "import") {
		return nil
	}
	tokens, _ := lexer.Lex([]byte(source))
	var line []token.Token
	inList := false
	for i, item := range tokens {
		switch {
		case item.Kind == token.Newline && !inList, item.Kind == token.EOF:
			if item.Span.Start.Offset >= cursor {
				return line
			}
			line = nil
		case item.Kind == token.Comment, item.Kind == token.Newline:
			continue
		case len(line) == 0:
			if item.Lexeme == "import" && item.Span.End.Offset < cursor && (i == 0 || tokens[i-1].Kind == token.Newline) {
				line = append(line, item)
			}
		default:
			line = append(line, item)
			if item.Lexeme == "{" {
				inList = true
			} else if item.Lexeme == "}" {
				inList = false
			}
		}
	}
	return line
}

// Append after the last declaration or alias, leaving its trailing comma,
// closing brace and surrounding whitespace in place.
func appendImportName(source string, stmt *ast.ImportStatement, name, newline string) (TextEdit, bool) {
	start := stmt.Span().Start.Offset
	header := source[start:stmt.PathSpan.Start.Offset]
	close := strings.LastIndexByte(header, '}')
	if close < 0 || strings.Contains(header[:close], "#") {
		return TextEdit{}, false
	}
	prefix := strings.TrimRight(header[:close], " \t,\r\n")
	offset := start + len(prefix)
	separator := ", "
	if i := strings.LastIndexByte(prefix, '\n'); i >= 0 {
		line := prefix[i+1:]
		separator = "," + newline + line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	}
	return TextEdit{Range: OffsetRange{Start: offset, End: offset}, NewText: separator + name}, true
}
