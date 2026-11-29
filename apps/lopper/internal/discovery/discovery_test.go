package discovery

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
)

type fakeGit struct {
	mu    sync.Mutex
	lists map[string][]string
	fail  map[string]error
	calls []string
	hold  func(dir string)
}

func (f *fakeGit) RunRaw(ctx context.Context, dir, _ string, args ...string) (string, error) {
	return f.Run(ctx, dir, args...)
}

func (f *fakeGit) Run(_ context.Context, dir string, args ...string) (string, error) {
	if f.hold != nil {
		f.hold(dir)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(args) > 0 && args[0] == "--work-tree="+dir {
		args = args[1:]
	}
	if len(args) < 2 || args[0] != "worktree" || args[1] != "list" {
		return "", errors.New("unsupported")
	}
	f.calls = append(f.calls, dir)
	if err := byRealPath(f.fail, dir); err != nil {
		return "", err
	}
	sep := "\n"
	if slices.Contains(args, "-z") {
		sep = "\x00"
	}
	var b strings.Builder
	for _, path := range append([]string{dir}, byRealPath(f.lists, dir)...) {
		b.WriteString("worktree " + path + sep + "HEAD 1" + sep + "branch refs/heads/" + filepath.Base(path) + sep + sep)
	}
	return b.String(), nil
}

func byRealPath[V any](m map[string]V, dir string) V {
	for path, v := range m {
		if realPath(path) == realPath(dir) {
			return v
		}
	}
	var zero V
	return zero
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// linkWorktree lays out what `git worktree add` leaves on disk.
func linkWorktree(t *testing.T, main, wt string) {
	t.Helper()
	gitDir(t, filepath.Join(main, ".git"))
	admin := filepath.Join(main, ".git", "worktrees", filepath.Base(wt))
	write(t, filepath.Join(admin, "HEAD"), "ref: refs/heads/"+filepath.Base(wt)+"\n")
	write(t, filepath.Join(admin, "commondir"), "../..\n")
	write(t, filepath.Join(admin, "gitdir"), filepath.Join(wt, ".git")+"\n")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+admin+"\n")
}

// gitDir makes dir a repository as far as git's is_git_directory is concerned.
func gitDir(t *testing.T, dir string) {
	t.Helper()
	write(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/main\n")
	mkdir(t, filepath.Join(dir, "objects"))
	mkdir(t, filepath.Join(dir, "refs"))
}

func scan(t *testing.T, git *fakeGit, opts Options) []lopper.Worktree {
	t.Helper()
	plain := opts
	plain.Sizes = nil
	want := scanOnce(t, &fakeGit{lists: git.lists, fail: git.fail}, plain)
	if opts.Sizes == nil {
		opts.Sizes = NewSizes()
	}
	found := scanOnce(t, git, opts)
	if !reflect.DeepEqual(normalized(found), normalized(want)) {
		t.Errorf("measuring, Scan found %v, without measuring %v", found, want)
	}
	return found
}

func normalized(wts []lopper.Worktree) []lopper.Worktree {
	sorted := slices.SortedFunc(slices.Values(wts), func(a, b lopper.Worktree) int { return strings.Compare(a.Path, b.Path) })
	for i := range sorted {
		sorted[i].Repo.Path = realPath(sorted[i].Repo.Path)
	}
	return sorted
}

func scanOnce(t *testing.T, git *fakeGit, opts Options) []lopper.Worktree {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var (
		mu    sync.Mutex
		found []lopper.Worktree
	)
	err := Scan(ctx, git, opts, func(wt lopper.Worktree) {
		mu.Lock()
		defer mu.Unlock()
		found = append(found, wt)
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	return found
}

func TestScanSpawnsGitOnlyForReposWithWorktrees(t *testing.T) {
	root := t.TempDir()
	mkdir(t, filepath.Join(root, "plain", ".git"))
	mkdir(t, filepath.Join(root, "emptied", ".git", "worktrees"))
	multi := filepath.Join(root, "multi")
	linkWorktree(t, multi, filepath.Join(root, "multi-wt"))

	git := &fakeGit{lists: map[string][]string{multi: {filepath.Join(root, "multi-wt")}}}
	found := scan(t, git, Options{Roots: []string{root}})

	if !slices.Equal(git.calls, []string{multi}) {
		t.Errorf("git worktree list ran in %v, want only %s", git.calls, multi)
	}
	if len(found) != 1 || found[0].Path != filepath.Join(root, "multi-wt") || found[0].Repo.Path != multi {
		t.Errorf("found %+v, want multi-wt of %s", found, multi)
	}
}

func TestScanFollowsLinkedWorktreeToMainRepo(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "main")
	elsewhere := filepath.Join(dir, "elsewhere")
	wt := filepath.Join(elsewhere, "wt")
	linkWorktree(t, main, wt)
	write(t, filepath.Join(main, ".git", "modules", "sub", "HEAD"), "ref: refs/heads/main\n")
	mkdir(t, filepath.Join(main, ".git", "modules", "sub", "objects"))
	mkdir(t, filepath.Join(main, ".git", "modules", "sub", "refs"))
	write(t, filepath.Join(elsewhere, "sub", ".git"), "gitdir: ../../main/.git/modules/sub\n")

	for _, roots := range [][]string{{elsewhere}, {dir}, {elsewhere, main}} {
		git := &fakeGit{lists: map[string][]string{main: {wt}}}
		found := scan(t, git, Options{Roots: roots})
		if !slices.Equal(git.calls, []string{main}) {
			t.Errorf("roots %v: git worktree list ran in %v, want once in %s", roots, git.calls, main)
		}
		if len(found) != 1 || found[0].Path != wt {
			t.Errorf("roots %v: found %+v, want %s", roots, found, wt)
		}
	}
}

func TestScanReportsOrphanedWorktrees(t *testing.T) {
	dir := t.TempDir()
	gone := filepath.Join(dir, "gone")
	orphan := filepath.Join(dir, "agent", "orphan")
	write(t, filepath.Join(orphan, ".git"), "gitdir: "+filepath.Join(gone, ".git", "worktrees", "orphan")+"\n")
	write(t, filepath.Join(dir, "HEAD"), "")
	write(t, filepath.Join(dir, "agent", "sub", ".git"), "gitdir: "+filepath.Join(gone, ".git", "modules", "sub")+"\n")
	moved := filepath.Join(dir, "moved")
	mkdir(t, filepath.Join(moved, ".git", "worktrees", "wt"))
	wt := filepath.Join(dir, "agent", "wt")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+filepath.Join(dir, "old", ".git", "worktrees", "wt")+"\n")

	git := &fakeGit{lists: map[string][]string{moved: {wt}}}
	found := scan(t, git, Options{Roots: []string{dir, filepath.Join(dir, "agent")}})

	want := map[string]lopper.Worktree{
		orphan: {ID: lopper.ID(orphan), Path: orphan, Repo: lopper.Repo{Path: gone}, State: lopper.StateOrphaned},
		wt:     {ID: lopper.ID(wt), Path: wt, Repo: lopper.Repo{Path: moved}, Branch: "wt", Head: "1"},
	}
	if len(found) != len(want) {
		t.Fatalf("found %+v, want %d worktrees", found, len(want))
	}
	for _, got := range found {
		if got != want[got.Path] {
			t.Errorf("found %+v, want %+v", got, want[got.Path])
		}
	}
}

func TestScanWalksEveryDirectory(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "Library", "Caches", "repo")
	dep := filepath.Join(root, "code", "node_modules", "dep")
	linkWorktree(t, lib, lib+"-wt")
	linkWorktree(t, dep, dep+"-wt")

	git := &fakeGit{}
	scan(t, git, Options{Roots: []string{root}})
	if got, want := slices.Sorted(slices.Values(git.calls)), []string{lib, dep}; !slices.Equal(got, want) {
		t.Errorf("git worktree list ran in %v, want %v", got, want)
	}
}

func TestScanKeepsWorktreesGitCannotList(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(root, "wt")
	linkWorktree(t, repo, wt)
	write(t, filepath.Join(repo, ".git", "worktrees", "wt", "HEAD"), "ref: refs/heads/feature\n")

	git := &fakeGit{fail: map[string]error{repo: errors.New("git worktree list: exit status 128: fatal: bad config line 1\nhint: more")}}
	found := scan(t, git, Options{Roots: []string{root}})

	want := lopper.Worktree{
		ID: lopper.ID(wt), Path: wt, Repo: lopper.Repo{Path: repo}, Branch: "feature",
		State: lopper.StateUnconfirmed, Reason: "could not list its worktrees: git worktree list: exit status 128: fatal: bad config line 1",
	}
	if len(found) != 1 || found[0] != want {
		t.Errorf("found %+v, want %+v", found, want)
	}
}

// The repository of a nested submodule lives in the modules directory of
// its parent submodule's repository.
func TestScanFindsNestedSubmoduleRepos(t *testing.T) {
	root := t.TempDir()
	superGit := filepath.Join(root, "super", ".git")
	gitDir(t, superGit)
	outer := filepath.Join(superGit, "modules", "vendor", "outer")
	gitDir(t, outer)
	inner := filepath.Join(outer, "modules", "inner")
	gitDir(t, inner)
	wt := filepath.Join(t.TempDir(), "wt")
	mkdir(t, filepath.Join(inner, "worktrees", "wt"))

	git := &fakeGit{lists: map[string][]string{inner: {wt}}}
	found := scan(t, git, Options{Roots: []string{filepath.Join(root, "super")}})
	if len(found) != 1 || found[0].Path != wt || found[0].Repo.Path != inner {
		t.Errorf("found %+v, want %s of %s", found, wt, inner)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	mkdir(t, filepath.Dir(link))
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err) // a privilege on Windows
	}
}

