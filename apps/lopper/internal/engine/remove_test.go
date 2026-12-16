package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shinokamix/lopper/apps/lopper/internal/gitx"
	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
	"github.com/shinokamix/lopper/apps/lopper/internal/testgit"
)

func gitRepo(t *testing.T) (repo, wt string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	testgit.Configure(t)
	repo, wt = filepath.Join(dir, "repo"), filepath.Join(dir, "wt")
	git(t, dir, "init", "-q", repo)
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	git(t, repo, "worktree", "add", "-q", "-b", "work", wt)
	return repo, wt
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitx.Exec{}.Run(t.Context(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func scanned(t *testing.T, root string) Entry {
	t.Helper()
	results, err := New().Collect(t.Context(), Options{Roots: []string{root}, SkipSizes: true})
	if err != nil || len(results) != 1 {
		t.Fatalf("scan %s: got %d results, error = %v", root, len(results), err)
	}
	return results[0]
}

func TestRemoveForgetsGoneWorktree(t *testing.T) {
	for _, locked := range []bool{false, true} {
		repo, wt := gitRepo(t)
		if locked {
			git(t, repo, "worktree", "lock", wt)
		}
		if err := os.RemoveAll(wt); err != nil {
			t.Fatal(err)
		}

		gone := scanned(t, repo)
		if err := New().RemoveConfirmed(t.Context(), gone); err != nil {
			t.Fatalf("Remove of a gone worktree (locked=%t): %v", locked, err)
		}
		if list := git(t, repo, "worktree", "list", "--porcelain"); strings.Contains(list, "refs/heads/work") {
			t.Errorf("git still lists the worktree (locked=%t):\n%s", locked, list)
		}
	}
}

func TestRemoveConfirmedThroughRepoAlias(t *testing.T) {
	repo, path := gitRepo(t)
	alias := filepath.Join(t.TempDir(), "repo-link")
	if err := os.Symlink(repo, alias); err != nil {
		t.Skip(err)
	}
	result := scanned(t, alias)
	if err := New().RemoveConfirmed(t.Context(), result); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected worktree to be removed, got %v", err)
	}
}

func TestRemoveMovedWorktreeThroughAlias(t *testing.T) {
	repo, path := gitRepo(t)
	moved := path + "-moved"
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "dir-link")
	if err := os.Symlink(filepath.Dir(repo), alias); err != nil {
		t.Skip(err)
	}
	seen := scanned(t, alias)
	if seen.Worktree().State != lopper.StateMoved {
		t.Fatalf("expected moved worktree, got %+v", seen.Worktree())
	}
	if err := New().RemoveConfirmed(t.Context(), seen); err != nil {
		t.Fatalf("RemoveConfirmed moved worktree through alias: %v", err)
	}
	if _, err := os.Stat(moved); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected moved worktree to be removed, got %v", err)
	}
	if list := git(t, repo, "worktree", "list", "--porcelain"); strings.Contains(list, "refs/heads/work") {
		t.Errorf("git still lists the worktree:\n%s", list)
	}
}

