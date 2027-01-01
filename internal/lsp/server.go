// Package lsp adapts the shared compiler and language services to the Language
// Server Protocol. Protocol transport remains separate from project discovery.
package lsp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/compilerservice"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/formatter"
	"github.com/type-rb/type-rb-go/internal/languageservice"
	"github.com/type-rb/type-rb-go/internal/lexer"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/resolver"
	"github.com/type-rb/type-rb-go/internal/target"
	"github.com/type-rb/type-rb-go/internal/testsuite"
	"github.com/type-rb/type-rb-go/internal/token"
)

type UnitResolver func(filename string, source []byte) (compiler.SourceUnit, error)

// WorkspaceResolver rebuilds a complete workspace snapshot. Open document
// contents are keyed by clean absolute filenames and take precedence over
// filesystem contents when the adapter loads the snapshot.
type WorkspaceResolver func(overlays map[string][]byte) ([]compiler.SourceUnit, error)

type Options struct {
	Mode             string
	Version          string
	Units            []compiler.SourceUnit
	CompilerOptions  compiler.Options
	ExcludedRoots    []string
	IncludedFiles    []string
	ResolveUnit      UnitResolver
	ResolveWorkspace WorkspaceResolver
	// BackgroundDiagnostics keeps full-project analysis off the JSON-RPC
	// request path. Interactive editor transports should enable it; direct
	// adapters and focused tests may keep synchronous diagnostics.
	BackgroundDiagnostics bool
	Input                 io.Reader
	Output                io.Writer
}

type document struct {
	uri            string
	unit           compiler.SourceUnit
	source         []byte
	version        int
	hintsRequested bool
}

type Server struct {
	mode                 string
	version              string
	stream               *rpcStream
	compiler             *compilerservice.Service
	resolveUnit          UnitResolver
	resolveWorkspace     WorkspaceResolver
	sourceRoot           string
	packageAliases       map[string]string
	excludedRoots        []string
	includedFiles        map[string]bool
	documents            map[string]document
	base                 map[string]compiler.SourceUnit
	fileRootFiles        map[string]bool
	published            map[string]string
	definitionLinks      bool
	typeDefinitionLinks  bool
	refreshHints         bool
	documentChanges      bool
	snapshot             compilerservice.Snapshot
	diagnostics          *diagnosticCoordinator
	pending              pendingAnalysis
	runSupported         bool
	standardCandidates   languageservice.Context
	completionCandidates completionCandidateCache
}

type completionCandidateCache struct {
	generation uint64
	modulePath string
	context    languageservice.Context
	valid      bool
}

const textDocumentSyncIncremental = 2

const (
	fileChangeCreated = 1
	fileChangeChanged = 2
	fileChangeDeleted = 3
)

func New(options Options) *Server {
	base := make(map[string]compiler.SourceUnit, len(options.Units))
	for _, unit := range options.Units {
		unit.Filename = cleanPath(unit.Filename)
		base[unit.Filename] = unit
	}
	sourceRoot := ""
	if options.CompilerOptions.SourceRoot != "" {
		sourceRoot = cleanPath(options.CompilerOptions.SourceRoot)
	}
	excludedRoots := make([]string, 0, len(options.ExcludedRoots))
	for _, root := range options.ExcludedRoots {
		if root != "" {
			excludedRoots = append(excludedRoots, cleanPath(root))
		}
	}
	includedFiles := make(map[string]bool, len(options.IncludedFiles))
	for _, filename := range options.IncludedFiles {
		if filename != "" {
			includedFiles[cleanPath(filename)] = true
		}
	}
	server := &Server{
		mode: options.Mode, version: options.Version,
		stream:   newRPCStream(options.Input, options.Output),
		compiler: compilerservice.New(options.Units, options.CompilerOptions), resolveUnit: options.ResolveUnit,
		resolveWorkspace: options.ResolveWorkspace, packageAliases: cloneStringMap(options.CompilerOptions.PackageAliases),
		sourceRoot: sourceRoot, excludedRoots: excludedRoots, includedFiles: includedFiles,
		documents: map[string]document{}, base: base, fileRootFiles: initialFileRootFiles(base, options.ResolveWorkspace != nil), published: map[string]string{},
		runSupported:       target.IsBuilt(options.Mode) && (options.Mode != "typescript" || options.CompilerOptions.TypeScriptRuntime != "browser"),
		standardCandidates: languageservice.StandardImportCandidates(options.Mode),
	}
	if options.BackgroundDiagnostics {
		server.diagnostics = newDiagnosticCoordinator(diagnosticDebounce, server.compiler.AnalyzeOnce, server.compiler.Generation)
	}
	return server
}

func cloneStringMap(values map[string]string) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func initialFileRootFiles(base map[string]compiler.SourceUnit, dynamic bool) map[string]bool {
	if !dynamic {
		return nil
	}
	files := make(map[string]bool, len(base))
	for path := range base {
		files[path] = true
	}
	return files
}

func (s *Server) Run() error {
	s.diagnostics.Start()
	defer s.diagnostics.Stop(diagnosticShutdownGrace)
	type readResult struct {
		request message
		err     error
	}
	reads := make(chan readResult)
	readAcknowledged := make(chan struct{}, 1)
	readerStop := make(chan struct{})
	defer close(readerStop)
	go func() {
		for {
			request, err := s.stream.read()
			select {
			case reads <- readResult{request: request, err: err}:
			case <-readerStop:
				return
			}
			if err != nil {
				return
			}
			select {
			case <-readAcknowledged:
			case <-readerStop:
				return
			}
		}
	}()
	for {
		select {
		case read := <-reads:
			if errors.Is(read.err, io.EOF) {
				return nil
			}
			if read.err != nil {
				return read.err
			}
			exit, err := s.handle(read.request)
			if err != nil {
				return err
			}
			if exit {
				return nil
			}
			readAcknowledged <- struct{}{}
		case result, open := <-s.diagnostics.Results():
			if !open {
				s.diagnostics = nil
				continue
			}
			if err := s.applyDiagnosticResult(result); err != nil {
				return err
			}
		}
	}
}