func TestScanFollowsSymlinkedDirectories(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	repo := filepath.Join(outside, "repo")
	linkWorktree(t, repo, filepath.Join(outside, "repo-wt"))
	symlink(t, outside, filepath.Join(root, "code"))
	target := filepath.Join(root, "deep", "er", "real")
	orphan := filepath.Join(target, "orphan")
	write(t, filepath.Join(orphan, ".git"), "gitdir: "+filepath.Join(outside, "gone", ".git", "worktrees", "orphan")+"\n")
	symlink(t, target, filepath.Join(root, "alias"))
	symlink(t, root, filepath.Join(root, "deep", "up"))
	symlink(t, root, filepath.Join(target, "up"))

	git := &fakeGit{lists: map[string][]string{
		filepath.Join(root, "code", "repo"): {filepath.Join(outside, "repo-wt")},
	}}
	found := scan(t, git, Options{Roots: []string{root}})
	if len(git.calls) != 1 || realPath(git.calls[0]) != realPath(repo) {
		t.Errorf("git worktree list ran in %v, want once in %s", git.calls, repo)
	}
	var orphans []string
	for _, wt := range found {
		if wt.State == lopper.StateOrphaned {
			orphans = append(orphans, wt.Path)
		}
	}
	if len(found) != 2 || !slices.Equal(orphans, []string{orphan}) {
		t.Errorf("found %+v, want repo-wt and orphan %s", found, orphan)
	}
}

func TestScanRootErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	write(t, file, "")

	for root, want := range map[string]string{
		filepath.Join(dir, "missing"): "no such directory",
		file:                          "not a directory",
	} {
		err := Scan(t.Context(), &fakeGit{}, Options{Roots: []string{root}}, func(lopper.Worktree) {})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Scan(%s) = %v, want error containing %q", root, err, want)
		}
	}
}

func TestScanListsKnownRepositoriesFirst(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "deep", "er")
	near := filepath.Join(deep, "near")
	nearWT := filepath.Join(deep, "near-wt")
	linkWorktree(t, near, nearWT)
	far := filepath.Join(t.TempDir(), "far")
	farWT := filepath.Join(deep, "far-wt")
	linkWorktree(t, far, farWT)
	lists := map[string][]string{near: {nearWT}, far: {farWT}}

	var met []string
	scan(t, &fakeGit{lists: lists}, Options{Roots: []string{root}, Met: func(places []string) { met = places }})
	want := []string{filepath.Join(farWT, ".git"), filepath.Join(near, ".git")}
	slices.Sort(want)
	if !slices.Equal(met, want) {
		t.Fatalf("met %v, want %v", met, want)
	}

	for i := range 8 {
		fresh := filepath.Join(root, "new"+strconv.Itoa(i))
		linkWorktree(t, fresh, fresh+"-wt")
		lists[fresh] = []string{fresh + "-wt"}
	}
	git := &fakeGit{lists: lists}
	scan(t, git, Options{Roots: []string{root}, Listers: 1, Known: met})
	if first := git.calls[:2]; !slices.Contains(first, far) || !slices.Contains(first, near) {
		t.Errorf("git worktree list ran in %v, want %s and %s first", git.calls, far, near)
	}
}

