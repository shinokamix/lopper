// Package pathx compares paths.
package pathx

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// SameDirectory reports whether first and second name the same directory.
func SameDirectory(first, second string) bool {
	if first == second {
		return true
	}
	left, err := os.Stat(first)
	if err != nil || !left.IsDir() {
		return false
	}
	right, err := os.Stat(second)
	return err == nil && os.SameFile(left, right)
}

// Within returns path relative to dir, and false if path lies outside dir.
func Within(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// Below reports whether path lies within any of roots.
func Below(roots []string, path string) bool {
	return slices.ContainsFunc(roots, func(root string) bool {
		_, ok := Within(filepath.Clean(root), path)
		return ok
	})
}

// GuardCWD reports an error if the current working directory is inside path.
func GuardCWD(path string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	target, err := os.Stat(path)
	if err != nil {
		return err
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	for {
		info, err := os.Stat(dir)
		if err != nil {
			return err
		}
		if os.SameFile(target, info) {
			return errors.New("the current directory is inside it")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}
