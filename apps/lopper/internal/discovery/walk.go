package discovery

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/shinokamix/lopper/apps/lopper/internal/pathx"
)

// findRepos reports each repository met during the walk once, by its
// common git directory, and passes every linked worktree it meets to
// linked. A .git directory is a main worktree. A .git file leads to a git
// directory that may lie outside the roots: a linked worktree's
// repository, a submodule, or a --separate-git-dir or ".bare" layout. A
// bare repository has no .git and is found by its worktrees directory.
// Submodule repositories live inside a git directory, which the walk
// skips. findRepos looks them up there, because their checkout may be gone
// while their worktrees are not.
//
// Symlinks to directories are followed. Each physical directory is walked
// once, so links to an ancestor and overlapping roots cause no repeats. On
// Windows a directory may be walked twice, but never in a loop.
func findRepos(ctx context.Context, opts Options, found func(gitDir string), linked func(dir string, gf gitFile)) (met []string, err error) {
	var (
		seen   sync.Map
		mu     sync.Mutex
		places = map[string]place{}
	)
	var report func(gitDir string, at place)
	report = func(gitDir string, at place) {
		resolved := realPath(gitDir)
		if at.path != "" {
			mu.Lock()
			if old, ok := places[resolved]; !ok || at.own && !old.own {
				places[resolved] = at
			}
			mu.Unlock()
		}
		if _, dup := seen.LoadOrStore(resolved, struct{}{}); !dup {
			found(gitDir)
			submodules(gitDir, func(sub string) { report(sub, place{}) })
		}
	}
	dotGit := func(path string, typ fs.FileMode) bool {
		if typ.IsDir() {
			report(path, place{path, true})
			return false
		}
		if !typ.IsRegular() {
			return false
		}
		gf, ok := readGitFile(path)
		if !ok {
			return false
		}
		isLinked := gf.admin != gf.commonDir
		if isLinked {
			linked(physical(opts.Roots, filepath.Dir(path)), gf)
		}
		if !gf.repoGone {
			report(gf.commonDir, place{path, false})
		}
		return isLinked
	}

	for _, path := range opts.Known {
		if ctx.Err() != nil {
			break
		}
		if !pathx.Below(opts.Roots, path) {
			continue
		}
		info, err := os.Stat(path)
		switch {
		case err != nil:
		case filepath.Base(path) == ".git":
			dotGit(path, info.Mode().Type())
		case info.IsDir() && isBare(path):
			report(path, place{path, true})
		}
	}

	w := newWalker(ctx, opts.Sizes, dotGit, report)
	for _, root := range opts.Roots {
		root = filepath.Clean(root)
		info, err := checkRoot(root)
		if err != nil {
			return nil, err
		}
		if err := w.search(root, info); err != nil {
			return nil, err
		}
	}
	for _, at := range places {
		met = append(met, at.path)
	}
	slices.Sort(met)
	return met, nil
}

type place struct {
	path string
	own  bool
}

func isBare(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "worktrees"))
	return err == nil && info.IsDir() && isGitDir(dir)
}

// submodules calls found for every submodule repository in gitDir, under
// modules/<submodule path> and, for linked worktrees, under
// worktrees/<id>/modules. Nested submodules live in modules/ of their
// parent's repository, which found reaches in turn.
func submodules(gitDir string, found func(gitDir string)) {
	modules(filepath.Join(gitDir, "modules"), found)
	ids, _ := os.ReadDir(filepath.Join(gitDir, "worktrees"))
	for _, id := range ids {
		if id.IsDir() {
			modules(filepath.Join(gitDir, "worktrees", id.Name(), "modules"), found)
		}
	}
}

// modules finds the repositories below dir. A submodule path has several
// components when the submodule sits in a subdirectory of its superproject.
// modules does not follow symlinks, since git creates none there.
func modules(dir string, found func(gitDir string)) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if isGitDir(path) {
			found(path)
		} else {
			modules(path, found)
		}
	}
}

func physical(roots []string, dir string) string {
	resolved := realPath(dir)
	for _, root := range roots {
		if rel, ok := pathx.Within(realPath(root), resolved); ok {
			return filepath.Join(filepath.Clean(root), rel)
		}
	}
	return resolved
}

// realPath resolves the part of a missing path that exists, because git may
// record a missing worktree through a symlink the walk does not use.
func realPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(realPath(parent), filepath.Base(path))
}

func checkRoot(root string) (fs.FileInfo, error) {
	info, err := os.Stat(root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%s: no such directory", root)
	case err != nil:
		return nil, fmt.Errorf("scan %s: %w", root, err)
	case !info.IsDir():
		return nil, fmt.Errorf("%s: not a directory", root)
	}
	return info, nil
}
