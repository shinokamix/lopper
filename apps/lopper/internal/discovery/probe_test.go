package discovery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/shinokamix/lopper/apps/lopper/internal/gitx"
	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
	"github.com/shinokamix/lopper/apps/lopper/internal/testgit"
)

func requireGit(t *testing.T) {
	t.Helper()
	if err := gitx.Check(t.Context()); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	testgit.Configure(t)
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitx.Exec{}.Run(t.Context(), dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return out
}

func realRepo(t *testing.T, dir string) string {
	t.Helper()
	mkdir(t, filepath.Dir(dir))
	runGit(t, filepath.Dir(dir), "init", "-q", "-b", "main", dir)
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	return dir
}

func bareRepo(t *testing.T, dir string) string {
	t.Helper()
	tmp := realRepo(t, filepath.Join(t.TempDir(), "origin"))
	mkdir(t, filepath.Dir(dir))
	if err := os.Rename(filepath.Join(tmp, ".git"), dir); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "config", "--bool", "core.bare", "true")
	return dir
}

func submoduleRepo(t *testing.T, super, name string) (checkout, gitDir string) {
	t.Helper()
	gitDir = filepath.Join(super, ".git", "modules", name)
	checkout = filepath.Join(super, name)
	mkdir(t, filepath.Dir(gitDir))
	runGit(t, super, "init", "-q", "-b", "main", "--separate-git-dir", gitDir, checkout)
	runGit(t, checkout, "commit", "-q", "--allow-empty", "-m", "init")
	return checkout, gitDir
}

func addWorktree(t *testing.T, repo, wt, branch string) string {
	t.Helper()
	mkdir(t, filepath.Dir(wt))
	runGit(t, repo, "worktree", "add", "-q", "-b", branch, wt)
	return wt
}

func scannedAt(t *testing.T, git gitx.Runner, root, path string) lopper.Worktree {
	t.Helper()
	var result lopper.Worktree
	want := realPath(path)
	err := Scan(t.Context(), git, Options{Roots: []string{root}, Listers: 1}, func(wt lopper.Worktree) {
		if realPath(wt.Path) == want {
			result = wt
		}
	})
	if err != nil || result.Path == "" {
		t.Fatalf("scan for %s: %+v, %v", path, result, err)
	}
	return result
}

func TestProbeDoesNotScanForeignOrNestedRepos(t *testing.T) {
	root := t.TempDir()
	repo, wt := filepath.Join(root, "owner"), filepath.Join(root, "wt")
	linkWorktree(t, repo, wt)
	nested, foreign := filepath.Join(wt, "nested"), filepath.Join(root, "foreign")
	linkWorktree(t, nested, filepath.Join(root, "nested-wt"))
	linkWorktree(t, foreign, filepath.Join(root, "foreign-wt"))
	symlink(t, foreign, filepath.Join(wt, "link"))
	git := &fakeGit{lists: map[string][]string{repo: {wt}}}
	got, err := Probe(t.Context(), git, wt)
	if err != nil || got.State != lopper.StateTracked {
		t.Fatalf("Probe = %+v, %v", got, err)
	}
	if !slices.Equal(git.calls, []string{repo}) {
		t.Fatalf("expected only owner, listed %v", git.calls)
	}
}

func linkedPair(t *testing.T) (root, repo, wt string) {
	t.Helper()
	root = t.TempDir()
	repo = realRepo(t, filepath.Join(root, "repo"))
	return root, repo, addWorktree(t, repo, filepath.Join(root, "wt"), "work")
}

