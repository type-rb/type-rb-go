package compiler

import (
	"bytes"
	"sync"

	"github.com/type-rb/type-rb-go/internal/ast"
	"github.com/type-rb/type-rb-go/internal/checker"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/official"
	"github.com/type-rb/type-rb-go/internal/parser"
	"github.com/type-rb/type-rb-go/internal/resolver"
	"github.com/type-rb/type-rb-go/internal/sourcemap"
	"github.com/type-rb/type-rb-go/internal/testsuite"
	"github.com/type-rb/type-rb-go/internal/token"
)

// Analyzer retains immutable compiler inputs that can be reused by repeated
// project analysis. AnalyzeProject remains the one-shot compatibility entry
// point; long-lived clients such as the compiler service and REPL should own
// one Analyzer for the lifetime of their project snapshot.
type Analyzer struct {
	analysisMu sync.Mutex
	mu         sync.Mutex
	cache      map[parseCacheIdentity]parseCacheEntry
	state      *projectAnalysis
	parse      func(SourceUnit) (*ast.Program, []diagnostic.Diagnostic)
	check      func(*ast.Program, resolver.Result, checker.Options) (checker.Result, []diagnostic.Diagnostic)
}

type parseCacheIdentity struct {
	filename   string
	modulePath string
	initial    bool
}

type parseCacheEntry struct {
	unit        SourceUnit
	options     parseOptions
	program     *ast.Program
	diagnostics []diagnostic.Diagnostic
}

type parseOptions struct {
	mode              string
	goModule          string
	rubyLoader        string
	typeScriptRuntime string
	packageAliases    string
}

func NewAnalyzer() *Analyzer {
	return &Analyzer{
		cache: map[parseCacheIdentity]parseCacheEntry{},
		parse: parseSourceUnit,
		check: checker.CheckWithOptions,
	}
}

// AnalyzeProject returns checked semantic artifacts without backend output,
// reusing prepared syntax trees and dependency-aware semantic state.
func (a *Analyzer) AnalyzeProject(sources []SourceUnit, options Options) ([]*Artifact, error) {
	project, err := a.AnalyzeCheckedProject(sources, options)
	return project.Artifacts, err
}

// CheckedProject exposes syntax and the matching immutable checker results
// from one analysis. Consumers can build source indexes without a second
// check or retaining checker state in the executable IR. On a type error,
// Modules can contain partial results for read-only editor navigation.
// There are no artifacts and the failed analysis never enters the cache.
type CheckedProject struct {
	Artifacts []*Artifact
	Modules   map[string]checker.Result
}

func (a *Analyzer) AnalyzeCheckedProject(sources []SourceUnit, options Options) (CheckedProject, error) {
	a.analysisMu.Lock()
	defer a.analysisMu.Unlock()

	analysis, handled, err := analyzeChangedProject(a, a.state, sources, options, true)
	if !handled {
		analysis, err = analyzeProjectFull(a, sources, options, true, sources)
	}
	if err != nil {
		if analysis != nil {
			return CheckedProject{Modules: analysis.checkedPrograms}, err
		}
		return CheckedProject{}, err
	}
	a.state = analysis
	return CheckedProject{Artifacts: analysis.artifacts, Modules: analysis.checkedPrograms}, nil
}

// CheckIncompleteMember isolates a single recovered syntax tree from the live
// analyzer. Only locations from the temporary check are used for navigation.
func CheckIncompleteMember(sources []SourceUnit, options Options, unit SourceUnit, problem diagnostic.Diagnostic) CheckedProject {
	program := parser.ParseIncompleteMember(sourceUnitContents(unit), problem)
	if program == nil {
		return CheckedProject{}
	}
	analyzer := NewAnalyzer()
	analyzer.parse = func(source SourceUnit) (*ast.Program, []diagnostic.Diagnostic) {
		if equalParsedUnit(source, unit) {
			return program, nil
		}
		return parseSourceUnit(source)
	}
	project, _ := analyzer.AnalyzeCheckedProject(sources, options)
	return CheckedProject{Modules: project.Modules}
}

