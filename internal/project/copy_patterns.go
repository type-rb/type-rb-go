package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// CopyPatterns selects project-relative files for a source build.
type CopyPatterns []string

func (patterns *CopyPatterns) UnmarshalJSON(data []byte) error {
	var values []*string
	if err := json.Unmarshal(data, &values); err != nil || values == nil {
		return errors.New("copyFiles must be an array of strings")
	}
	result := make(CopyPatterns, 0, len(values))
	for _, value := range values {
		if value == nil {
			return errors.New("copyFiles must be an array of strings")
		}
		result = append(result, *value)
	}
	*patterns = result
	return nil
}

func validateCopyPattern(pattern string) error {
	if strings.HasPrefix(pattern, "!") || strings.ContainsAny(pattern, "\\:\x00?[]{}") {
		return fmt.Errorf("invalid copyFiles pattern %q: use relative paths, * and **", pattern)
	}
	for _, part := range strings.Split(pattern, "/") {
		if part == "" || part == "." || part == ".." || (part != "**" && strings.Contains(part, "**")) {
			return fmt.Errorf("invalid copyFiles pattern %q: use relative paths and complete ** segments", pattern)
		}
		if part == ".git" || part == ".trb" || part == "node_modules" {
			return fmt.Errorf("copyFiles pattern %q selects an excluded path", pattern)
		}
	}
	return nil
}