func (s *Server) handle(request message) (bool, error) {
	if s.waitForAnalysis(request) {
		return false, nil
	}
	switch request.Method {
	case "initialize":
		var params initializeParams
		if len(request.Params) != 0 {
			decoded, err := decodeParams[initializeParams](request.Params)
			if err != nil {
				return false, s.stream.write(failure(request.ID, -32602, err))
			}
			params = decoded
		}
		s.definitionLinks = params.Capabilities.TextDocument.Definition.LinkSupport
		s.typeDefinitionLinks = params.Capabilities.TextDocument.TypeDefinition.LinkSupport
		s.refreshHints = params.Capabilities.Workspace.InlayHint.RefreshSupport
		s.documentChanges = params.Capabilities.Workspace.WorkspaceEdit.DocumentChanges
		return false, s.stream.write(success(request.ID, initializeResult{
			Capabilities: serverCapabilities{
				TextDocumentSync:          textDocumentSyncOptions{OpenClose: true, Change: textDocumentSyncIncremental, Save: true},
				CompletionProvider:        completionOptions{TriggerCharacters: []string{".", ":", "/", "@"}},
				HoverProvider:             true,
				SignatureHelpProvider:     signatureOptions{TriggerCharacters: []string{"(", ","}},
				DefinitionProvider:        true,
				TypeDefinitionProvider:    true,
				InlayHintProvider:         true,
				ImplementationProvider:    true,
				ReferencesProvider:        true,
				DocumentHighlightProvider: true,
				SelectionRangeProvider:    true,
				RenameProvider:            renameOptions{PrepareProvider: true},
				DocumentSymbolProvider:    true,
				FoldingRangeProvider:      true,
				WorkspaceSymbolProvider:   true,
				SemanticTokensProvider: semanticTokensOptions{
					Legend: semanticTokensLegend{TokenTypes: semanticTokenTypes, TokenModifiers: semanticTokenModifiers},
					Full:   true,
				},
				DocumentOnTypeFormattingProvider: onTypeFormattingOptions{
					FirstTriggerCharacter: "\n", MoreTriggerCharacter: []string{")", "]", "}"},
				},
				DocumentFormattingProvider: true, CodeActionProvider: true,
				CodeLensProvider: &codeLensOptions{ResolveProvider: false},
			},
			ServerInfo: serverInfo{Name: "TypeRB", Version: s.version},
		}))
	case "initialized":
		return false, s.requestDiagnostics()
	case "$/cancelRequest":
		return false, s.cancelAnalysisRequest(request.Params)
	case "workspace/didChangeConfiguration":
		return false, nil
	case "workspace/didChangeWatchedFiles":
		params, err := decodeParams[didChangeWatchedFilesParams](request.Params)
		if err != nil {
			return false, err
		}
		return false, s.changeWorkspaceFiles(params)
	case "typerb/fileRootFiles":
		return false, s.stream.write(success(request.ID, s.currentFileRootFiles()))
	case "shutdown":
		if err := s.finishAnalysisRequests(false); err != nil {
			return false, err
		}
		return false, s.stream.write(success(request.ID, nil))
	case "exit":
		return true, nil
	case "textDocument/didOpen":
		params, err := decodeParams[didOpenParams](request.Params)
		if err != nil {
			return false, err
		}
		return false, s.open(params.TextDocument)
	case "textDocument/didChange":
		params, err := decodeParams[didChangeParams](request.Params)
		if err != nil {
			return false, err
		}
		return false, s.change(params)
	case "textDocument/didSave":
		params, err := decodeParams[didSaveParams](request.Params)
		if err != nil {
			return false, err
		}
		return false, s.save(params)
	case "textDocument/didClose":
		params, err := decodeParams[didCloseParams](request.Params)
		if err != nil {
			return false, err
		}
		return false, s.close(params.TextDocument.URI)
	case "textDocument/completion":
		return false, s.completion(request)
	case "textDocument/hover":
		return false, s.hover(request)
	case "textDocument/signatureHelp":
		return false, s.signatureHelp(request)
	case "textDocument/inlayHint":
		return false, s.inlayHints(request)
	case "textDocument/definition", "textDocument/typeDefinition":
		return false, s.definition(request)
	case "textDocument/implementation":
		return false, s.implementation(request)
	case "textDocument/references":
		return false, s.references(request)
	case "textDocument/documentHighlight":
		return false, s.documentHighlights(request)
	case "textDocument/selectionRange":
		return false, s.selectionRanges(request)
	case "textDocument/prepareRename":
		return false, s.prepareRename(request)
	case "textDocument/rename":
		return false, s.rename(request)
	case "textDocument/documentSymbol":
		return false, s.documentSymbols(request)
	case "textDocument/foldingRange":
		return false, s.foldingRanges(request)
	case "textDocument/semanticTokens/full":
		return false, s.semanticTokens(request)
	case "workspace/symbol":
		return false, s.workspaceSymbols(request)
	case "typerb/discoverTests":
		return false, s.discoverTests(request)
	case "textDocument/onTypeFormatting":
		return false, s.formatOnType(request)
	case "textDocument/formatting":
		return false, s.format(request)
	case "textDocument/codeAction":
		return false, s.codeActions(request)
	case "textDocument/codeLens":
		return false, s.codeLenses(request)
	default:
		// Notifications and replies to server requests need no response.
		if len(request.ID) == 0 || request.Method == "" {
			return false, nil
		}
		return false, s.stream.write(failure(request.ID, -32601, fmt.Errorf("method %s is not supported", request.Method)))
	}
}

func (s *Server) codeLenses(request message) error {
	params, err := decodeParams[documentParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok || !s.runSupported {
		return s.stream.write(success(request.ID, []codeLens{}))
	}
	items := languageservice.RunnableDeclarations(string(document.source))
	result := make([]codeLens, 0, len(items))
	for _, item := range items {
		if item.Kind != languageservice.RunnableDeclarationMain || s.resolveWorkspace != nil && !s.includedFiles[path] {
			continue
		}
		result = append(result, codeLens{
			Range: offsetRange(document.source, item.Range.Start, item.Range.End),
			Command: command{
				Title: "▶ Run", Command: "typerb.runProject",
				Arguments: []interface{}{params.TextDocument.URI},
			},
		})
	}
	if testsuite.IsTestFile(path) {
		program, _ := parser.Parse(document.source)
		tests, _ := testsuite.Prepare(program, path, "")
		for _, item := range tests {
			if item.Kind != testsuite.Case {
				continue
			}
			result = append(result, codeLens{
				Range:   offsetRange(document.source, item.Span.Start.Offset, item.Span.End.Offset),
				Command: command{Title: "▶ Run Test", Command: "typerb.runTest", Arguments: []interface{}{params.TextDocument.URI, item.FullName}},
			})
			if s.mode == "go" {
				result = append(result, codeLens{
					Range:   offsetRange(document.source, item.Span.Start.Offset, item.Span.End.Offset),
					Command: command{Title: "Debug Test", Command: "typerb.debugTest", Arguments: []interface{}{params.TextDocument.URI, item.FullName}},
				})
			}
		}
	}
	return s.stream.write(success(request.ID, result))
}

func (s *Server) discoverTests(request message) error {
	result := []testItem{}
	for _, semantic := range s.semanticDocuments(s.currentSnapshot()) {
		if !testsuite.IsTestFile(semantic.Path) {
			continue
		}
		source := []byte(semantic.Source)
		program, _ := parser.Parse(source)
		items, _ := testsuite.Prepare(program, semantic.Path, "")
		for _, item := range items {
			result = append(result, testItem{
				ID: item.ID, ParentID: item.ParentID, Kind: string(item.Kind), Name: item.Name, FullName: item.FullName,
				URI: s.documentURI(semantic.Path), Range: offsetRange(source, item.Span.Start.Offset, item.Span.End.Offset),
			})
		}
	}
	return s.stream.write(success(request.ID, result))
}

func (s *Server) workspaceSymbols(request message) error {
	params, err := decodeParams[workspaceSymbolParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	query := strings.ToLower(params.Query)
	result := []symbolInformation{}
	for _, document := range s.semanticDocuments(s.currentSnapshot()) {
		source := []byte(document.Source)
		uri := s.documentURI(document.Path)
		for _, item := range languageservice.DocumentSymbols(document.Source) {
			appendWorkspaceSymbols(&result, source, uri, query, "", item)
		}
	}
	sort.SliceStable(result, func(left, right int) bool {
		leftName := strings.ToLower(result[left].Name)
		rightName := strings.ToLower(result[right].Name)
		if leftName != rightName {
			return leftName < rightName
		}
		if result[left].Location.URI != result[right].Location.URI {
			return result[left].Location.URI < result[right].Location.URI
		}
		leftStart := result[left].Location.Range.Start
		rightStart := result[right].Location.Range.Start
		return leftStart.Line < rightStart.Line || leftStart.Line == rightStart.Line && leftStart.Character < rightStart.Character
	})
	return s.stream.write(success(request.ID, result))
}

func appendWorkspaceSymbols(result *[]symbolInformation, source []byte, uri, query, container string, item languageservice.DocumentSymbol) {
	if query == "" || strings.Contains(strings.ToLower(item.Name), query) {
		*result = append(*result, symbolInformation{
			Name: item.Name, Kind: documentSymbolKind(item.Kind), ContainerName: container,
			Location: location{URI: uri, Range: offsetRange(source, item.SelectionRange.Start, item.SelectionRange.End)},
		})
	}
	childContainer := item.Name
	if container != "" {
		childContainer = container + "." + item.Name
	}
	for _, child := range item.Children {
		appendWorkspaceSymbols(result, source, uri, query, childContainer, child)
	}
}

var semanticTokenTypes = []string{"type", "variable", "string", "number", "comment", "function", "method", "keyword"}
var semanticTokenModifiers = []string{"readonly"}

func (s *Server) semanticTokens(request message) error {
	params, err := decodeParams[documentParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, semanticTokens{Data: []int{}}))
	}
	context, _ := s.currentSnapshot().Context(document.unit.ModulePath)
	spans := languageservice.Highlight(languageservice.HighlightRequest{
		Source: string(document.source), Mode: s.mode, Context: context,
	})
	return s.stream.write(success(request.ID, semanticTokens{Data: semanticTokenData(document.source, spans)}))
}

func semanticTokenData(source []byte, spans []languageservice.HighlightSpan) []int {
	data := []int{}
	previousLine := 0
	previousStart := 0
	for _, span := range spans {
		typeIndex, modifiers, ok := semanticTokenClassification(span.Kind)
		if !ok {
			continue
		}
		for _, segment := range semanticTokenSegments(source, span.Range) {
			length := segment.End.Character - segment.Start.Character
			if length <= 0 {
				continue
			}
			deltaLine := segment.Start.Line - previousLine
			deltaStart := segment.Start.Character
			if deltaLine == 0 {
				deltaStart -= previousStart
			}
			data = append(data, deltaLine, deltaStart, length, typeIndex, modifiers)
			previousLine = segment.Start.Line
			previousStart = segment.Start.Character
		}
	}
	return data
}

