// Package compilerservice owns reusable, editor-independent project snapshots.
// CLI, LSP, and future agent adapters can share overlays, diagnostics, checked
// artifacts, and language-service contexts without rebuilding compiler phases.
package compilerservice

import (
	"bytes"
	"path/filepath"
	"strings"
	"sync"

	"github.com/type-rb/type-rb-go/internal/compiler"
	"github.com/type-rb/type-rb-go/internal/diagnostic"
	"github.com/type-rb/type-rb-go/internal/ir"
	"github.com/type-rb/type-rb-go/internal/languageservice"
	"github.com/type-rb/type-rb-go/internal/testsuite"
)

type Snapshot struct {
	Version       uint64
	Diagnostics   []diagnostic.Diagnostic
	Artifacts     []*compiler.Artifact
	Stale         bool
	contexts      map[string]languageservice.Context
	sources       map[string][]byte
	imports       languageservice.ProjectImportCandidates
	recoveryFiles map[string]string
	navigation    map[string]languageservice.Context
}

func (s Snapshot) HasErrors() bool {
	for _, item := range s.Diagnostics {
		if item.Severity == diagnostic.Error {
			return true
		}
	}
	return false
}

func (s Snapshot) Context(modulePath string) (languageservice.Context, bool) {
	context, ok := s.contexts[modulePath]
	return context, ok
}

// NavigationContext contains only locations for the current generation.
// After a type error, resolved occurrences can still support navigation.
// Keep them separate from the last good contexts used for editing.
func (s Snapshot) NavigationContext(modulePath string) languageservice.Context {
	if s.navigation != nil {
		return s.navigation[modulePath]
	}
	return s.contexts[modulePath]
}

// ImportCandidates returns project declarations with one unambiguous import
// origin, excluding declarations owned by modulePath.
func (s Snapshot) ImportCandidates(modulePath string) languageservice.Context {
	return s.imports.ForModule(modulePath)
}

// Source returns the exact source input analyzed for path. The returned bytes
// are a copy, so callers cannot mutate the snapshot or a later cached result.
func (s Snapshot) Source(path string) ([]byte, bool) {
	source, ok := s.sources[cleanPath(path)]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), source...), true
}

// Service maintains immutable snapshots over project inputs and unsaved
// document overlays. Any input change invalidates the current analysis.
type Service struct {
	mu            sync.Mutex
	base          []compiler.SourceUnit
	options       compiler.Options
	overlays      map[string]compiler.SourceUnit
	generation    uint64
	snapshot      *Snapshot
	lastGood      []*compiler.Artifact
	contexts      map[string]languageservice.Context
	imports       languageservice.ProjectImportCandidates
	importSources map[string][]byte
	analyze       func([]compiler.SourceUnit, compiler.Options) (compiler.CheckedProject, error)
}

func New(units []compiler.SourceUnit, options compiler.Options) *Service {
	analyzer := compiler.NewAnalyzer()
	return &Service{
		base: cloneUnits(units), options: options, overlays: map[string]compiler.SourceUnit{},
		generation: 1, contexts: map[string]languageservice.Context{}, analyze: analyzer.AnalyzeCheckedProject,
	}
}

// Generation returns the current input generation. It advances whenever a
// workspace input or editor overlay changes.
func (s *Service) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// SetDocument installs an unsaved source unit. Existing project files and new
// files use the same operation; adapters are responsible for deriving the
// module and package names of a newly created file.
func (s *Service) SetDocument(unit compiler.SourceUnit) {
	unit = cloneUnit(unit)
	key := cleanPath(unit.Filename)
	unit.Filename = key

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, base := range s.base {
		base.Filename = cleanPath(base.Filename)
		if base.Filename != key || !equalUnit(base, unit) {
			continue
		}
		if _, exists := s.overlays[key]; exists {
			delete(s.overlays, key)
			s.generation++
			s.snapshot = nil
		}
		return
	}
	if previous, exists := s.overlays[key]; exists && equalUnit(previous, unit) {
		return
	}
	s.overlays[key] = unit
	s.generation++
	s.snapshot = nil
}

// SetWorkspaceDocument updates the on-disk project input beneath any open
// editor overlay. Closing an overlay therefore restores the latest saved file.
func (s *Service) SetWorkspaceDocument(unit compiler.SourceUnit) {
	unit = cloneUnit(unit)
	key := cleanPath(unit.Filename)
	unit.Filename = key

	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.base {
		if cleanPath(s.base[index].Filename) != key {
			continue
		}
		previous := cloneUnit(s.base[index])
		previous.Filename = key
		if equalUnit(previous, unit) {
			return
		}
		s.base[index] = unit
		s.generation++
		s.snapshot = nil
		return
	}
	s.base = append(s.base, unit)
	s.generation++
	s.snapshot = nil
}