func TestProbeMatchesScanAcrossRealGitLayouts(t *testing.T) {
	requireGit(t)

	assertMatches := func(t *testing.T, git gitx.Runner, root, target string, wantState lopper.State) lopper.Worktree {
		t.Helper()
		fromScan := scannedAt(t, git, root, target)
		fromProbe, err := Probe(t.Context(), git, target)
		if err != nil {
			t.Fatalf("Probe(%s): %v", target, err)
		}
		gotScan, gotProbe := fromScan, fromProbe
		if realPath(gotScan.Repo.Path) != realPath(gotProbe.Repo.Path) {
			t.Errorf("Repo.Path mismatch:\n  Scan:  %s\n  Probe: %s", gotScan.Repo.Path, gotProbe.Repo.Path)
		}
		gotProbe.Repo.Path = gotScan.Repo.Path
		if gotScan != gotProbe {
			t.Errorf("Worktree mismatch:\n  Scan:  %+v\n  Probe: %+v", fromScan, fromProbe)
		}
		if fromProbe.State != wantState {
			t.Errorf("State = %v, want %v (wt=%+v)", fromProbe.State, wantState, fromProbe)
		}
		return fromProbe
	}

	t.Run("tracked", func(t *testing.T) {
		dir, repo, wt := linkedPair(t)
		locked := addWorktree(t, repo, filepath.Join(dir, "locked"), "pinned")
		runGit(t, repo, "worktree", "lock", locked)

		assertMatches(t, gitx.Exec{}, dir, wt, lopper.StateTracked)
		got := assertMatches(t, gitx.Exec{}, dir, locked, lopper.StateTracked)
		if !got.Locked {
			t.Error("expected locked worktree")
		}
	})

	t.Run("bare", func(t *testing.T) {
		dir := t.TempDir()
		bare := bareRepo(t, filepath.Join(dir, "repo.git"))
		wt := addWorktree(t, bare, filepath.Join(dir, "wt"), "work")

		got := assertMatches(t, gitx.Exec{}, dir, wt, lopper.StateTracked)
		if realPath(got.Repo.Path) != realPath(bare) {
			t.Errorf("Repo.Path = %s, want %s", got.Repo.Path, bare)
		}
	})

	t.Run("moved", func(t *testing.T) {
		dir := t.TempDir()
		repo := realRepo(t, filepath.Join(dir, "repo"))
		old := addWorktree(t, repo, filepath.Join(dir, "old"), "work")
		moved := filepath.Join(dir, "moved")
		if err := os.Rename(old, moved); err != nil {
			t.Fatal(err)
		}

		got := assertMatches(t, gitx.Exec{}, dir, moved, lopper.StateMoved)
		if realPath(got.MovedFrom) != realPath(old) {
			t.Errorf("MovedFrom = %s, want %s", got.MovedFrom, old)
		}
		runGit(t, moved, "worktree", "repair")
		assertMatches(t, gitx.Exec{}, dir, moved, lopper.StateTracked)
	})

	t.Run("nested", func(t *testing.T) {
		dir := t.TempDir()
		repoA := realRepo(t, filepath.Join(dir, "repo-a"))
		repoB := realRepo(t, filepath.Join(dir, "repo-b"))
		outer := addWorktree(t, repoA, filepath.Join(dir, "outer"), "outer-branch")
		inner := addWorktree(t, repoB, filepath.Join(outer, "sub", "inner"), "inner-branch")

		assertMatches(t, gitx.Exec{}, dir, outer, lopper.StateTracked)
		assertMatches(t, gitx.Exec{}, dir, inner, lopper.StateTracked)
	})

	t.Run("submodule_worktree", func(t *testing.T) {
		dir := t.TempDir()
		super := realRepo(t, filepath.Join(dir, "super"))
		_, subGit := submoduleRepo(t, super, "sub")
		wt := addWorktree(t, subGit, filepath.Join(dir, "sub-wt"), "sub-branch")

		assertMatches(t, gitx.Exec{}, dir, wt, lopper.StateTracked)
	})

	t.Run("separate_git_dir_worktree", func(t *testing.T) {
		dir := t.TempDir()
		sepGit := filepath.Join(dir, "sep.git")
		checkout := filepath.Join(dir, "checkout")
		runGit(t, dir, "init", "-q", "-b", "main", "--separate-git-dir", sepGit, checkout)
		runGit(t, checkout, "commit", "-q", "--allow-empty", "-m", "init")
		wt := addWorktree(t, checkout, filepath.Join(dir, "sep-wt"), "work")

		assertMatches(t, gitx.Exec{}, dir, wt, lopper.StateTracked)
	})

	for _, tc := range []struct {
		name    string
		missing string
		state   lopper.State
	}{
		{"orphaned_repo_gone", ".", lopper.StateOrphaned},
		{"orphaned_admin_gone", ".git/worktrees/wt", lopper.StateOrphaned},
		{"unconfirmed_damaged", ".git/worktrees/wt/commondir", lopper.StateUnconfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, repo, wt := linkedPair(t)
			if err := os.RemoveAll(filepath.Join(repo, tc.missing)); err != nil {
				t.Fatal(err)
			}
			assertMatches(t, gitx.Exec{}, dir, wt, tc.state)
		})
	}

	t.Run("unconfirmed_list_error", func(t *testing.T) {
		dir := t.TempDir()
		repo := filepath.Join(dir, "repo")
		wt := filepath.Join(dir, "wt")
		linkWorktree(t, repo, wt)
		git := &fakeGit{fail: map[string]error{repo: errors.New("fatal: corrupt config\nhint: fix it")}}

		assertMatches(t, git, dir, wt, lopper.StateUnconfirmed)
	})
}

