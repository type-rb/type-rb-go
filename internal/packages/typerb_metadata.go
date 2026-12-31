package packages

import (
	"sort"

	"github.com/type-rb/type-rb-go/internal/project"
)

// These models define metadata meaning explicitly. They do not depend on Go
// field order, omitempty, custom MarshalJSON methods, or compiler defaults.
func requirementsModel(requirements map[string]project.PackageRequirement) map[string]any {
	result := map[string]any{}
	for alias, requirement := range requirements {
		item := map[string]any{}
		if requirement.Path != "" {
			item["path"] = requirement.Path
		} else {
			item["version"] = requirement.Version
			if requirement.Source != "" {
				item["source"] = requirement.Source
			}
		}
		result[alias] = item
	}
	return result
}

func stringsModel(values map[string]string) map[string]any {
	result := map[string]any{}
	for key, value := range values {
		result[key] = value
	}
	return result
}

func arrayModel(values []string) []any {
	result := make([]any, len(values))
	for i, value := range values {
		result[i] = value
	}
	return result
}

func manifestModel(manifest *TypeRBManifest) map[string]any {
	sourceDir := manifest.SourceDir
	if sourceDir == "" {
		sourceDir = "src"
	}
	native := map[string]any{}
	for mode, dependencies := range manifest.NativeDependencies {
		if len(dependencies) != 0 {
			native[mode] = stringsModel(dependencies)
		}
	}
	tests := map[string]any{}
	for mode, test := range manifest.AdapterTests {
		tests[mode] = map[string]any{"config": test.Config, "command": arrayModel(test.Command)}
	}
	model := map[string]any{
		"formatVersion":        manifest.FormatVersion,
		"name":                 manifest.Name,
		"version":              manifest.Version,
		"sourceDir":            sourceDir,
		"packages":             requirementsModel(manifest.Packages),
		"nativeDependencies":   native,
		"declarationProviders": stringsModel(manifest.DeclarationProviders),
		"declarationAdapters":  stringsModel(manifest.DeclarationAdapters),
		"runtimeAdapters":      stringsModel(manifest.RuntimeAdapters),
		"adapterTests":         tests,
	}
	if !manifest.modesDefaulted && len(manifest.Modes) != 0 {
		modes := append([]string(nil), manifest.Modes...)
		sort.Strings(modes)
		model["modes"] = arrayModel(modes)
	}
	return model
}

func lockModel(lock *TypeRBLock) map[string]any {
	packages := map[string]any{}
	for name, locked := range lock.Packages {
		item := map[string]any{"version": locked.Version}
		if locked.Path != "" {
			item["path"] = locked.Path
			item["manifestChecksum"] = locked.ManifestChecksum
		} else {
			item["source"] = locked.Source
			item["revision"] = locked.Revision
			item["checksum"] = locked.Checksum
		}
		if len(locked.Dependencies) != 0 {
			item["dependencies"] = stringsModel(locked.Dependencies)
		}
		packages[name] = item
	}
	return map[string]any{
		"formatVersion":  lock.FormatVersion,
		"configChecksum": lock.ConfigChecksum,
		"imports":        stringsModel(lock.Imports),
		"packages":       packages,
	}
}