func semanticTokenClassification(kind languageservice.HighlightKind) (typeIndex, modifiers int, ok bool) {
	switch kind {
	case languageservice.HighlightType:
		return 0, 0, true
	case languageservice.HighlightConstant:
		return 1, 1, true
	case languageservice.HighlightString:
		return 2, 0, true
	case languageservice.HighlightNumber:
		return 3, 0, true
	case languageservice.HighlightComment:
		return 4, 0, true
	case languageservice.HighlightFunction:
		return 5, 0, true
	case languageservice.HighlightMethod:
		return 6, 0, true
	case languageservice.HighlightKeyword, languageservice.HighlightBoolean:
		return 7, 0, true
	default:
		return 0, 0, false
	}
}

func semanticTokenSegments(source []byte, range_ languageservice.OffsetRange) []rangeValue {
	start := max(range_.Start, 0)
	end := min(range_.End, len(source))
	segments := []rangeValue{}
	for start < end {
		lineEnd := end
		if relative := bytes.IndexByte(source[start:end], '\n'); relative >= 0 {
			lineEnd = start + relative
		}
		contentEnd := lineEnd
		if contentEnd > start && source[contentEnd-1] == '\r' {
			contentEnd--
		}
		if contentEnd > start {
			segments = append(segments, offsetRange(source, start, contentEnd))
		}
		if lineEnd == end {
			break
		}
		start = lineEnd + 1
	}
	return segments
}

func (s *Server) documentSymbols(request message) error {
	params, err := decodeParams[documentParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, []documentSymbol{}))
	}
	items := languageservice.DocumentSymbols(string(document.source))
	result := make([]documentSymbol, 0, len(items))
	for _, item := range items {
		result = append(result, protocolDocumentSymbol(document.source, item))
	}
	return s.stream.write(success(request.ID, result))
}

func (s *Server) foldingRanges(request message) error {
	params, err := decodeParams[documentParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, []foldingRange{}))
	}
	items := languageservice.FoldingRanges(string(document.source))
	result := make([]foldingRange, 0, len(items))
	for _, item := range items {
		start := positionAt(document.source, item.Range.Start)
		end := positionAt(document.source, item.Range.End)
		if end.Line <= start.Line {
			continue
		}
		result = append(result, foldingRange{
			StartLine: start.Line, StartCharacter: start.Character,
			EndLine: end.Line, EndCharacter: end.Character,
		})
	}
	return s.stream.write(success(request.ID, result))
}

func protocolDocumentSymbol(source []byte, item languageservice.DocumentSymbol) documentSymbol {
	children := make([]documentSymbol, 0, len(item.Children))
	for _, child := range item.Children {
		children = append(children, protocolDocumentSymbol(source, child))
	}
	return documentSymbol{
		Name: item.Name, Detail: item.Detail, Kind: documentSymbolKind(item.Kind),
		Range:          offsetRange(source, item.Range.Start, item.Range.End),
		SelectionRange: offsetRange(source, item.SelectionRange.Start, item.SelectionRange.End),
		Children:       children,
	}
}

func documentSymbolKind(kind languageservice.DocumentSymbolKind) int {
	// LSP SymbolKind values are stable protocol constants.
	switch kind {
	case languageservice.DocumentSymbolModule:
		return 2
	case languageservice.DocumentSymbolClass:
		return 5
	case languageservice.DocumentSymbolMethod:
		return 6
	case languageservice.DocumentSymbolField:
		return 8
	case languageservice.DocumentSymbolEnum:
		return 10
	case languageservice.DocumentSymbolInterface:
		return 11
	case languageservice.DocumentSymbolFunction:
		return 12
	case languageservice.DocumentSymbolVariable:
		return 13
	case languageservice.DocumentSymbolConstant:
		return 14
	case languageservice.DocumentSymbolEnumMember:
		return 22
	case languageservice.DocumentSymbolRecord:
		return 23
	case languageservice.DocumentSymbolType:
		return 26
	default:
		return 13
	}
}

func (s *Server) open(item textDocumentItem) error {
	path, ok := s.notificationPath(item.URI)
	if !ok {
		return nil
	}
	unit, err := s.unit(path, []byte(item.Text))
	if err != nil {
		return s.showError(err)
	}
	s.documents[path] = document{uri: item.URI, unit: unit, source: []byte(item.Text), version: item.Version}
	if s.resolveWorkspace != nil {
		return s.refreshFileRootWorkspace()
	}
	s.compiler.SetDocument(unit)
	return s.requestDiagnostics()
}

func (s *Server) change(params didChangeParams) error {
	path, ok := s.notificationPath(params.TextDocument.URI)
	if !ok {
		return nil
	}
	current, exists := s.documents[path]
	if !exists {
		return s.showError(fmt.Errorf("cannot change unopened document %s", path))
	}
	if params.TextDocument.Version <= current.version {
		return nil
	}
	if len(params.ContentChanges) == 0 {
		current.version = params.TextDocument.Version
		s.documents[path] = current
		return s.requestDiagnostics()
	}
	source, err := applyContentChanges(current.source, params.ContentChanges)
	if err != nil {
		return s.showError(fmt.Errorf("cannot apply changes to %s: %w", path, err))
	}
	unit, err := s.unit(path, source)
	if err != nil {
		return s.showError(err)
	}
	sourceChanged := !bytes.Equal(current.source, source)
	current.hintsRequested = current.hintsRequested && !sourceChanged
	current.unit, current.source, current.version = unit, source, params.TextDocument.Version
	s.documents[path] = current
	if s.resolveWorkspace != nil {
		if sourceChanged {
			if err := s.clearPublishedDiagnostics(path, &params.TextDocument.Version); err != nil {
				return err
			}
		}
		return s.refreshFileRootWorkspace()
	}
	s.compiler.SetDocument(unit)
	if sourceChanged {
		if err := s.clearPublishedDiagnostics(path, &params.TextDocument.Version); err != nil {
			return err
		}
	}
	return s.requestDiagnostics()
}

func (s *Server) save(params didSaveParams) error {
	path, ok := s.notificationPath(params.TextDocument.URI)
	if !ok {
		return nil
	}
	if current, exists := s.documents[path]; exists && params.Text != nil {
		source := []byte(*params.Text)
		unit, err := s.unit(path, source)
		if err != nil {
			return s.showError(err)
		}
		current.hintsRequested = current.hintsRequested && bytes.Equal(current.source, source)
		current.unit, current.source = unit, source
		s.documents[path] = current
		if s.resolveWorkspace == nil {
			s.compiler.SetDocument(unit)
			return s.requestDiagnostics()
		}
	}
	if s.resolveWorkspace != nil {
		return s.refreshFileRootWorkspace()
	}
	return nil
}

func applyContentChanges(source []byte, changes []contentChange) ([]byte, error) {
	result := append([]byte(nil), source...)
	for _, change := range changes {
		if change.Range == nil {
			result = []byte(change.Text)
			continue
		}
		start, ok := exactOffsetAt(result, change.Range.Start)
		if !ok {
			return nil, fmt.Errorf("change start %d:%d is outside the document", change.Range.Start.Line, change.Range.Start.Character)
		}
		end, ok := exactOffsetAt(result, change.Range.End)
		if !ok {
			return nil, fmt.Errorf("change end %d:%d is outside the document", change.Range.End.Line, change.Range.End.Character)
		}
		if end < start {
			return nil, fmt.Errorf("change range ends before it starts")
		}
		next := make([]byte, 0, len(result)-(end-start)+len(change.Text))
		next = append(next, result[:start]...)
		next = append(next, change.Text...)
		next = append(next, result[end:]...)
		result = next
	}
	return result, nil
}

func (s *Server) close(uri string) error {
	path, ok := s.notificationPath(uri)
	if !ok {
		return nil
	}
	delete(s.documents, path)
	if s.resolveWorkspace != nil {
		return s.refreshFileRootWorkspace()
	}
	s.compiler.CloseDocument(path)
	return s.requestDiagnostics()
}