func TestProbeRejectsNonLinkedPaths(t *testing.T) {
	requireGit(t)
	dir, repo, wt := linkedPair(t)

	plain := filepath.Join(dir, "plain")
	mkdir(t, plain)

	file := filepath.Join(dir, "file.txt")
	write(t, file, "hello\n")

	bare := bareRepo(t, filepath.Join(dir, "bare.git"))
	subCheckout, _ := submoduleRepo(t, repo, "sub")

	sepGit := filepath.Join(dir, "sep.git")
	sepCheckout := filepath.Join(dir, "sep")
	runGit(t, dir, "init", "-q", "-b", "main", "--separate-git-dir", sepGit, sepCheckout)
	runGit(t, sepCheckout, "commit", "-q", "--allow-empty", "-m", "init")

	symlinkedGit := filepath.Join(dir, "symlinked-git")
	mkdir(t, symlinkedGit)
	symlink(t, filepath.Join(wt, ".git"), filepath.Join(symlinkedGit, ".git"))

	cases := map[string]string{
		"main_worktree":    repo,
		"plain_dir":        plain,
		"regular_file":     file,
		"missing":          filepath.Join(dir, "missing"),
		"empty":            "",
		"bare_repo":        bare,
		"submodule":        subCheckout,
		"separate_git_dir": sepCheckout,
		"symlinked_dotgit": symlinkedGit,
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := Probe(t.Context(), gitx.Exec{}, path); !errors.Is(err, ErrNotFound) {
				t.Errorf("Probe(%q) = (%+v, %v), want ErrNotFound", path, got, err)
			}
		})
	}
}

func TestLookupGone(t *testing.T) {
	requireGit(t)

	t.Run("unlocked_and_locked", func(t *testing.T) {
		for _, locked := range []bool{false, true} {
			_, repo, wt := linkedPair(t)
			if locked {
				runGit(t, repo, "worktree", "lock", wt)
			}
			if err := os.RemoveAll(wt); err != nil {
				t.Fatal(err)
			}

			fromScan := scannedAt(t, gitx.Exec{}, repo, wt)
			fromLookup, err := LookupGone(t.Context(), gitx.Exec{}, repo, wt)
			if err != nil {
				t.Fatalf("locked=%t LookupGone: %v", locked, err)
			}
			if fromScan != fromLookup || fromLookup.State != lopper.StateGone {
				t.Fatalf("locked=%t mismatch:\n  Scan:   %+v\n  Lookup: %+v", locked, fromScan, fromLookup)
			}
			mkdir(t, wt)
			if _, err := LookupGone(t.Context(), gitx.Exec{}, repo, wt); !errors.Is(err, ErrNotFound) {
				t.Fatalf("locked=%t recreated directory = %v, want ErrNotFound", locked, err)
			}
		}
	})

	t.Run("present_pruned_main_empty_and_cancelled", func(t *testing.T) {
		_, repo, wt := linkedPair(t)

		if _, err := LookupGone(t.Context(), gitx.Exec{}, repo, wt); !errors.Is(err, ErrNotFound) {
			t.Errorf("LookupGone on present worktree = %v, want ErrNotFound", err)
		}
		if _, err := LookupGone(t.Context(), gitx.Exec{}, repo, repo); !errors.Is(err, ErrNotFound) {
			t.Errorf("LookupGone on main worktree = %v, want ErrNotFound", err)
		}
		if _, err := LookupGone(t.Context(), gitx.Exec{}, "", wt); !errors.Is(err, ErrNotFound) {
			t.Errorf("LookupGone with empty repo = %v, want ErrNotFound", err)
		}
		if _, err := LookupGone(t.Context(), gitx.Exec{}, repo, ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("LookupGone with empty path = %v, want ErrNotFound", err)
		}
		if err := os.RemoveAll(wt); err != nil {
			t.Fatal(err)
		}
		runGit(t, repo, "worktree", "prune")
		if _, err := LookupGone(t.Context(), gitx.Exec{}, repo, wt); !errors.Is(err, ErrNotFound) {
			t.Errorf("LookupGone after prune = %v, want ErrNotFound", err)
		}
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := LookupGone(cancelled, gitx.Exec{}, repo, wt); !errors.Is(err, context.Canceled) {
			t.Errorf("LookupGone with cancelled ctx = %v, want context.Canceled", err)
		}
	})

	t.Run("list_error_propagated", func(t *testing.T) {
		dir := t.TempDir()
		repo := filepath.Join(dir, "repo")
		wt := filepath.Join(dir, "wt")
		linkWorktree(t, repo, wt)
		wantErr := errors.New("fatal: broken repo")
		git := &fakeGit{fail: map[string]error{repo: wantErr}}

		if _, err := LookupGone(t.Context(), git, repo, wt); !errors.Is(err, wantErr) {
			t.Errorf("LookupGone = %v, want %v", err, wantErr)
		}
	})
}