func TestScanKnownDoesNotChangeWhatIsFound(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(root, "wt")
	linkWorktree(t, repo, wt)
	outside := t.TempDir()
	foreign := filepath.Join(outside, "foreign")
	linkWorktree(t, foreign, filepath.Join(outside, "foreign-wt"))
	mkdir(t, filepath.Join(root, "was-bare"))
	lists := map[string][]string{repo: {wt}, foreign: {filepath.Join(outside, "foreign-wt")}}

	git := &fakeGit{lists: lists}
	known := []string{
		filepath.Join(foreign, ".git"),
		filepath.Join(root, "removed", ".git"),
		filepath.Join(root, "was-bare"),
	}
	found := scan(t, git, Options{Roots: []string{root}, Known: known})

	if !slices.Equal(git.calls, []string{repo}) {
		t.Errorf("git worktree list ran in %v, want only %s", git.calls, repo)
	}
	if len(found) != 1 || found[0].Path != wt {
		t.Errorf("found %+v, want only %s", found, wt)
	}
}

func TestScanCancelledReportsNothingMet(t *testing.T) {
	root := t.TempDir()
	linkWorktree(t, filepath.Join(root, "repo"), filepath.Join(root, "wt"))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	called := false
	err := Scan(ctx, &fakeGit{}, Options{Roots: []string{root}, Met: func([]string) { called = true }}, func(lopper.Worktree) {})
	if err == nil || called {
		t.Errorf("Scan = %v, Met called: %v; want the cancellation and no call", err, called)
	}
}

func TestScanFindsWorktreesInsideMeasuredOnes(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(root, "wt")
	linkWorktree(t, repo, wt)
	gone := filepath.Join(outside, "gone", ".git", "worktrees")
	nested := filepath.Join(wt, ".tmp", "nested")
	write(t, filepath.Join(nested, ".git"), "gitdir: "+filepath.Join(gone, "nested")+"\n")
	behind := filepath.Join(outside, "behind")
	write(t, filepath.Join(behind, ".git"), "gitdir: "+filepath.Join(gone, "behind")+"\n")
	write(t, filepath.Join(wt, "a.bin"), strings.Repeat("a", 100))
	write(t, filepath.Join(nested, "b.bin"), strings.Repeat("b", 10))
	symlink(t, outside, filepath.Join(wt, "link"))

	sizes := NewSizes()
	found := scan(t, &fakeGit{lists: map[string][]string{repo: {wt}}}, Options{Roots: []string{root}, Sizes: sizes})
	nestedSize := 10 + fileLen(t, filepath.Join(nested, ".git"))
	for path, want := range map[string]int64{
		wt:     100 + fileLen(t, filepath.Join(wt, ".git")) + nestedSize,
		nested: nestedSize,
		behind: fileLen(t, filepath.Join(behind, ".git")),
	} {
		if got, err := sizes.Wait(t.Context(), path); err != nil || got != want {
			t.Errorf("size of %s: %d, %v, want %d", path, got, err, want)
		}
	}
	var got []string
	for _, w := range found {
		got = append(got, realPath(w.Path))
	}
	want := []string{realPath(wt), realPath(nested), realPath(behind)}
	if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("found %v, want %v", got, want)
	}
}