func parseSourceUnit(unit SourceUnit) (*ast.Program, []diagnostic.Diagnostic) {
	return parser.Parse(sourceUnitContents(unit))
}

func (a *Analyzer) checkProgram(program *ast.Program, resolution resolver.Result, options checker.Options) (checker.Result, []diagnostic.Diagnostic) {
	a.mu.Lock()
	if a.check == nil {
		a.check = checker.CheckWithOptions
	}
	check := a.check
	a.mu.Unlock()
	return check(program, resolution, options)
}

func (a *Analyzer) parseUnit(unit SourceUnit, options Options, initial bool) (*ast.Program, []diagnostic.Diagnostic) {
	identity := parseCacheIdentity{filename: unit.Filename, modulePath: unit.ModulePath, initial: initial}
	aliases := packageAliasesForSource(unit, options.PackageAliases)
	configured := parseOptions{
		mode: options.Mode, goModule: options.GoModule, rubyLoader: options.RubyLoader, typeScriptRuntime: options.TypeScriptRuntime,
		packageAliases: packageAliasFingerprint(aliases),
	}

	a.mu.Lock()
	if a.cache == nil {
		a.cache = map[parseCacheIdentity]parseCacheEntry{}
	}
	if a.parse == nil {
		a.parse = parseSourceUnit
	}
	cached, exists := a.cache[identity]
	if exists && equalParsedUnit(cached.unit, unit) && cached.options == configured {
		program := cached.program
		diagnostics := cloneParseDiagnostics(cached.diagnostics)
		a.mu.Unlock()
		return program, diagnostics
	}
	parse := a.parse
	a.mu.Unlock()

	program, diagnostics := parse(unit)
	configureProgram(program, options, unit.ModulePath, unit.Package)
	program.CompilerGeneratedStart = compilerGeneratedStart(unit)
	normalizeRubyNativeParameterSyntax(program, options.Mode, aliases)
	if initial {
		if unit.MainReplacement != "" {
			renameTopLevelMethod(program, MainFunction, unit.MainReplacement)
		}
		_, testDiagnostics := testsuite.Prepare(program, unit.Filename, unit.TestRegistration)
		diagnostics = append(diagnostics, testDiagnostics...)
		if official.OwnsModule(unit.ModulePath) && !unit.Official {
			diagnostics = append(diagnostics, diagnostic.Diagnostic{
				Code:     diagnostic.ProjectError,
				Severity: diagnostic.Error,
				Message:  "module path " + unit.ModulePath + " is reserved for TypeRB packages",
				Span:     program.Span(),
			})
		}
	}
	diagnostics = normalizeSourceDiagnostics(append(diagnostics, modeDiagnostics(program, options.Mode)...), unit, diagnostic.SyntaxError)

	entry := parseCacheEntry{
		unit: cloneParsedUnit(unit), options: configured, program: program,
		diagnostics: cloneParseDiagnostics(diagnostics),
	}
	a.mu.Lock()
	a.cache[identity] = entry
	a.mu.Unlock()
	return program, cloneParseDiagnostics(diagnostics)
}

func equalParsedUnit(left, right SourceUnit) bool {
	return left.CompilationUnit == right.CompilationUnit && left.Filename == right.Filename && left.ModulePath == right.ModulePath && left.Package == right.Package &&
		left.CompilerOwned == right.CompilerOwned && left.Official == right.Official && left.ExternalPackage == right.ExternalPackage &&
		left.TestRegistration == right.TestRegistration && left.MainReplacement == right.MainReplacement && bytes.Equal(left.Source, right.Source) &&
		equalCompilerGeneratedSources(left.CompilerGeneratedSources, right.CompilerGeneratedSources)
}