func (s *Server) changeWorkspaceFiles(params didChangeWatchedFilesParams) error {
	if s.resolveWorkspace != nil {
		for _, event := range params.Changes {
			if _, ok := s.notificationPath(event.URI); ok {
				return s.refreshFileRootWorkspace()
			}
		}
		return nil
	}
	changed := false
	for _, event := range params.Changes {
		path, ok := s.notificationPath(event.URI)
		if !ok {
			continue
		}
		switch event.Type {
		case fileChangeDeleted:
			delete(s.base, path)
			s.compiler.RemoveWorkspaceDocument(path)
			changed = true
		case fileChangeCreated, fileChangeChanged:
			source, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				delete(s.base, path)
				s.compiler.RemoveWorkspaceDocument(path)
				changed = true
				continue
			}
			if err != nil {
				return s.showError(fmt.Errorf("cannot read changed TypeRB file %s: %w", path, err))
			}
			unit, err := s.unit(path, source)
			if err != nil {
				return s.showError(err)
			}
			unit.Filename = path
			s.base[path] = unit
			s.compiler.SetWorkspaceDocument(unit)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.requestDiagnostics()
}

// Editors can report non-file buffers alongside workspace files. Ignore
// notifications outside this workspace without ending the client session.
func (s *Server) notificationPath(uri string) (string, bool) {
	path, err := pathFromURI(uri)
	return path, err == nil && s.workspaceSourcePath(path)
}

func (s *Server) workspaceSourcePath(path string) bool {
	path = cleanPath(path)
	if s.resolveWorkspace == nil && len(s.includedFiles) > 0 && !s.includedFiles[path] {
		return false
	}
	for _, root := range s.excludedRoots {
		if pathWithin(root, path) {
			return false
		}
	}
	if s.sourceRoot == "" {
		return true
	}
	return pathWithin(s.sourceRoot, path)
}

func (s *Server) refreshFileRootWorkspace() error {
	overlays := make(map[string][]byte, len(s.documents))
	for path, current := range s.documents {
		overlays[path] = append([]byte(nil), current.source...)
	}
	units, err := s.resolveWorkspace(overlays)
	if err != nil {
		return s.showError(err)
	}
	nextBase := make(map[string]compiler.SourceUnit, len(units))
	nextFiles := make(map[string]bool, len(units))
	for _, unit := range units {
		unit.Filename = cleanPath(unit.Filename)
		unit.Source = append([]byte(nil), unit.Source...)
		nextBase[unit.Filename] = unit
		nextFiles[unit.Filename] = true
	}
	filesChanged := !equalPathSets(s.fileRootFiles, nextFiles)
	s.base = nextBase
	s.fileRootFiles = nextFiles
	for path, current := range s.documents {
		if unit, exists := nextBase[path]; exists {
			unit.Source = append([]byte(nil), current.source...)
			current.unit = unit
			s.documents[path] = current
		}
	}
	// Dynamic sessions keep editor buffers in Server.documents only. Feeding
	// them to Service.SetDocument would keep an open helper in compilation
	// after the entry removes its import.
	s.compiler.ReplaceWorkspaceDocuments(units)
	if filesChanged {
		if err := s.stream.write(notification{
			JSONRPC: "2.0", Method: "typerb/fileRootFilesChanged",
			Params: fileRootFilesChangedParams{Files: s.currentFileRootFiles()},
		}); err != nil {
			return err
		}
	}
	return s.requestDiagnostics()
}

func (s *Server) currentFileRootFiles() []string {
	files := make([]string, 0, len(s.fileRootFiles))
	for path := range s.fileRootFiles {
		files = append(files, path)
	}
	sort.Strings(files)
	return files
}

func equalPathSets(left, right map[string]bool) bool {
	if len(left) != len(right) {
		return false
	}
	for path := range left {
		if !right[path] {
			return false
		}
	}
	return true
}

func pathWithin(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (s *Server) completion(request message) error {
	params, err := decodeParams[completionParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, completionList{Items: []completionItem{}}))
	}
	snapshot := s.currentSnapshot()
	isIncomplete := snapshot.Version == 0 || snapshot.Version != s.compiler.Generation()
	context := s.editorContext(snapshot, document)
	candidates := s.candidatesForCompletion(snapshot, document.unit.ModulePath)
	cursor := offsetAt(document.source, params.Position)
	items := languageservice.Complete(languageservice.CompletionRequest{
		Source: string(document.source), Cursor: cursor, Mode: s.mode, Context: context, Candidates: candidates, RepairImports: true,
		ImportPathOnly: params.Context.TriggerKind == 2 && params.Context.TriggerCharacter == "/",
	})
	result := make([]completionItem, 0, len(items))
	for _, item := range items {
		// LSP forbids an additional edit at the start of the primary edit.
		// Combine the import and the first word of an otherwise empty buffer.
		if len(item.AdditionalEdits) == 1 {
			edit := item.AdditionalEdits[0]
			if edit.Range.Start == item.Replacement.Start && edit.Range.End == edit.Range.Start {
				item.InsertText = edit.NewText + item.InsertText
				item.AdditionalEdits = nil
			}
		}
		result = append(result, completionItem{
			Label: item.Label, Kind: completionKind(item.Kind), Detail: item.Detail,
			TextEdit:            textEdit{Range: offsetRange(document.source, item.Replacement.Start, item.Replacement.End), NewText: item.InsertText},
			AdditionalTextEdits: protocolTextEdits(document.source, item.AdditionalEdits),
		})
	}
	return s.stream.write(success(request.ID, completionList{IsIncomplete: isIncomplete, Items: result}))
}

func (s *Server) hover(request message) error {
	params, err := decodeParams[documentPositionParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, nil))
	}
	snapshot := s.currentSnapshot()
	context := s.editorContext(snapshot, document)
	context = languageservice.WithVisibleImports(context, s.candidatesForCompletion(snapshot, document.unit.ModulePath), string(document.source))
	info, ok := languageservice.Hover(languageservice.SemanticRequest{
		Source: string(document.source), Cursor: offsetAt(document.source, params.Position), Mode: s.mode, Context: context,
	})
	if !ok {
		return s.stream.write(success(request.ID, nil))
	}
	result := hoverResult{
		Contents: markupContent{Kind: "markdown", Value: "```trb\n" + info.Detail + "\n```"},
		Range:    offsetRange(document.source, info.Range.Start, info.Range.End),
	}
	return s.stream.write(success(request.ID, result))
}

func (s *Server) signatureHelp(request message) error {
	params, err := decodeParams[documentPositionParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, nil))
	}
	snapshot := s.currentSnapshot()
	context := s.editorContext(snapshot, document)
	context = languageservice.WithVisibleImports(context, s.candidatesForCompletion(snapshot, document.unit.ModulePath), string(document.source))
	info, ok := languageservice.Signatures(languageservice.SemanticRequest{
		Source: string(document.source), Cursor: offsetAt(document.source, params.Position), Mode: s.mode, Context: context,
	})
	if !ok {
		return s.stream.write(success(request.ID, nil))
	}
	result := signatureHelpResult{
		Signatures:      make([]signatureInformation, 0, len(info.Signatures)),
		ActiveSignature: info.ActiveSignature, ActiveParameter: info.ActiveParameter,
	}
	for _, signature := range info.Signatures {
		converted := signatureInformation{Label: signature.Label, Parameters: make([]parameterInformation, 0, len(signature.Parameters))}
		for _, parameter := range signature.Parameters {
			converted.Parameters = append(converted.Parameters, parameterInformation{Label: parameter.Label})
		}
		result.Signatures = append(result.Signatures, converted)
	}
	return s.stream.write(success(request.ID, result))
}

func (s *Server) definition(request message) error {
	params, err := decodeParams[documentPositionParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, nil))
	}
	snapshot, current := s.currentAnalyzedSnapshot()
	if !current {
		return s.stream.write(success(request.ID, nil))
	}
	query := languageservice.SemanticRequest{
		Path: path, Source: string(document.source), Cursor: offsetAt(document.source, params.Position), Mode: s.mode,
		Context: snapshot.NavigationContext(document.unit.ModulePath),
	}
	var info languageservice.DefinitionInfo
	links := s.definitionLinks
	switch {
	case request.Method == "textDocument/typeDefinition":
		links = s.typeDefinitionLinks
		info, ok = languageservice.TypeDefinition(query)
	case snapshot.Stale || snapshot.HasErrors():
		aliases := document.unit.PackageAliases
		if aliases == nil {
			aliases = s.packageAliases
		}
		info, ok = snapshot.RecoverDefinition(query, aliases)
	default:
		info, ok = languageservice.Definition(query)
	}
	if !ok {
		return s.stream.write(success(request.ID, nil))
	}
	targetPath := cleanPath(info.Path)
	targetSource, ok := s.source(targetPath)
	if !ok {
		return s.stream.write(success(request.ID, nil))
	}
	range_ := refineDefinitionRange(targetSource, info)
	if links && info.Origin != nil {
		return s.stream.write(success(request.ID, []locationLink{{
			OriginSelectionRange: offsetRange(document.source, info.Origin.Start, info.Origin.End),
			TargetURI:            s.documentURI(targetPath),
			TargetRange:          range_,
			TargetSelectionRange: range_,
		}}))
	}
	return s.stream.write(success(request.ID, location{URI: s.documentURI(targetPath), Range: range_}))
}

func (s *Server) checkedTarget(snapshot compilerservice.Snapshot, path string) bool {
	target, ok := s.document(path)
	if !ok {
		return false
	}
	context, _ := snapshot.Context(target.unit.ModulePath)
	return context.MatchesSource(cleanPath(path), string(target.source))
}

