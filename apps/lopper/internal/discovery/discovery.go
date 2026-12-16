// Package discovery finds git repositories on disk, lists their linked
// worktrees and measures them. It never decides whether a worktree is safe
// to delete.
package discovery

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/shinokamix/lopper/apps/lopper/internal/gitx"
	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
)

// Options control a discovery run.
type Options struct {
	Roots   []string // walked in full, skipping no directory below them
	Listers int      // concurrent `git worktree list` processes; less than 1 means 1
	// Known are places, as Met received them, where an earlier scan met
	// repositories. Scan checks those below Roots before the walk, so their
	// repositories are listed first. Known never changes which worktrees
	// Scan finds.
	Known []string
	// Met, if set, receives the places where a scan met repositories, for a
	// later scan's Known. Scan calls it only after a walk that neither failed
	// nor was cancelled.
	Met func(places []string)
	// Sizes, if set, receives the size of every worktree Scan emits.
	Sizes *Sizes
}

// Scan walks opts.Roots and calls emit, possibly concurrently, for every
// linked worktree found. That includes orphaned ones no repository tracks,
// moved ones at their new path, and unconfirmed ones whose .git file names a
// repository that did not or could not list them. A missing or unreadable
// root is an error. Scan skips unreadable directories below a root.
func Scan(ctx context.Context, git gitx.Runner, opts Options, emit func(lopper.Worktree)) error {
	if opts.Sizes != nil {
		defer opts.Sizes.end()
		emit = opts.Sizes.track(emit)
	}
	gitDirs := make(chan string, 64)
	c := newClassifier()

	var wg sync.WaitGroup
	for range max(opts.Listers, 1) {
		wg.Go(func() {
			for gitDir := range gitDirs {
				c.list(ctx, git, gitDir, emit)
			}
		})
	}

	met, err := findRepos(ctx, opts,
		func(gitDir string) { gitDirs <- gitDir },
		c.recordLinked)
	close(gitDirs)
	wg.Wait()
	if err == nil && ctx.Err() == nil && opts.Met != nil {
		opts.Met(met)
	}

	if ctx.Err() == nil {
		c.finish(emit)
	}
	if opts.Sizes != nil && ctx.Err() == nil {
		newWalker(ctx, opts.Sizes, nil, nil).measure(opts.Sizes.unmeasured())
	}
	if err == nil {
		err = ctx.Err()
	}
	return err
}

// ErrNotFound is returned by Probe when path holds no linked worktree and by
// LookupGone when repo lists no gone linked worktree at path. A main worktree,
// a submodule or a plain directory never is one.
var ErrNotFound = errors.New("not a linked worktree")