func cloneParsedUnit(unit SourceUnit) SourceUnit {
	unit.Source = append([]byte(nil), unit.Source...)
	unit.CompilerGeneratedSources = cloneCompilerGeneratedSources(unit.CompilerGeneratedSources)
	return unit
}

func sourceUnitContents(unit SourceUnit) []byte {
	result := append([]byte(nil), unit.Source...)
	for _, generated := range unit.CompilerGeneratedSources {
		if len(result) > 0 && result[len(result)-1] != '\n' {
			result = append(result, '\n')
		}
		result = append(result, '\n')
		result = append(result, generated.Source...)
	}
	return result
}

func compilerGeneratedStart(unit SourceUnit) int {
	if len(unit.CompilerGeneratedSources) == 0 {
		return 0
	}
	start := len(unit.Source)
	if start > 0 && unit.Source[start-1] != '\n' {
		start++
	}
	return start + 1
}

func compilerGeneratedOrigin(unit SourceUnit, offset int) (token.Span, bool) {
	contents := sourceUnitContents(unit)
	position := len(unit.Source)
	for _, generated := range unit.CompilerGeneratedSources {
		if position > 0 && position <= len(contents) && contents[position-1] != '\n' {
			position++
		}
		position++
		end := position + len(generated.Source)
		if offset >= position && offset <= end {
			return generated.Origin, true
		}
		position = end
	}
	return token.Span{}, false
}

func normalizeSourceDiagnostics(items []diagnostic.Diagnostic, unit SourceUnit, fallback diagnostic.Code) []diagnostic.Diagnostic {
	items = diagnostic.Normalize(items, unit.Filename, fallback)
	generated := make([]diagnostic.Diagnostic, 0, len(items))
	authored := make([]diagnostic.Diagnostic, 0, len(items))
	for _, item := range items {
		for index := range item.Related {
			if item.Related[index].Location.Path != unit.Filename {
				continue
			}
			if origin, ok := compilerGeneratedOrigin(unit, item.Related[index].Location.Span.Start.Offset); ok {
				item.Related[index].Location.Span = origin
			}
		}
		if origin, ok := compilerGeneratedOrigin(unit, item.Span.Start.Offset); ok {
			item.Span = origin
			item.Path = unit.Filename
			item.Fixes = nil
			generated = append(generated, item)
		} else {
			authored = append(authored, item)
		}
	}
	return append(generated, authored...)
}

func normalizeGeneratedSourceMap(mapping sourcemap.Map, unit SourceUnit) sourcemap.Map {
	for index := range mapping.Mappings {
		location := &mapping.Mappings[index].Source
		if location.Path != unit.Filename {
			continue
		}
		if origin, ok := compilerGeneratedOrigin(unit, location.Span.Start.Offset); ok {
			location.Span = origin
		}
	}
	return mapping
}

func cloneCompilerGeneratedSources(items []CompilerGeneratedSource) []CompilerGeneratedSource {
	result := make([]CompilerGeneratedSource, len(items))
	for index, item := range items {
		result[index] = item
		result[index].Source = append([]byte(nil), item.Source...)
	}
	return result
}

func equalCompilerGeneratedSources(left, right []CompilerGeneratedSource) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index].ID != right[index].ID || left[index].Origin != right[index].Origin || !bytes.Equal(left[index].Source, right[index].Source) {
			return false
		}
	}
	return true
}

func cloneParseDiagnostics(items []diagnostic.Diagnostic) []diagnostic.Diagnostic {
	result := append([]diagnostic.Diagnostic(nil), items...)
	for index := range result {
		result[index].Related = append([]diagnostic.RelatedInformation(nil), result[index].Related...)
		result[index].Fixes = append([]diagnostic.Fix(nil), result[index].Fixes...)
		for fixIndex := range result[index].Fixes {
			result[index].Fixes[fixIndex].Edits = append([]diagnostic.TextEdit(nil), result[index].Fixes[fixIndex].Edits...)
		}
	}
	return result
}