func (s *Server) implementation(request message) error {
	params, err := decodeParams[documentPositionParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, []location{}))
	}
	snapshot, current := s.currentAnalyzedSnapshot()
	if !current || snapshot.Stale {
		return s.stream.write(success(request.ID, []location{}))
	}
	context, _ := snapshot.Context(document.unit.ModulePath)
	items, ok := languageservice.Implementations(languageservice.SemanticRequest{
		Path: path, Source: string(document.source), Cursor: offsetAt(document.source, params.Position), Mode: s.mode, Context: context,
	})
	if !ok {
		return s.stream.write(success(request.ID, []location{}))
	}
	result := make([]location, 0, len(items))
	for _, item := range items {
		targetPath := cleanPath(item.Path)
		targetSource, exists := s.source(targetPath)
		if !exists {
			continue
		}
		result = append(result, location{URI: s.documentURI(targetPath), Range: refineDefinitionRange(targetSource, item)})
	}
	return s.stream.write(success(request.ID, result))
}

func (s *Server) referencesAt(path string, doc document, pos position, includeDeclaration bool) []languageservice.ReferenceInfo {
	snapshot, current := s.currentAnalyzedSnapshot()
	query := languageservice.SemanticRequest{Path: path, Source: string(doc.source), Cursor: offsetAt(doc.source, pos), Mode: s.mode}
	var documents []languageservice.SemanticDocument
	if current && !snapshot.Stale {
		query.Context, _ = snapshot.Context(doc.unit.ModulePath)
		documents = s.semanticDocuments(snapshot)
	} else {
		// A previous project index can still contain references to a removed
		// declaration. Lexical bindings in the current buffer remain usable.
		documents = []languageservice.SemanticDocument{{Path: path, Source: query.Source, Mode: s.mode}}
	}
	items, _ := languageservice.References(query, documents, includeDeclaration)
	return items
}

func (s *Server) references(request message) error {
	params, err := decodeParams[referenceParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, []location{}))
	}
	items := s.referencesAt(path, document, params.Position, params.Context.IncludeDeclaration)
	result := make([]location, 0, len(items))
	for _, item := range items {
		source, exists := s.source(item.Path)
		if !exists {
			continue
		}
		result = append(result, location{URI: s.documentURI(item.Path), Range: offsetRange(source, item.Range.Start, item.Range.End)})
	}
	return s.stream.write(success(request.ID, result))
}

func (s *Server) documentHighlights(request message) error {
	params, err := decodeParams[documentPositionParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, []documentHighlight{}))
	}
	items := s.referencesAt(path, document, params.Position, true)
	result := []documentHighlight{}
	for _, item := range items {
		if cleanPath(item.Path) != path {
			continue
		}
		result = append(result, documentHighlight{
			Range: offsetRange(document.source, item.Range.Start, item.Range.End),
			Kind:  1,
		})
	}
	return s.stream.write(success(request.ID, result))
}

func (s *Server) selectionRanges(request message) error {
	params, err := decodeParams[selectionRangeParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, []selectionRange{}))
	}
	cursors := make([]int, 0, len(params.Positions))
	for _, item := range params.Positions {
		cursors = append(cursors, offsetAt(document.source, item))
	}
	items := languageservice.SelectionRanges(string(document.source), cursors)
	result := make([]selectionRange, 0, len(items))
	for _, item := range items {
		result = append(result, protocolSelectionRange(document.source, item))
	}
	return s.stream.write(success(request.ID, result))
}

func protocolSelectionRange(source []byte, item languageservice.SelectionRange) selectionRange {
	result := selectionRange{Range: offsetRange(source, item.Range.Start, item.Range.End)}
	if item.Parent != nil {
		parent := protocolSelectionRange(source, *item.Parent)
		result.Parent = &parent
	}
	return result
}

func (s *Server) prepareRename(request message) error {
	params, err := decodeParams[documentPositionParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, nil))
	}
	snapshot, current := s.currentAnalyzedSnapshot()
	if !current || snapshot.Stale || snapshot.HasErrors() {
		return s.stream.write(success(request.ID, nil))
	}
	context, _ := snapshot.Context(document.unit.ModulePath)
	cursor := offsetAt(document.source, params.Position)
	items, ok := languageservice.References(languageservice.SemanticRequest{
		Path: path, Source: string(document.source), Cursor: cursor, Mode: s.mode, Context: context,
	}, s.semanticDocuments(snapshot), true)
	if !ok || len(items) == 0 {
		return s.stream.write(success(request.ID, nil))
	}
	for _, item := range items {
		atMarker := cursor >= 0 && cursor < len(document.source) && document.source[cursor] == '@' && cursor+1 == item.Range.Start
		if item.Path == path && (atMarker || item.Range.Start <= cursor && cursor <= item.Range.End) {
			r := offsetRange(document.source, item.Range.Start, item.Range.End)
			placeholder := string(document.source[item.Range.Start:item.Range.End])
			return s.stream.write(success(request.ID, prepareRenameResult{Range: r, Placeholder: placeholder}))
		}
	}
	return s.stream.write(success(request.ID, nil))
}

// Keep changes keyed by file path until we know which edit shape to send.
// An open document can have version zero. Closed files use an explicit null.
func (s *Server) workspaceEdit(changes map[string][]textEdit) workspaceEdit {
	if !s.documentChanges {
		byURI := make(map[string][]textEdit, len(changes))
		for path, edits := range changes {
			byURI[s.documentURI(path)] = edits
		}
		return workspaceEdit{Changes: byURI}
	}
	result := workspaceEdit{DocumentChanges: make([]textDocumentEdit, 0, len(changes))}
	for _, path := range slices.Sorted(maps.Keys(changes)) {
		id := optionalVersionedTextDocumentIdentifier{URI: s.documentURI(path)}
		if current, ok := s.documents[path]; ok {
			id.Version = &current.version
		}
		result.DocumentChanges = append(result.DocumentChanges, textDocumentEdit{TextDocument: id, Edits: changes[path]})
	}
	return result
}

func (s *Server) rename(request message) error {
	params, err := decodeParams[renameParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	if !validRenameIdentifier(params.NewName) {
		return s.stream.write(failure(request.ID, -32602, fmt.Errorf("%q is not a valid TypeRB identifier", params.NewName)))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, nil))
	}
	snapshot, current := s.currentAnalyzedSnapshot()
	if !current || snapshot.Stale || snapshot.HasErrors() {
		return s.stream.write(success(request.ID, nil))
	}
	context, _ := snapshot.Context(document.unit.ModulePath)
	items, ok := languageservice.References(languageservice.SemanticRequest{
		Path: path, Source: string(document.source), Cursor: offsetAt(document.source, params.Position), Mode: s.mode, Context: context,
	}, s.semanticDocuments(snapshot), true)
	if !ok || len(items) == 0 {
		return s.stream.write(success(request.ID, nil))
	}
	if !s.compiler.VerifyRename(snapshot, items, params.NewName) {
		return s.stream.write(success(request.ID, nil))
	}
	changes := map[string][]textEdit{}
	for _, item := range items {
		source, exists := s.source(item.Path)
		if !exists {
			return s.stream.write(success(request.ID, nil))
		}
		editPath := cleanPath(item.Path)
		changes[editPath] = append(changes[editPath], textEdit{Range: offsetRange(source, item.Range.Start, item.Range.End), NewText: params.NewName})
	}
	return s.stream.write(success(request.ID, s.workspaceEdit(changes)))
}