func fileLen(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func TestScanFailsOnUnreadableRootWithGitFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a directory its owner cannot read")
	}
	root := t.TempDir()
	write(t, filepath.Join(root, ".git"), "gitdir: "+filepath.Join(t.TempDir(), "gone")+"\n")
	if err := os.Chmod(root, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })

	for _, sizes := range []*Sizes{nil, NewSizes()} {
		err := Scan(t.Context(), &fakeGit{}, Options{Roots: []string{root}, Sizes: sizes}, func(lopper.Worktree) {})
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("measuring %v: Scan returned %v, want a permission error", sizes != nil, err)
		}
	}
}

func TestScanSizesAWorktreeWhoseSubdirectoryIsAnEarlierRoot(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(root, "wt")
	linkWorktree(t, repo, wt)
	write(t, filepath.Join(wt, "a.bin"), strings.Repeat("a", 100))
	write(t, filepath.Join(wt, "sub", "b.bin"), strings.Repeat("b", 500))

	sizes := NewSizes()
	scan(t, &fakeGit{lists: map[string][]string{repo: {wt}}}, Options{Roots: []string{filepath.Join(wt, "sub"), root}, Sizes: sizes})
	want := 600 + fileLen(t, filepath.Join(wt, ".git"))
	if got, err := sizes.Wait(t.Context(), wt); err != nil || got != want {
		t.Errorf("size of %s: %d, %v, want %d", wt, got, err, want)
	}
}

func TestScanMeasuresWorktreesOutsideItsRoots(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(outside, "wt")
	missing := filepath.Join(outside, "missing")
	linkWorktree(t, repo, wt)
	write(t, filepath.Join(wt, "a.bin"), strings.Repeat("a", 100))
	write(t, filepath.Join(wt, "sub", "b.bin"), strings.Repeat("b", 20))

	sizes := NewSizes()
	scan(t, &fakeGit{lists: map[string][]string{repo: {wt, missing}}}, Options{Roots: []string{root}, Sizes: sizes})
	want := 120 + fileLen(t, filepath.Join(wt, ".git"))
	if got, err := sizes.Wait(t.Context(), wt); err != nil || got != want {
		t.Errorf("size of %s: %d, %v, want %d", wt, got, err, want)
	}
	if got, err := sizes.Wait(t.Context(), missing); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("size of %s: %d, %v, want a not-exist error", missing, got, err)
	}
}

func TestScanMeasuresWhatItCanRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a directory its owner cannot read")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	readable := filepath.Join(root, "readable")
	unreadable := filepath.Join(root, "unreadable")
	linkWorktree(t, repo, readable)
	linkWorktree(t, repo, unreadable)
	write(t, filepath.Join(readable, "a.bin"), strings.Repeat("a", 100))
	write(t, filepath.Join(readable, "blocked", "hidden.bin"), strings.Repeat("h", 1000))
	for _, dir := range []string{filepath.Join(readable, "blocked"), unreadable} {
		if err := os.Chmod(dir, 0o111); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}

	sizes := NewSizes()
	scan(t, &fakeGit{lists: map[string][]string{repo: {readable, unreadable}}}, Options{Roots: []string{root}, Sizes: sizes})
	want := 100 + fileLen(t, filepath.Join(readable, ".git"))
	if got, err := sizes.Wait(t.Context(), readable); err != nil || got != want {
		t.Errorf("size of %s: %d, %v, want %d without the unreadable directory", readable, got, err, want)
	}
	if got, err := sizes.Wait(t.Context(), unreadable); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("size of %s: %d, %v, want a permission error", unreadable, got, err)
	}
}