// ReplaceWorkspaceDocuments atomically replaces the on-disk workspace input.
// Open document overlays are preserved and continue to take precedence over
// the replacement units.
func (s *Service) ReplaceWorkspaceDocuments(units []compiler.SourceUnit) {
	next := cloneUnits(units)
	for index := range next {
		next[index].Filename = cleanPath(next[index].Filename)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if equalUnits(s.base, next) {
		return
	}
	s.base = next
	s.generation++
	s.snapshot = nil
}

// RemoveWorkspaceDocument removes an on-disk project input while preserving an
// open editor overlay until the editor closes it.
func (s *Service) RemoveWorkspaceDocument(filename string) {
	key := cleanPath(filename)
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.base {
		if cleanPath(s.base[index].Filename) != key {
			continue
		}
		s.base = append(s.base[:index], s.base[index+1:]...)
		s.generation++
		s.snapshot = nil
		return
	}
}

// CloseDocument removes an unsaved overlay and restores the on-disk project
// unit, if one exists.
func (s *Service) CloseDocument(filename string) {
	key := cleanPath(filename)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.overlays[key]; !exists {
		return
	}
	delete(s.overlays, key)
	s.generation++
	s.snapshot = nil
}

// Analyze returns the current immutable project snapshot. Project analysis
// happens outside the service lock. If inputs change concurrently, the
// obsolete result is discarded and analysis restarts from the newer
// generation.
func (s *Service) Analyze() Snapshot {
	for {
		if result, current := s.AnalyzeOnce(); current {
			return result
		}
	}
}

// AnalyzeOnce analyzes one captured input generation. Analysis happens outside
// the service lock. If an input changes before it finishes, the obsolete result
// is not committed and current is false.
func (s *Service) AnalyzeOnce() (result Snapshot, current bool) {
	s.mu.Lock()
	if s.snapshot != nil {
		result = *s.snapshot
		s.mu.Unlock()
		return result, true
	}
	generation := s.generation
	units := s.currentUnitsLocked()
	options := s.options
	lastGood := append([]*compiler.Artifact(nil), s.lastGood...)
	lastContexts := s.contexts
	lastImports, lastSources := s.imports, s.importSources
	analyze := s.analyze
	s.mu.Unlock()

	project, err := analyze(units, options)
	artifacts := project.Artifacts
	s.mu.Lock()
	if s.generation != generation {
		s.mu.Unlock()
		return Snapshot{}, false
	}
	s.mu.Unlock()

	diagnostics := diagnosticsFor(err)
	contexts := lastContexts
	sources := projectImportSources(units)
	var imports languageservice.ProjectImportCandidates
	var recoveryFiles map[string]string
	var navigation map[string]languageservice.Context
	stale := err != nil && len(lastGood) > 0
	visibleArtifacts := lastGood
	if err == nil {
		visibleArtifacts = artifacts
		contexts = buildContexts(artifacts)
		indexCheckedSources(contexts, project, units)
		imports = buildProjectImportCandidates(artifacts)
		stale = false
	} else {
		navigation = make(map[string]languageservice.Context)
		if recovered := memberNavigation(units, options, diagnostics); len(recovered.Modules) > 0 {
			project = recovered
		}
		indexCheckedSources(navigation, project, units)
		removeConflictingImportRoots(sources)
		imports = lastImports.WithSourceChanges(lastSources, sources)
		// Share the same eligible modules and collision rules as completion.
		recoveryFiles = make(map[string]string, len(sources))
		for _, unit := range units {
			if _, eligible := sources[unit.ModulePath]; !eligible {
				continue
			}
			path := cleanPath(unit.Filename)
			if _, duplicate := recoveryFiles[unit.ModulePath]; duplicate {
				path = ""
			}
			recoveryFiles[unit.ModulePath] = path
		}
	}
	result = Snapshot{
		Version: generation, Diagnostics: diagnostics,
		Artifacts: append([]*compiler.Artifact(nil), visibleArtifacts...),
		Stale:     stale, contexts: contexts, sources: sourceSnapshot(units),
		imports: imports, recoveryFiles: recoveryFiles, navigation: navigation,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.generation != generation {
		return Snapshot{}, false
	}
	if err == nil {
		s.lastGood = append([]*compiler.Artifact(nil), artifacts...)
		s.contexts = contexts
	}
	s.imports, s.importSources = imports, sources
	s.snapshot = &result
	return result, true
}

func projectImportSources(units []compiler.SourceUnit) map[string][]byte {
	sources := make(map[string][]byte, len(units))
	for _, unit := range units {
		if !unit.CompilerOwned && !unit.Official && !unit.ExternalPackage && !testsuite.IsTestFile(unit.Filename) {
			sources[unit.ModulePath] = unit.Source
		}
	}
	return sources
}

// A file and its directory index cannot share an import root. Keep both
// out of the fallback index (including its source snapshot) so that an
// unchanged peer will be reindexed when the conflict disappears.
func removeConflictingImportRoots(sources map[string][]byte) {
	var conflicts []string
	for path := range sources {
		if root, ok := strings.CutSuffix(path, "/index"); ok {
			if _, exists := sources[root]; exists {
				conflicts = append(conflicts, root, path)
			}
		}
	}
	for _, path := range conflicts {
		delete(sources, path)
	}
}

func (s *Service) currentUnitsLocked() []compiler.SourceUnit {
	units := s.currentUnitViewsLocked()
	for i, unit := range units {
		units[i] = cloneUnit(unit)
	}
	return units
}

// Source buffers and aliases are copied on entry and replaced, never mutated.
// Import indexing can read them without copying the whole workspace per edit.
func (s *Service) currentUnitViewsLocked() []compiler.SourceUnit {
	units := append([]compiler.SourceUnit(nil), s.base...)
	indexes := make(map[string]int, len(units))
	for index := range units {
		units[index].Filename = cleanPath(units[index].Filename)
		indexes[units[index].Filename] = index
	}
	for filename, overlay := range s.overlays {
		if index, exists := indexes[filename]; exists {
			units[index] = overlay
		} else {
			units = append(units, overlay)
		}
	}
	return units
}

func diagnosticsFor(err error) []diagnostic.Diagnostic {
	if err == nil {
		return nil
	}
	if compilation, ok := err.(*compiler.CompileError); ok {
		return append([]diagnostic.Diagnostic(nil), compilation.Diagnostics...)
	}
	return []diagnostic.Diagnostic{{Code: diagnostic.ProjectError, Severity: diagnostic.Error, Message: err.Error()}}
}

func buildContexts(artifacts []*compiler.Artifact) map[string]languageservice.Context {
	programs := make([]*ir.Program, 0, len(artifacts))
	for _, artifact := range artifacts {
		if artifact != nil && artifact.IR != nil {
			programs = append(programs, artifact.IR)
		}
	}
	return languageservice.BuildContexts(programs)
}

func indexCheckedSources(contexts map[string]languageservice.Context, project compiler.CheckedProject, units []compiler.SourceUnit) {
	files := make(map[string]languageservice.CheckedFile)
	for _, unit := range units {
		checked, ok := project.Modules[unit.ModulePath]
		if !ok || checked.Program == nil || unit.ExternalPackage || unit.Official || unit.CompilerOwned {
			continue
		}
		files[unit.ModulePath] = languageservice.CheckedFile{Path: cleanPath(unit.Filename), Source: string(unit.Source), Result: checked}
	}
	languageservice.IndexCheckedSources(contexts, files)
}

func buildProjectImportCandidates(artifacts []*compiler.Artifact) languageservice.ProjectImportCandidates {
	programs := make([]*ir.Program, 0, len(artifacts))
	for _, artifact := range artifacts {
		if artifact == nil || artifact.IR == nil || artifact.CompilerOwned || artifact.Official || artifact.ExternalPackage || testsuite.IsTestFile(artifact.Filename) {
			continue
		}
		programs = append(programs, artifact.IR)
	}
	return languageservice.BuildProjectImportCandidates(programs)
}

func cloneUnits(units []compiler.SourceUnit) []compiler.SourceUnit {
	result := make([]compiler.SourceUnit, len(units))
	for index, unit := range units {
		result[index] = cloneUnit(unit)
	}
	return result
}

func sourceSnapshot(units []compiler.SourceUnit) map[string][]byte {
	result := make(map[string][]byte, len(units))
	for _, unit := range units {
		// currentUnitsLocked already returns private clones. Transfer those
		// immutable buffers into the snapshot and copy only when Source exposes
		// one to a caller.
		result[cleanPath(unit.Filename)] = unit.Source
	}
	return result
}

func cloneUnit(unit compiler.SourceUnit) compiler.SourceUnit {
	unit.Source = append([]byte(nil), unit.Source...)
	if unit.PackageAliases != nil {
		unit.PackageAliases = cloneStrings(unit.PackageAliases)
	}
	return unit
}

func cloneStrings(values map[string]string) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func equalUnit(left, right compiler.SourceUnit) bool {
	return left.Filename == right.Filename && left.ModulePath == right.ModulePath && left.Package == right.Package &&
		equalStrings(left.PackageAliases, right.PackageAliases) &&
		left.CompilerOwned == right.CompilerOwned && left.Official == right.Official && left.ExternalPackage == right.ExternalPackage &&
		left.TestRegistration == right.TestRegistration && left.MainReplacement == right.MainReplacement &&
		bytes.Equal(left.Source, right.Source)
}

func equalStrings(left, right map[string]string) bool {
	if (left == nil) != (right == nil) || len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if other, exists := right[key]; !exists || other != value {
			return false
		}
	}
	return true
}

func equalUnits(left, right []compiler.SourceUnit) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		previous := cloneUnit(left[index])
		previous.Filename = cleanPath(previous.Filename)
		if !equalUnit(previous, right[index]) {
			return false
		}
	}
	return true
}

func cleanPath(path string) string {
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return filepath.Clean(path)
}