func (s *Server) formatOnType(request message) error {
	params, err := decodeParams[onTypeFormattingParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	edits := []textEdit{}
	doc, ok := s.document(path)
	if _, open := s.documents[cleanPath(path)]; ok && open {
		if edit, changed := indentEdit(doc.source, params); changed {
			edits = append(edits, edit)
		}
	}
	return s.stream.write(success(request.ID, edits))
}

func indentEdit(source []byte, params onTypeFormattingParams) (textEdit, bool) {
	pos := params.Position
	if pos.Line <= 0 || pos.Character < 0 {
		return textEdit{}, false
	}
	start, ok := exactOffsetAt(source, position{Line: pos.Line})
	if !ok {
		return textEdit{}, false
	}
	body := start
	for body < len(source) && (source[body] == ' ' || source[body] == '\t') {
		body++
	}
	// Only a newline inside leading whitespace or a closer typed as
	// the first token can change the indent. Ignore stale positions.
	switch params.Ch {
	case "\n":
		if pos.Character > body-start {
			return textEdit{}, false
		}
	case ")", "]", "}":
		if body >= len(source) || source[body] != params.Ch[0] || pos.Character != body-start+1 {
			return textEdit{}, false
		}
	default:
		return textEdit{}, false
	}
	indentation := "\t"
	if params.Options.InsertSpaces {
		if params.Options.TabSize < 1 || params.Options.TabSize > 64 {
			return textEdit{}, false
		}
		indentation = strings.Repeat(" ", params.Options.TabSize)
	}
	finish := len(source)
	if offset := bytes.IndexAny(source[body:], "\r\n"); offset >= 0 {
		finish = body + offset
	}
	replacement, ok := formatter.PartialLineIndent(source[:finish], indentation)
	if !ok || string(source[start:body]) == replacement {
		return textEdit{}, false
	}
	// Leading spaces and tabs each occupy a single UTF-16 code unit.
	return textEdit{
		Range:   rangeValue{Start: position{Line: pos.Line}, End: position{Line: pos.Line, Character: body - start}},
		NewText: replacement,
	}, true
}

func (s *Server) format(request message) error {
	params, err := decodeParams[formattingParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, []textEdit{}))
	}
	modulePaths := make(map[string]bool, len(s.base)+len(s.documents))
	for _, unit := range s.base {
		modulePaths[unit.ModulePath] = true
	}
	for _, openDocument := range s.documents {
		modulePaths[openDocument.unit.ModulePath] = true
	}
	aliases := s.packageAliases
	if document.unit.PackageAliases != nil {
		aliases = document.unit.PackageAliases
	}
	formatCatalog := s.formatCatalog()
	formatted, diagnostics := formatter.FormatWithOptions(document.source, formatter.Options{
		CanonicalImportPath: func(importPath string) string {
			return resolver.CanonicalProjectImportPath(importPath, modulePaths, aliases)
		},
		ResolveImport: func(node *ast.ImportStatement) formatter.ImportMetadata {
			canonicalPath := resolver.CanonicalProjectImportPath(node.Path, modulePaths, aliases)
			program := &ast.Program{Statements: []ast.Statement{node}}
			resolved, items := resolver.Resolve(program, resolver.Options{
				Mode: s.mode, SourceRoot: s.sourceRoot, Filename: path, PackageAliases: aliases, Catalog: formatCatalog,
			})
			if len(items) != 0 {
				return formatter.ImportMetadata{CanonicalPath: canonicalPath}
			}
			imported := resolved.Imports[node]
			root, _ := resolver.RootDeclaration(imported)
			return formatter.ImportMetadata{CanonicalPath: canonicalPath, Root: root, RootStable: imported != nil && imported.RootStable, Resolved: imported != nil}
		},
	})
	if hasErrors(diagnostics) || string(formatted) == string(document.source) {
		return s.stream.write(success(request.ID, []textEdit{}))
	}
	edit := textEdit{Range: offsetRange(document.source, 0, len(document.source)), NewText: string(formatted)}
	return s.stream.write(success(request.ID, []textEdit{edit}))
}

func (s *Server) formatCatalog() *resolver.Catalog {
	units := map[string]compiler.SourceUnit{}
	for _, unit := range s.base {
		units[unit.ModulePath] = unit
	}
	for _, document := range s.documents {
		units[document.unit.ModulePath] = document.unit
	}
	modules := make([]resolver.Module, 0, len(units))
	for _, unit := range units {
		source := unit.Source
		if document, open := s.documents[cleanPath(unit.Filename)]; open {
			source = document.source
		}
		program, diagnostics := parser.Parse(source)
		if len(diagnostics) != 0 {
			continue
		}
		modules = append(modules, resolver.Module{
			Path: unit.ModulePath, Filename: unit.Filename, Program: program,
			CompilerOwned: unit.CompilerOwned, Official: unit.Official, DeclarationProvider: unit.DeclarationProvider,
		})
	}
	catalog, _ := resolver.NewCatalog(modules)
	return catalog
}

func (s *Server) codeActions(request message) error {
	params, err := decodeParams[codeActionParams](request.Params)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	path, err := pathFromURI(params.TextDocument.URI)
	if err != nil {
		return s.stream.write(failure(request.ID, -32602, err))
	}
	// Every action currently produced is a quick fix. Do not return
	// unrelated edits for an organize-imports or refactor-only request.
	if only := params.Context.Only; only != nil && !slices.Contains(only, "quickfix") && !slices.Contains(only, "") {
		return s.stream.write(success(request.ID, []codeAction{}))
	}
	document, ok := s.document(path)
	if !ok {
		return s.stream.write(success(request.ID, []codeAction{}))
	}
	requestStart := offsetAt(document.source, params.Range.Start)
	requestEnd := offsetAt(document.source, params.Range.End)
	actions := []codeAction{}
	snapshot, current := s.currentAnalyzedSnapshot()
	if !current {
		return s.stream.write(success(request.ID, actions))
	}
	for _, item := range snapshot.Diagnostics {
		if cleanPath(item.Path) != path || !intersectsSelection(item.Span.Start.Offset, item.Span.End.Offset, requestStart, requestEnd) {
			continue
		}
		for _, fix := range item.Fixes {
			changes := map[string][]textEdit{}
			for _, edit := range fix.Edits {
				editPath := cleanPath(edit.Location.Path)
				source, exists := s.source(editPath)
				if !exists {
					continue
				}
				changes[editPath] = append(changes[editPath], textEdit{
					Range: sourceSpan(source, edit.Location.Span), NewText: edit.Replacement,
				})
			}
			if len(changes) > 0 {
				actions = append(actions, codeAction{Title: fix.Message, Kind: "quickfix", Edit: s.workspaceEdit(changes)})
			}
		}
	}
	actions = append(actions, s.autoImportCodeActions(path, document, snapshot, requestStart, requestEnd)...)
	return s.stream.write(success(request.ID, actions))
}

func missingImportName(message string) string {
	if name, ok := strings.CutSuffix(message, " is not declared"); ok {
		return name
	}
	// Ruby mode also emits this diagnostic for portable functions
	// without an import. Only a checked, public candidate can fix it.
	if function, ok := strings.CutPrefix(message, "Ruby function "); ok {
		if name, ok := strings.CutSuffix(function, " requires an explicit platform import"); ok {
			return name
		}
	}
	if subject, ok := strings.CutSuffix(message, " is not declared or imported"); ok {
		if space := strings.LastIndexByte(subject, ' '); space >= 0 {
			return subject[space+1:]
		}
	}
	if name, ok := strings.CutSuffix(message, " is not a generic declaration"); ok {
		return name
	}
	return ""
}

// Lex the compiler's diagnostic range independently. Its name can be
// embedded in a string interpolation that is one token in the outer file.
// Type errors identify a qualified type, while an expression can identify
// just its missing root. Allow a selection on either part in both cases.
func importTarget(source []byte, name string, span token.Span, start, end int) (languageservice.OffsetRange, bool) {
	base, limit := span.Start.Offset, span.End.Offset
	if base < 0 || limit <= base || limit > len(source) || end < base {
		return languageservice.OffsetRange{}, false
	}
	if bytes.HasPrefix(source[limit:], []byte("::")) {
		rest, _, _ := bytes.Cut(source[limit:], []byte("\n"))
		limit += len(rest)
	}
	if start > limit {
		return languageservice.OffsetRange{}, false
	}
	tokens, _ := lexer.Lex(source[base:limit])
	parts := strings.Split(name, "::")
	for i, first := range tokens {
		if first.Kind != token.Identifier || first.Lexeme != parts[0] || base+first.Span.Start.Offset >= span.End.Offset {
			continue
		}
		last := i
		for _, part := range parts[1:] {
			if last+2 >= len(tokens) || tokens[last+1].Lexeme != "::" || tokens[last+2].Kind != token.Identifier || tokens[last+2].Lexeme != part {
				break
			}
			last += 2
		}
		if last != i+2*(len(parts)-1) || base+tokens[last].Span.End.Offset > span.End.Offset {
			continue
		}
		target := languageservice.OffsetRange{Start: base + tokens[last].Span.Start.Offset, End: base + tokens[last].Span.End.Offset}
		for last+2 < len(tokens) && tokens[last+1].Lexeme == "::" && tokens[last+2].Kind == token.Identifier {
			last += 2
		}
		if intersectsSelection(base+first.Span.Start.Offset, base+tokens[last].Span.End.Offset, start, end) {
			return target, true
		}
	}
	return languageservice.OffsetRange{}, false
}