func TestGoneWorktreeThroughAlias(t *testing.T) {
	repo, path := gitRepo(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Dir(path), alias); err != nil {
		t.Skip(err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(repo, ".git", "worktrees", "wt", "gitdir")
	if err := os.WriteFile(link, []byte(filepath.Join(alias, "wt", ".git")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gone := scanned(t, repo)
	if err := New().RemoveConfirmed(t.Context(), gone); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(link); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected git record to be removed, got %v", err)
	}
}

func TestMissingSelectionDoesNotPrune(t *testing.T) {
	repo, path := gitRepo(t)
	seen := scanned(t, path)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := New().RemoveConfirmed(t.Context(), seen); !errors.Is(err, ErrChanged) {
		t.Fatalf("disappeared worktree: %v", err)
	}
	if !strings.Contains(git(t, repo, "worktree", "list", "--porcelain"), "refs/heads/work") {
		t.Fatal("pruned a record without confirmation")
	}
}

func TestIncompleteInspectionDoesNotAuthorizeForce(t *testing.T) {
	for _, moved := range []bool{false, true} {
		repo, path := gitRepo(t)
		if moved {
			git(t, repo, "worktree", "lock", path)
			if err := os.Rename(path, path+"-moved"); err != nil {
				t.Fatal(err)
			}
			path += "-moved"
		}
		index := filepath.Join(repo, ".git", "worktrees", "wt", "index")
		if err := os.WriteFile(index, []byte("not an index"), 0o600); err != nil {
			t.Fatal(err)
		}
		seen := scanned(t, path)
		if moved && seen.Worktree().State != lopper.StateMoved {
			t.Fatalf("expected moved worktree: %+v", seen.Worktree())
		}
		err := New().RemoveConfirmed(t.Context(), seen)
		if _, ok := errors.AsType[*NotSafeError](err); !ok {
			t.Fatalf("unchanged unreadable index: %v", err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGoneSelectionNeverRemovesANewDirectory(t *testing.T) {
	for _, locked := range []bool{false, true} {
		repo, path := gitRepo(t)
		if locked {
			git(t, repo, "worktree", "lock", path)
		}
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		gone := scanned(t, repo)
		if gone.Worktree().State != lopper.StateGone {
			t.Fatalf("missing directory: %+v", gone.Worktree())
		}
		if locked {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		} else {
			git(t, repo, "worktree", "prune")
			git(t, repo, "worktree", "add", "-q", path, "work")
		}
		if err := New().RemoveConfirmed(t.Context(), gone); !errors.Is(err, ErrChanged) {
			t.Errorf("remove gone selection = %v, want ErrChanged", err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConfirmedRiskDoesNotTransferToAnotherWorktree(t *testing.T) {
	for _, differentRepo := range []bool{false, true} {
		repo, path := gitRepo(t)
		file := filepath.Join(path, "local")
		if err := os.WriteFile(file, []byte("before"), 0o600); err != nil {
			t.Fatal(err)
		}
		seen := scanned(t, path)
		git(t, repo, "worktree", "move", path, path+"-old")
		if differentRepo {
			other := repo + "-new"
			git(t, repo, "init", "-q", other)
			git(t, other, "commit", "-qm", "init", "--allow-empty")
			git(t, other, "worktree", "add", "-qb", "work", path)
		} else {
			git(t, repo, "worktree", "add", "-qb", "other", path)
		}
		if err := os.WriteFile(file, []byte("after"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := New().RemoveConfirmed(t.Context(), seen); !errors.Is(err, ErrChanged) {
			t.Errorf("remove replacement = %v, want ErrChanged", err)
		}
		if content, err := os.ReadFile(file); err != nil || string(content) != "after" {
			t.Fatalf("replacement lost: content %q, error %v", content, err)
		}
	}
}

func TestSelectionCannotGainPermission(t *testing.T) {
	repo, path := gitRepo(t)
	git(t, path, "commit", "-qm", "unmerged", "--allow-empty")
	seen := scanned(t, path)
	if err := os.WriteFile(filepath.Join(path, "new"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eng := New()
	*seen.Facts.Dirty = 1
	seen.Verdict = lopper.Verdict{Safe: true}
	for _, entry := range []Entry{{}, Pending(seen.Worktree())} {
		if err := eng.RemoveConfirmed(t.Context(), entry); !errors.Is(err, ErrChanged) {
			t.Fatalf("unchecked entry authorized removal: %v", err)
		}
	}
	if err := eng.RemoveConfirmed(t.Context(), seen); !errors.Is(err, ErrChanged) {
		t.Fatalf("new work: %v", err)
	}
	seen = scanned(t, path)
	git(t, repo, "worktree", "lock", path)
	if err := eng.RemoveConfirmed(t.Context(), seen); !errors.Is(err, ErrChanged) {
		t.Fatalf("new lock: %v", err)
	}
	if err := eng.RemoveConfirmed(t.Context(), scanned(t, path)); err != nil {
		t.Fatalf("confirmed locked and dirty: %v", err)
	}
}

func TestConfirmedSelectionRefusesLateNestedRepo(t *testing.T) {
	_, path := gitRepo(t)
	if err := os.WriteFile(filepath.Join(path, ".gitignore"), []byte(".tmp/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, path, "add", ".gitignore")
	git(t, path, "commit", "-qm", "ignore tmp")
	seen := scanned(t, path)
	nested := filepath.Join(path, ".tmp", "inner")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, path, "init", "-q", nested)
	if err := New().RemoveConfirmed(t.Context(), seen); !errors.Is(err, ErrChanged) {
		t.Fatalf("late nested repo = %v, want ErrChanged", err)
	}
	if _, err := os.Stat(filepath.Join(nested, ".git")); err != nil {
		t.Fatalf("nested repo lost: %v", err)
	}
}

type lateLock struct {
	gitx.Runner
	path string
}

func (runner lateLock) Run(ctx context.Context, dir string, args ...string) (string, error) {
	if len(args) > 1 && args[0] == "worktree" && args[1] == "remove" {
		if _, err := runner.Runner.Run(ctx, dir, "worktree", "lock", runner.path); err != nil {
			return "", err
		}
	}
	return runner.Runner.Run(ctx, dir, args...)
}

func TestConfirmedDirtyDoesNotOverrideALateLock(t *testing.T) {
	_, path := gitRepo(t)
	marker := filepath.Join(path, "local")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	seen := scanned(t, path)
	eng := Engine{git: lateLock{Runner: gitx.Exec{}, path: path}}
	if err := eng.RemoveConfirmed(t.Context(), seen); err == nil {
		t.Fatal("overrode a lock the user never saw")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
}

type lateWrite struct {
	gitx.Runner
	file string
}

func (l lateWrite) Run(ctx context.Context, dir string, args ...string) (string, error) {
	if len(args) > 1 && args[0] == "worktree" && args[1] == "remove" {
		if err := os.WriteFile(l.file, []byte("late\n"), 0o600); err != nil {
			return "", err
		}
	}
	return l.Runner.Run(ctx, dir, args...)
}

func TestRemoveLetsGitGuardLateWork(t *testing.T) {
	_, wt := gitRepo(t)
	late := filepath.Join(wt, "late.txt")

	eng := &Engine{git: lateWrite{Runner: gitx.Exec{}, file: late}}
	if err := eng.RemoveSafe(t.Context(), wt); err == nil {
		t.Error("RemoveSafe succeeded, want git to refuse the file written late")
	}
	if _, err := os.Stat(late); err != nil {
		t.Errorf("file written late is gone: %v", err)
	}
}

func TestConfirmedUnmergedStillLetsGitGuardLateWork(t *testing.T) {
	_, path := gitRepo(t)
	git(t, path, "commit", "-qm", "local", "--allow-empty")
	seen := scanned(t, path)
	late := filepath.Join(path, "late.txt")
	eng := &Engine{git: lateWrite{Runner: gitx.Exec{}, file: late}}
	if err := eng.RemoveConfirmed(t.Context(), seen); err == nil {
		t.Fatal("removed despite a late write")
	}
	if _, err := os.Stat(late); err != nil {
		t.Fatal(err)
	}
}

func mergedWorktree(t *testing.T) string {
	t.Helper()
	repo, path := gitRepo(t)
	file := filepath.Join(path, "tracked.txt")
	if err := os.WriteFile(file, []byte("committed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, path, "add", "tracked.txt")
	git(t, path, "commit", "-q", "-m", "tracked file")
	git(t, repo, "merge", "-q", "work")
	return path
}

func TestRemoveRechecksIndexFlagsAfterScan(t *testing.T) {
	path := mergedWorktree(t)
	file := filepath.Join(path, "tracked.txt")
	eng := New()
	seen := scanned(t, path)
	if !seen.Verdict.Safe {
		t.Fatal("clean merged worktree was not scanned as safe")
	}
	git(t, path, "update-index", "--skip-worktree", "tracked.txt")
	if err := os.WriteFile(file, []byte("hidden edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := eng.RemoveConfirmed(t.Context(), seen)
	if _, ok := errors.AsType[*NotSafeError](err); !ok {
		t.Fatalf("RemoveConfirmed = %v, want refusal after an index flag changed", err)
	}
	if content, err := os.ReadFile(file); err != nil || string(content) != "hidden edit\n" {
		t.Fatalf("content = %q, error = %v, want preserved hidden edit", content, err)
	}
}

type hiddenEdit struct {
	gitx.Runner
	wt, file string
}

func (h hiddenEdit) Run(ctx context.Context, dir string, args ...string) (string, error) {
	if args[0] == "rev-list" {
		if _, err := h.Runner.Run(ctx, h.wt, "update-index", "--assume-unchanged", h.file); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(h.wt, h.file), []byte("hidden edit\n"), 0o600); err != nil {
			return "", err
		}
	}
	return h.Runner.Run(ctx, dir, args...)
}

func TestRemoveChecksIndexFlagsLast(t *testing.T) {
	wt := mergedWorktree(t)
	file := filepath.Join(wt, "tracked.txt")

	eng := &Engine{git: hiddenEdit{Runner: gitx.Exec{}, wt: wt, file: "tracked.txt"}}
	err := eng.RemoveSafe(t.Context(), wt)
	if _, ok := errors.AsType[*NotSafeError](err); !ok {
		t.Fatalf("RemoveSafe = %v, want refusal of the edit hidden during inspection", err)
	}
	if content, err := os.ReadFile(file); err != nil || string(content) != "hidden edit\n" {
		t.Fatalf("content = %q, error = %v, want preserved hidden edit", content, err)
	}
}