func TestScanMeasuresAWorktreeBeforeItEnds(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	other := filepath.Join(root, "other")
	wt := filepath.Join(root, "wt")
	linkWorktree(t, repo, wt)
	linkWorktree(t, other, filepath.Join(root, "other-wt"))

	sizes := NewSizes()
	var measured sync.Once
	waited := errors.New("other was never listed")
	git := &fakeGit{lists: map[string][]string{repo: {wt}}, hold: func(dir string) {
		if realPath(dir) == realPath(other) {
			measured.Do(func() {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				_, waited = sizes.Wait(ctx, wt)
			})
		}
	}}
	scan(t, git, Options{Roots: []string{root}, Sizes: sizes})
	if waited != nil {
		t.Errorf("size of %s while the scan still lists %s: %v, want it measured by the walk", wt, other, waited)
	}
}

func TestScanMeasuresOutsideWorktreeWhenLaterRootFails(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(outside, "wt")
	linkWorktree(t, repo, wt)
	write(t, filepath.Join(wt, "a.bin"), strings.Repeat("a", 100))

	sizes := NewSizes()
	missing := filepath.Join(t.TempDir(), "missing")
	err := Scan(t.Context(), &fakeGit{lists: map[string][]string{repo: {wt}}}, Options{Roots: []string{root, missing}, Sizes: sizes}, func(lopper.Worktree) {})
	if err == nil {
		t.Fatal("Scan returned nil, want error for missing second root")
	}
	want := 100 + fileLen(t, filepath.Join(wt, ".git"))
	if got, serr := sizes.Wait(t.Context(), wt); serr != nil || got != want {
		t.Errorf("size of %s: %d, %v, want %d", wt, got, serr, want)
	}
}

func TestScanReportsCancellationAfterWalk(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(outside, "wt")
	linkWorktree(t, repo, wt)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := Scan(ctx, &fakeGit{lists: map[string][]string{repo: {wt}}}, Options{
		Roots: []string{root},
		Sizes: NewSizes(),
		Met:   func([]string) { cancel() },
	}, func(lopper.Worktree) {})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Scan = %v, want context.Canceled", err)
	}
}

func TestScanDoesNotSizeSubmoduleOrSeparateGitDir(t *testing.T) {
	root := t.TempDir()
	super := filepath.Join(root, "super")
	subGit := filepath.Join(super, ".git", "modules", "sub")
	gitDir(t, filepath.Join(super, ".git"))
	gitDir(t, subGit)
	sub := filepath.Join(super, "sub")
	write(t, filepath.Join(sub, ".git"), "gitdir: ../.git/modules/sub\n")
	write(t, filepath.Join(sub, "a.bin"), strings.Repeat("a", 50))

	sepGit := filepath.Join(t.TempDir(), "sep.git")
	gitDir(t, sepGit)
	sep := filepath.Join(root, "sep")
	write(t, filepath.Join(sep, ".git"), "gitdir: "+sepGit+"\n")
	write(t, filepath.Join(sep, "b.bin"), strings.Repeat("b", 50))

	sizes := NewSizes()
	scan(t, &fakeGit{}, Options{Roots: []string{root}, Sizes: sizes})
	for _, dir := range []string{sub, sep} {
		if got, err := sizes.Wait(t.Context(), dir); !errors.Is(err, errNotMeasured) {
			t.Errorf("size of %s: %d, %v, want unmeasured", dir, got, err)
		}
	}
}