func (s *Server) autoImportCodeActions(path string, document document, snapshot compilerservice.Snapshot, requestStart, requestEnd int) []codeAction {
	context, _ := snapshot.Context(document.unit.ModulePath)
	candidates := s.candidatesForCompletion(snapshot, document.unit.ModulePath)
	seen := map[string]bool{}
	actions := []codeAction{}
	for _, item := range snapshot.Diagnostics {
		if item.Code != diagnostic.TypeError || item.Severity != diagnostic.Error || cleanPath(item.Path) != path {
			continue
		}
		name := missingImportName(item.Message)
		owner, _, _ := strings.Cut(name, "::")
		if owner == "" || seen[owner] {
			continue
		}
		identifier, found := importTarget(document.source, name, item.Span, requestStart, requestEnd)
		if !found {
			continue
		}
		completions := languageservice.Complete(languageservice.CompletionRequest{
			Source: string(document.source), Cursor: identifier.End, Mode: s.mode,
			Context: context, Candidates: candidates, RepairImports: true,
		})
		for _, completion := range completions {
			if completion.Label != string(document.source[identifier.Start:identifier.End]) || len(completion.AdditionalEdits) != 1 ||
				!s.compiler.VerifyImport(snapshot, path, item.Span.Start.Offset, completion.AdditionalEdits[0]) {
				continue
			}
			edits := protocolTextEdits(document.source, completion.AdditionalEdits)
			if len(edits) == 0 {
				continue
			}
			actions = append(actions, codeAction{
				Title: fmt.Sprintf("Add import for %s", owner), Kind: "quickfix",
				Edit: s.workspaceEdit(map[string][]textEdit{path: edits}),
			})
			seen[owner] = true
			break
		}
	}
	return actions
}

func (s *Server) requestDiagnostics() error {
	if s.diagnostics == nil {
		return s.publish()
	}
	request := s.captureDiagnosticRequest()
	retry := s.hintsToRefresh(request)
	if s.pending.generation != request.generation {
		if err := s.finishAnalysisRequests(false); err != nil {
			return err
		}
		s.pending.generation = request.generation
	}
	s.pending.retryHints = retry
	s.pending.versions = request.versions
	s.diagnostics.Request(request)
	return nil
}

func (s *Server) captureDiagnosticRequest() diagnosticRequest {
	targets := make(map[string]bool, len(s.documents))
	versions := make(map[string]int, len(s.documents))
	for path, document := range s.documents {
		versions[path] = document.version
		if s.resolveWorkspace == nil || s.fileRootFiles[path] {
			targets[path] = true
		}
	}
	return diagnosticRequest{generation: s.compiler.Generation(), targets: targets, versions: versions}
}

func (s *Server) publish() error {
	snapshot := s.compiler.Analyze()
	return s.applySnapshot(snapshot, s.captureDiagnosticRequest())
}

func (s *Server) applyDiagnosticResult(result diagnosticResult) error {
	if result.snapshot.Version != result.request.generation || s.compiler.Generation() != result.request.generation {
		return nil
	}
	if err := s.applySnapshot(result.snapshot, result.request); err != nil {
		return err
	}
	return s.finishAnalysisRequests(true)
}

func (s *Server) applySnapshot(snapshot compilerservice.Snapshot, request diagnosticRequest) error {
	previous := s.snapshot
	s.setSnapshot(snapshot)
	grouped := map[string][]diagnostic.Diagnostic{}
	for _, item := range snapshot.Diagnostics {
		if item.Path == "" {
			if err := s.showError(errors.New(item.Message)); err != nil {
				return err
			}
			continue
		}
		path := cleanPath(item.Path)
		grouped[path] = append(grouped[path], item)
	}
	targets := map[string]bool{}
	for path := range s.published {
		targets[path] = true
	}
	for path := range grouped {
		targets[path] = true
	}
	for path := range request.targets {
		targets[path] = true
	}
	paths := make([]string, 0, len(targets))
	for path := range targets {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		source, _ := snapshot.Source(path)
		items := make([]protocolDiagnostic, 0, len(grouped[path]))
		for _, item := range grouped[path] {
			items = append(items, s.protocolDiagnostic(snapshot, source, item))
		}
		params := publishDiagnosticsParams{URI: s.documentURI(path), Diagnostics: items}
		if previous := s.published[path]; previous != "" && previous != params.URI {
			if err := s.clearPublishedDiagnostics(path, nil); err != nil {
				return err
			}
		}
		if version, ok := request.versions[path]; ok {
			params.Version = &version
		}
		if err := s.stream.write(notification{JSONRPC: "2.0", Method: "textDocument/publishDiagnostics", Params: params}); err != nil {
			return err
		}
		if len(items) == 0 {
			delete(s.published, path)
		} else {
			s.published[path] = params.URI
		}
	}
	if s.inlayHintsChanged(previous, snapshot) {
		return s.stream.write(message{
			JSONRPC: "2.0", Method: "workspace/inlayHint/refresh",
			ID: json.RawMessage(fmt.Sprintf(`"inlay-%d"`, snapshot.Version)),
		})
	}
	return nil
}

// clearPublishedDiagnostics invalidates diagnostics computed for an older
// document version. Full analysis still republishes the diagnostics for the
// new version, but stale ranges do not remain visible while that work runs.
func (s *Server) clearPublishedDiagnostics(path string, version *int) error {
	uri, ok := s.published[path]
	if !ok {
		return nil
	}
	params := publishDiagnosticsParams{URI: uri, Version: version, Diagnostics: []protocolDiagnostic{}}
	if err := s.stream.write(notification{JSONRPC: "2.0", Method: "textDocument/publishDiagnostics", Params: params}); err != nil {
		return err
	}
	delete(s.published, path)
	return nil
}

func (s *Server) protocolDiagnostic(snapshot compilerservice.Snapshot, source []byte, item diagnostic.Diagnostic) protocolDiagnostic {
	severity := 1
	if item.Severity == diagnostic.Warning {
		severity = 2
	}
	result := protocolDiagnostic{
		Range: sourceSpan(source, item.Span), Severity: severity,
		Code: string(item.Code), Source: "trb", Message: item.Message,
	}
	for _, related := range item.Related {
		relatedPath := cleanPath(related.Location.Path)
		relatedSource, _ := snapshot.Source(relatedPath)
		result.RelatedInformation = append(result.RelatedInformation, relatedInformation{
			Location: location{URI: s.documentURI(relatedPath), Range: sourceSpan(relatedSource, related.Location.Span)},
			Message:  related.Message,
		})
	}
	if len(item.Fixes) > 0 {
		result.Data = map[string]interface{}{"fixes": len(item.Fixes)}
	}
	return result
}

func (s *Server) currentSnapshot() compilerservice.Snapshot {
	return s.snapshot
}

func (s *Server) setSnapshot(snapshot compilerservice.Snapshot) {
	if s.snapshot.Version != snapshot.Version {
		s.completionCandidates = completionCandidateCache{}
	}
	s.snapshot = snapshot
}

// Hover, completion and signature help can run before analysis finishes.
// Retain checked declarations only while their source is still current.
func (s *Server) editorContext(snapshot compilerservice.Snapshot, doc document) languageservice.Context {
	context, ok := snapshot.Context(doc.unit.ModulePath)
	if !ok || !snapshot.Stale && snapshot.Version == s.compiler.Generation() {
		return context
	}
	changed := make(map[string]bool)
	callerChanged := !context.MatchesSource(cleanPath(doc.unit.Filename), string(doc.source))
	if callerChanged {
		changed[doc.unit.Filename] = true
	}
	for _, path := range context.ModulePaths {
		// The import itself may have changed. Project candidates rebind
		// these names from current syntax. Package contracts stay checked.
		if target, found := s.document(path); found && (target.unit.CompilerOwned || target.unit.Official || target.unit.ExternalPackage) {
			continue
		}
		if callerChanged || !s.checkedTarget(snapshot, path) {
			changed[path] = true
		}
	}
	return context.WithoutSources(changed)
}

func (s *Server) candidatesForCompletion(snapshot compilerservice.Snapshot, modulePath string) languageservice.Context {
	generation := s.compiler.Generation()
	if cache := s.completionCandidates; cache.valid && cache.generation == generation && cache.modulePath == modulePath {
		return cache.context
	}
	var project languageservice.Context
	if snapshot.Version == generation {
		project = snapshot.ImportCandidates(modulePath)
	} else {
		project = s.compiler.CurrentImportCandidates(modulePath)
	}
	candidates := languageservice.MergeImportCandidateSets(project, s.standardCandidates)
	s.completionCandidates = completionCandidateCache{generation: generation, modulePath: modulePath, context: candidates, valid: true}
	return candidates
}

func (s *Server) currentAnalyzedSnapshot() (compilerservice.Snapshot, bool) {
	snapshot := s.currentSnapshot()
	return snapshot, snapshot.Version != 0 && snapshot.Version == s.compiler.Generation()
}

func (s *Server) unit(path string, source []byte) (compiler.SourceUnit, error) {
	path = cleanPath(path)
	if document, exists := s.documents[path]; exists {
		unit := document.unit
		unit.Source = append([]byte(nil), source...)
		return unit, nil
	}
	if unit, exists := s.base[path]; exists {
		unit.Source = append([]byte(nil), source...)
		return unit, nil
	}
	if s.resolveUnit == nil {
		return compiler.SourceUnit{}, fmt.Errorf("cannot derive a TypeRB module for %s", path)
	}
	return s.resolveUnit(path, source)
}