// Probe inspects only path, its .git file and the repository it names,
// returning the linked worktree at path with the same classification rules as
// Scan. It never walks path or discovers other repositories.
func Probe(ctx context.Context, git gitx.Runner, path string) (lopper.Worktree, error) {
	if err := ctx.Err(); err != nil {
		return lopper.Worktree{}, err
	}
	if !filepath.IsAbs(path) {
		return lopper.Worktree{}, ErrNotFound
	}
	dotGit := filepath.Join(path, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil || !info.Mode().IsRegular() {
		return lopper.Worktree{}, ErrNotFound
	}
	gf, ok := readGitFile(dotGit)
	if !ok || gf.admin == gf.commonDir {
		return lopper.Worktree{}, ErrNotFound
	}
	c := newClassifier()
	c.recordLinked(path, gf)
	want := realPath(path)
	var result lopper.Worktree
	collect := func(wt lopper.Worktree) {
		if realPath(wt.Path) == want {
			result = wt
		}
	}
	if !gf.repoGone {
		only := []string{want}
		if gf.movedFrom != "" {
			only = append(only, realPath(gf.movedFrom))
		}
		c.list(ctx, git, gf.commonDir, collect, only...)
	}
	if err := ctx.Err(); err != nil {
		return lopper.Worktree{}, err
	}
	c.finish(collect)
	if result.Path == "" || result.State == lopper.StateGone {
		return lopper.Worktree{}, ErrNotFound
	}
	return result, nil
}

// LookupGone checks the original repository's record for a gone linked worktree
// at path, never a new checkout there.
func LookupGone(ctx context.Context, git gitx.Runner, repo, path string) (lopper.Worktree, error) {
	if err := ctx.Err(); err != nil {
		return lopper.Worktree{}, err
	}
	if !filepath.IsAbs(repo) || !filepath.IsAbs(path) {
		return lopper.Worktree{}, ErrNotFound
	}
	if !isGitDir(repo) {
		repo = filepath.Join(repo, ".git")
	}
	want := realPath(path)
	var result lopper.Worktree
	_, err := listRepo(ctx, git, repo, func(wt lopper.Worktree) {
		if wt.State == lopper.StateGone && realPath(wt.Path) == want && isGone(wt.Path) {
			result = wt
		}
	})
	if err != nil {
		return lopper.Worktree{}, err
	}
	if result.Path == "" {
		return lopper.Worktree{}, ErrNotFound
	}
	return result, nil
}

// NestedRepos counts entries named .git (in any case) below the top level of
// path without following symlinks.
func NestedRepos(ctx context.Context, path string) (int, error) {
	sizes := NewSizes()
	sizes.SkipBytes = true
	newWalker(ctx, sizes, nil, nil).measure([]string{path})
	sizes.end()
	_, nested, err := sizes.Wait(ctx, path)
	return nested, err
}

type classifier struct {
	mu         sync.Mutex
	listed     map[string]bool
	missing    map[string]lopper.Worktree
	orphans    map[string]linkedDir
	candidates map[string]linkedDir
	listErrs   map[string]string
	repos      map[string]lopper.Repo
}

type linkedDir struct {
	dir string
	gf  gitFile
}

func newClassifier() *classifier {
	return &classifier{
		listed:     map[string]bool{},
		missing:    map[string]lopper.Worktree{},
		orphans:    map[string]linkedDir{},
		candidates: map[string]linkedDir{},
		listErrs:   map[string]string{},
		repos:      map[string]lopper.Repo{},
	}
}

func (c *classifier) recordLinked(dir string, gf gitFile) {
	dir = filepath.Clean(dir)
	key := realPath(dir)
	c.mu.Lock()
	defer c.mu.Unlock()
	if gf.orphaned {
		c.orphans[key] = linkedDir{dir: dir, gf: gf}
		return
	}
	c.candidates[key] = linkedDir{dir: dir, gf: gf}
}

func (c *classifier) list(ctx context.Context, git gitx.Runner, gitDir string, emit func(lopper.Worktree), only ...string) {
	repo, err := listRepo(ctx, git, gitDir, func(wt lopper.Worktree) {
		if len(only) != 0 && !slices.Contains(only, realPath(wt.Path)) {
			return
		}
		if !present(&wt) {
			c.mu.Lock()
			c.missing[recordKey(gitDir, wt.Path)] = wt
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		c.listed[realPath(wt.Path)] = true
		c.mu.Unlock()
		emit(wt)
	})
	c.mu.Lock()
	if err != nil {
		c.listErrs[realPath(gitDir)] = firstLine(err.Error())
	} else if repo.Path != "" {
		c.repos[realPath(gitDir)] = repo
	}
	c.mu.Unlock()
}

func (c *classifier) finish(emit func(lopper.Worktree)) {
	for _, key := range slices.Sorted(maps.Keys(c.orphans)) {
		if c.listed[key] {
			continue
		}
		o := c.orphans[key]
		if o.gf.movedFrom != "" {
			from := recordKey(o.gf.commonDir, o.gf.movedFrom)
			if stale, ok := c.missing[from]; ok {
				delete(c.missing, from)
				emit(movedWorktree(stale, o.dir))
				continue
			}
		}
		emit(orphanWorktree(o.dir, o.gf.commonDir))
	}
	for _, key := range slices.Sorted(maps.Keys(c.missing)) {
		emit(c.missing[key])
	}
	for _, key := range slices.Sorted(maps.Keys(c.candidates)) {
		if c.listed[key] {
			continue
		}
		cand := c.candidates[key]
		repo, ok := c.repos[realPath(cand.gf.commonDir)]
		if !ok {
			repo = lopper.Repo{Path: repoPath(cand.gf.commonDir)}
		}
		why := "its repository does not list it"
		if err, ok := c.listErrs[realPath(cand.gf.commonDir)]; ok {
			why = "could not list its worktrees: " + err
		}
		if cand.gf.damage != "" {
			why = cand.gf.damage
		}
		emit(unconfirmedWorktree(cand.dir, repo, cand.gf.admin, why))
	}
}

// present reports whether a listed worktree is still on disk, and marks it
// unconfirmed when git can no longer use its admin directory. git never
// calls a locked worktree prunable, so present checks the .git file as
// backLink does, since someone may have recreated the directory.
func present(wt *lopper.Worktree) bool {
	dotGit := filepath.Join(wt.Path, ".git")
	if wt.State == lopper.StateGone || isGone(dotGit) {
		return false
	}
	if gf, ok := readGitFile(dotGit); ok && gf.damage != "" {
		wt.State, wt.Reason = lopper.StateUnconfirmed, gf.damage
	}
	return true
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func recordKey(gitDir, path string) string {
	return realPath(gitDir) + "\x00" + realPath(path)
}

func isGone(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}
