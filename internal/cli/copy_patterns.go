package cli

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// A position is the next component to match. Keep both choices for **,
// so an arbitrary number of recursive segments never causes backtracking.
type copyPattern struct {
	index     int
	parts     []string
	positions []int
}

func (p copyPattern) advance(name string, directory bool) (copyPattern, bool) {
	next := p
	next.positions = nil
	hit := false
	hidden := strings.HasPrefix(name, ".")
	active := make([]bool, len(p.parts)+1)
	for _, i := range p.positions {
		active[i] = true
	}
	for i, part := range p.parts {
		if !active[i] {
			continue
		}
		if part == "**" {
			active[i+1] = true
			if hidden {
				continue
			}
			if directory {
				next.positions = append(next.positions, i)
			}
			if !directory && i == len(p.parts)-1 {
				return next, true
			}
			continue
		}
		if hidden && !strings.HasPrefix(part, ".") {
			continue
		}
		match, _ := path.Match(part, name) // Config validation restricts the grammar to *.
		if !match {
			continue
		}
		if i+1 == len(p.parts) {
			hit = true
		} else if directory {
			next.positions = append(next.positions, i+1)
		}
	}
	return next, hit
}

func selectCopies(root, output string, patterns []string) ([]string, error) {
	var files []string
	outputInfo, _ := os.Lstat(output)
	matched := make([]bool, len(patterns))
	var pending []copyPattern
	for i, s := range patterns {
		pending = append(pending, copyPattern{i, strings.Split(s, "/"), []int{0}})
	}
	var walk func(string, []copyPattern) error
	walk = func(prefix string, ps []copyPattern) error {
		if len(ps) == 0 {
			return nil
		}
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(prefix)))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			rel := prefix + name
			directory := entry.IsDir()
			if name == ".git" || name == ".trb" || name == "node_modules" || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if directory {
				if outputInfo != nil {
					info, err := entry.Info()
					if err != nil {
						return err
					}
					if os.SameFile(outputInfo, info) {
						continue
					}
				}
				if strings.HasPrefix(name, "trb-test-") || strings.HasPrefix(name, "trb-run-") || filepath.Join(root, filepath.FromSlash(rel)) == output {
					continue
				}
			} else if !entry.Type().IsRegular() || strings.HasSuffix(name, ".trb") {
				continue
			}
			var children []copyPattern
			selected := false
			for _, p := range ps {
				next, hit := p.advance(name, directory)
				if hit && !directory {
					matched[p.index] = true
					selected = true
				}
				if hit && directory && patterns[p.index] == rel {
					return fmt.Errorf("copyFiles selects directory %q: use %q", rel, rel+"/**")
				}
				if len(next.positions) > 0 {
					children = append(children, next)
				}
			}
			if selected {
				files = append(files, rel)
			}
			if directory {
				if err := walk(rel+"/", children); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk("", pending); err != nil {
		return nil, err
	}
	for i, ok := range matched {
		if !ok {
			return nil, fmt.Errorf("copyFiles pattern %q matched no eligible files", patterns[i])
		}
	}
	return files, nil
}