func (s *Server) document(path string) (document, bool) {
	path = cleanPath(path)
	if s.resolveWorkspace != nil && !s.fileRootFiles[path] {
		return document{}, false
	}
	if current, exists := s.documents[path]; exists {
		return current, true
	}
	unit, exists := s.base[path]
	if !exists {
		return document{}, false
	}
	return document{unit: unit, source: unit.Source}, true
}

func (s *Server) source(path string) ([]byte, bool) {
	document, exists := s.document(path)
	return document.source, exists
}

func (s *Server) semanticDocuments(snapshot compilerservice.Snapshot) []languageservice.SemanticDocument {
	paths := make(map[string]bool, len(s.base)+len(s.documents))
	for path := range s.base {
		paths[path] = true
	}
	for path := range s.documents {
		if s.resolveWorkspace == nil || s.fileRootFiles[path] {
			paths[path] = true
		}
	}
	ordered := make([]string, 0, len(paths))
	for path := range paths {
		ordered = append(ordered, path)
	}
	sort.Strings(ordered)
	result := make([]languageservice.SemanticDocument, 0, len(ordered))
	for _, path := range ordered {
		document, exists := s.document(path)
		if !exists {
			continue
		}
		context, _ := snapshot.Context(document.unit.ModulePath)
		result = append(result, languageservice.SemanticDocument{
			Path: path, Source: string(document.source), Mode: s.mode, Context: context,
		})
	}
	return result
}

func (s *Server) showError(err error) error {
	return s.stream.write(notification{JSONRPC: "2.0", Method: "window/showMessage", Params: map[string]interface{}{"type": 1, "message": err.Error()}})
}

func pathFromURI(value string) (string, error) {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "file" {
		return "", fmt.Errorf("TypeRB LSP requires a file URI; got %q", value)
	}
	// url.Parse has already decoded the path. A literal "%2F" in a
	// filename must not become a separator.
	path := parsed.Path
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	return cleanPath(filepath.FromSlash(path)), nil
}

func (s *Server) documentURI(path string) string {
	if current, ok := s.documents[cleanPath(path)]; ok && current.uri != "" {
		return current.uri
	}
	return uriFromPath(path)
}

func uriFromPath(path string) string {
	return absoluteFileURI(filepath.ToSlash(cleanPath(path)))
}

func absoluteFileURI(path string) string {
	// A Windows drive letter belongs in the path, after the empty authority.
	if len(path) >= 3 && path[1] == ':' && path[2] == '/' {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func cleanPath(path string) string {
	if absolute, err := filepath.Abs(path); err == nil {
		return filepath.Clean(absolute)
	}
	return filepath.Clean(path)
}

func offsetAt(source []byte, target position) int {
	line, character, offset := 0, 0, 0
	for offset < len(source) {
		if line == target.Line && character >= target.Character {
			return offset
		}
		r, size := utf8.DecodeRune(source[offset:])
		if r == '\n' {
			if line == target.Line {
				return offset
			}
			line++
			character = 0
			offset += size
			continue
		}
		if line == target.Line {
			character += utf16.RuneLen(r)
		}
		offset += size
	}
	return len(source)
}

func exactOffsetAt(source []byte, target position) (int, bool) {
	if target.Line < 0 || target.Character < 0 {
		return 0, false
	}
	line, character := 0, 0
	for offset := 0; offset < len(source); {
		if line == target.Line && character == target.Character {
			return offset, true
		}
		r, size := utf8.DecodeRune(source[offset:])
		if r == '\n' {
			if line == target.Line {
				return 0, false
			}
			line++
			character = 0
			offset += size
			continue
		}
		if line == target.Line {
			character += utf16.RuneLen(r)
			if character > target.Character {
				return 0, false
			}
		}
		offset += size
	}
	if line == target.Line && character == target.Character {
		return len(source), true
	}
	return 0, false
}

func positionAt(source []byte, target int) position {
	if target < 0 {
		target = 0
	}
	if target > len(source) {
		target = len(source)
	}
	result := position{}
	for offset := 0; offset < target; {
		r, size := utf8.DecodeRune(source[offset:])
		if offset+size > target {
			break
		}
		if r == '\n' {
			result.Line++
			result.Character = 0
		} else {
			result.Character += utf16.RuneLen(r)
		}
		offset += size
	}
	return result
}

func sourceSpan(source []byte, span token.Span) rangeValue {
	if len(source) == 0 {
		return rangeValue{
			Start: position{Line: max(span.Start.Line-1, 0), Character: max(span.Start.Column-1, 0)},
			End:   position{Line: max(span.End.Line-1, 0), Character: max(span.End.Column-1, 0)},
		}
	}
	return offsetRange(source, span.Start.Offset, span.End.Offset)
}

func refineDefinitionRange(source []byte, info languageservice.DefinitionInfo) rangeValue {
	start := max(info.Range.Start, 0)
	end := min(info.Range.End, len(source))
	tokens, _ := lexer.Lex(source)
	for _, item := range tokens {
		if item.Kind != token.Identifier || item.Span.Start.Offset < start || item.Span.End.Offset > end {
			continue
		}
		if sameIdentifierName(item.Lexeme, info.Name) {
			return identifierProtocolRange(source, item)
		}
	}
	return offsetRange(source, start, end)
}

func identifierProtocolRange(source []byte, item token.Token) rangeValue {
	start := item.Span.Start.Offset
	if strings.HasPrefix(item.Lexeme, "@") {
		start++
	}
	return offsetRange(source, start, item.Span.End.Offset)
}

func sameIdentifierName(left, right string) bool {
	return strings.TrimPrefix(left, "@") == strings.TrimPrefix(right, "@")
}

func validRenameIdentifier(name string) bool {
	if name == "" || strings.HasPrefix(name, "@") || renameReservedWords[name] {
		return false
	}
	tokens, diagnostics := lexer.Lex([]byte(name))
	return len(diagnostics) == 0 && len(tokens) == 2 && tokens[0].Kind == token.Identifier &&
		tokens[0].Lexeme == name && tokens[0].Span.Start.Offset == 0 && tokens[0].Span.End.Offset == len(name)
}

var renameReservedWords = map[string]bool{
	"and": true, "begin": true, "break": true, "case": true,
	"catch": true, "class": true, "def": true, "defer": true, "do": true, "else": true,
	"elsif": true, "end": true, "enum": true, "false": true,
	"fn": true, "for": true, "if": true, "implements": true, "import": true,
	"interface": true, "module": true, "mut": true, "next": true, "nil": true,
	"not": true, "or": true, "readonly": true, "record": true, "return": true,
	"self": true, "then": true, "true": true, "try": true, "type": true,
	"alias": true, "newtype": true,
	"unless": true, "until": true, "when": true, "while": true,
}

func offsetRange(source []byte, start, end int) rangeValue {
	return rangeValue{Start: positionAt(source, start), End: positionAt(source, end)}
}

func completionKind(kind languageservice.CompletionKind) int {
	switch kind {
	case languageservice.CompletionMethod:
		return 2
	case languageservice.CompletionFunction:
		return 3
	case languageservice.CompletionField:
		return 5
	case languageservice.CompletionVariable:
		return 6
	case languageservice.CompletionType:
		return 7
	case languageservice.CompletionModule:
		return 9
	case languageservice.CompletionConstant, languageservice.CompletionEnumMember, languageservice.CompletionValue:
		return 21
	case languageservice.CompletionKeyword:
		return 14
	default:
		return 1
	}
}

func protocolTextEdits(source []byte, edits []languageservice.TextEdit) []textEdit {
	result := make([]textEdit, 0, len(edits))
	for _, edit := range edits {
		result = append(result, textEdit{
			Range: offsetRange(source, edit.Range.Start, edit.Range.End), NewText: edit.NewText,
		})
	}
	return result
}

func overlaps(leftStart, leftEnd, rightStart, rightEnd int) bool {
	if leftEnd == leftStart {
		leftEnd++
	}
	if rightEnd == rightStart {
		rightEnd++
	}
	return leftStart < rightEnd && rightStart < leftEnd
}

func intersectsSelection(start, end, selectionStart, selectionEnd int) bool {
	if selectionStart == selectionEnd {
		return start <= selectionStart && selectionStart <= end
	}
	return overlaps(start, end, selectionStart, selectionEnd)
}

func hasErrors(items []diagnostic.Diagnostic) bool {
	for _, item := range items {
		if item.Severity == diagnostic.Error {
			return true
		}
	}
	return false
}
