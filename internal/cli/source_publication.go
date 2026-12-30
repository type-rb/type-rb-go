package cli

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

type built struct {
	input, output string
	data          []byte
}

func outputKey(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }

func outputStamp(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%o:%x", info.Mode().Perm(), h.Sum(nil)), nil
}

// Check the full set of destinations, including unselected modules.
func checkCopyDestinations(files, reserved []string) error {
	paths, parents := map[string]bool{}, map[string]bool{}
	for _, name := range reserved {
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return fmt.Errorf("invalid output %s", name)
		}
		paths[name] = true
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			parents[parent] = true
		}
	}
	for _, name := range files {
		for item := name; item != "."; item = path.Dir(item) {
			if paths[item] || parents[name] {
				return fmt.Errorf("copyFiles path %q collides with generated output", name)
			}
		}
	}
	return nil
}

func ensureOutputDirectory(root, dir string, created *[]string) error {
	if root == dir {
		return nil
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := ensureOutputDirectory(root, parent, created); err != nil {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(dir, 0755); err != nil {
			return err
		}
		if created != nil {
			*created = append(*created, dir)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("source output directory is a symbolic link: %s", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("not a source output directory: %s", dir)
	}
	return nil
}

// Only act on paths observed in the output. A receipt never supplies a
// pathname, and a change to either permissions or contents breaks ownership.
func staleOutputs(out, stage string, old, current map[string]string) ([]string, error) {
	if len(old) == 0 {
		return nil, nil
	}
	var stale []string
	err := filepath.WalkDir(out, func(file string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if file == out {
			return nil
		}
		if e.IsDir() {
			if file == stage || e.Name() == ".git" || e.Name() == "node_modules" || e.Name() == ".trb" {
				return filepath.SkipDir
			}
			return nil
		}
		if !e.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(out, file)
		if err != nil {
			return err
		}
		key := outputKey(filepath.ToSlash(rel))
		if old[key] == "" || current[key] != "" {
			return nil
		}
		if stamp, err := outputStamp(file); err == nil && stamp == old[key] {
			stale = append(stale, file)
		}
		return nil
	})
	return stale, err
}

func publishSourceTree(root, out string, patterns []string, artifacts []built, reserved []string, full bool, dependencies func(string) error) error {
	rel, err := filepath.Rel(root, out)
	if err != nil {
		return err
	}
	if len(patterns) > 0 && rel == "." {
		return errors.New("copyFiles requires an output directory distinct from the project root")
	}
	anchor := root
	if !filepath.IsLocal(rel) {
		// An explicit --out-dir can name another tree. Start at its nearest
		// existing parent, as the project root is no longer an ancestor.
		anchor = filepath.Dir(out)
		for {
			if _, err := os.Stat(anchor); !errors.Is(err, fs.ErrNotExist) {
				break
			}
			if filepath.Dir(anchor) == anchor {
				return fmt.Errorf("invalid output directory %s", out)
			}
			anchor = filepath.Dir(anchor)
		}
	}
	state := filepath.Join(root, ".trb")
	if err := ensureOutputDirectory(root, state, nil); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(state, "source-output.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err := acquireWorkspaceLease(lock, false); err != nil {
		return err
	}
	defer releaseWorkspaceLease(lock)
	files, err := selectCopies(root, out, patterns)
	if err != nil {
		return err
	}
	for _, a := range artifacts {
		name, err := filepath.Rel(out, a.output)
		if err != nil || !filepath.IsLocal(name) {
			return fmt.Errorf("invalid output %s", a.output)
		}
		reserved = append(reserved, filepath.ToSlash(name))
	}
	if err := checkCopyDestinations(files, reserved); err != nil {
		return err
	}
	receipt := filepath.Join(state, "source-output-"+outputKey(out)+".json")
	old := map[string]string{}
	if data, err := os.ReadFile(receipt); err == nil {
		if err := json.Unmarshal(data, &old); err != nil || old == nil {
			return fmt.Errorf("invalid output receipt %s", receipt)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	current := map[string]string{}
	if !full {
		current = old
	}
	if err := ensureOutputDirectory(anchor, out, nil); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(out, ".trb-build-")
	if err != nil {
		return err
	}
	defer func() {
		if !errors.Is(err, errRestore) {
			os.RemoveAll(stage)
		}
	}()
	var pending []string
	add := func(name string, data []byte, mode fs.FileMode) error {
		file := filepath.Join(stage, fmt.Sprint(len(pending)))
		if err := os.WriteFile(file, data, 0600); err != nil {
			return err
		}
		if err := os.Chmod(file, mode.Perm()); err != nil {
			return err
		}
		current[outputKey(name)] = fmt.Sprintf("%o:%x", mode.Perm(), sha256.Sum256(data))
		pending = append(pending, filepath.Join(out, filepath.FromSlash(name)))
		return nil
	}
	for _, name := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Lstat(file)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("cannot copy %s", file)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if err := add(name, data, info.Mode()); err != nil {
			return err
		}
	}
	for _, a := range artifacts {
		name, _ := filepath.Rel(out, a.output)
		if err := add(filepath.ToSlash(name), a.data, 0644); err != nil {
			return err
		}
	}
	if dependencies != nil {
		if err := dependencies(stage); err != nil {
			return err
		}
		if data, err := os.ReadFile(filepath.Join(stage, "go.mod")); err == nil {
			if err := add("go.mod", data, 0644); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	var stale []string
	if full {
		stale, err = staleOutputs(out, stage, old, current)
		if err != nil {
			return err
		}
	}
	err = installSourceTree(out, stage, pending, stale, receipt, current)
	return err
}

// Retain backups until every write and the new receipt have been published.
func installSourceTree(out, stage string, pending, stale []string, receipt string, current map[string]string) (err error) {
	var saved, created, installed []string
	backup := func(i int) string { return filepath.Join(stage, fmt.Sprint("old-", i)) }
	save := func(name string) error {
		if err := os.Rename(name, backup(len(saved))); err != nil {
			return err
		}
		saved = append(saved, name)
		return nil
	}
	defer func() {
		if err == nil {
			return
		}
		var restore error
		for _, name := range installed {
			restore = errors.Join(restore, os.Remove(name))
		}
		for i := len(created) - 1; i >= 0; i-- {
			restore = errors.Join(restore, os.Remove(created[i]))
		}
		for i := len(saved) - 1; i >= 0; i-- {
			restore = errors.Join(restore, os.Rename(backup(i), saved[i]))
		}
		if restore != nil {
			err = fmt.Errorf("%w in %s: %w", errRestore, stage, errors.Join(err, restore))
		}
	}()
	parents := map[string]bool{}
	for _, name := range stale {
		if err := save(name); err != nil {
			return err
		}
		for p := filepath.Dir(name); p != out; p = filepath.Dir(p) {
			parents[p] = true
		}
	}
	for i, name := range pending {
		if err := ensureOutputDirectory(out, filepath.Dir(name), &created); err != nil {
			return err
		}
		info, err := os.Lstat(name)
		if err == nil {
			if info.IsDir() {
				// A directory can be displaced only when all of its contents have
				// just been backed up as unchanged, obsolete outputs.
				if err := filepath.WalkDir(name, func(p string, d fs.DirEntry, err error) error {
					if err != nil {
						return err
					}
					if !d.IsDir() || !parents[p] {
						return fmt.Errorf("cannot replace unowned output %s", p)
					}
					return nil
				}); err != nil {
					return err
				}
			} else if !info.Mode().IsRegular() {
				return fmt.Errorf("cannot replace output %s", name)
			}
			if err := save(name); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.Rename(filepath.Join(stage, fmt.Sprint(i)), name); err != nil {
			return err
		}
		installed = append(installed, name)
	}
	meta, err := os.CreateTemp(filepath.Dir(receipt), "receipt-*")
	if err != nil {
		return err
	}
	defer os.Remove(meta.Name())
	if err := errors.Join(json.NewEncoder(meta).Encode(current), meta.Close()); err != nil {
		return err
	}
	return os.Rename(meta.Name(), receipt)
}

var errRestore = errors.New("cannot restore source outputs, backups retained")
