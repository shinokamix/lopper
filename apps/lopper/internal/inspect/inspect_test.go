package inspect

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/shinokamix/lopper/apps/lopper/internal/gitx"
	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
	"github.com/shinokamix/lopper/apps/lopper/internal/testgit"
)

func setup(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	testgit.Configure(t)

	repo := filepath.Join(dir, "repo")
	git(t, dir, "init", "-q", repo)
	writeFile(t, filepath.Join(repo, "README"), "hello\n")
	git(t, repo, "add", "README")
	git(t, repo, "commit", "-q", "-m", "init")
	return repo
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitx.Environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimRight(string(out), "\n")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func addWorktree(t *testing.T, repo string, args ...string) lopper.Worktree {
	t.Helper()
	path := filepath.Join(filepath.Dir(repo), "wt")
	git(t, repo, append([]string{"worktree", "add", "-q"}, append(args, path)...)...)
	return lopper.Worktree{
		ID:   lopper.ID(path),
		Path: path,
		Repo: lopper.Repo{Path: repo, DefaultBranch: "main"},
	}
}

func quick(t *testing.T, wt lopper.Worktree) lopper.Facts {
	t.Helper()
	return Inspector{Git: gitx.Exec{}}.Quick(t.Context(), wt)
}

func wantFacts(t *testing.T, f lopper.Facts, dirty, unpushed int, merged lopper.MergeKind) {
	t.Helper()
	if len(f.Errors) > 0 {
		t.Errorf("Errors = %q, want none", f.Errors)
	}
	if f.Dirty == nil || *f.Dirty != dirty {
		t.Errorf("Dirty = %v, want %d", ptr(f.Dirty), dirty)
	}
	if f.UncheckedFiles == nil || *f.UncheckedFiles != 0 {
		t.Errorf("UncheckedFiles = %v, want 0", ptr(f.UncheckedFiles))
	}
	if f.Unpushed == nil || *f.Unpushed != unpushed {
		t.Errorf("Unpushed = %v, want %d", ptr(f.Unpushed), unpushed)
	}
	if f.Merged == nil || *f.Merged != merged {
		t.Errorf("Merged = %v, want %s", ptr(f.Merged), merged)
	}
}

func ptr[T any](p *T) any {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func TestQuickDirtyUntracked(t *testing.T) {
	repo := setup(t)
	wt := addWorktree(t, repo, "-b", "wip")
	wantFacts(t, quick(t, wt), 0, 0, lopper.MergedFF)

	git(t, repo, "config", "status.showUntrackedFiles", "no")
	dir := filepath.Join(wt.Path, "new")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "a.txt"), "x\n")
	writeFile(t, filepath.Join(dir, "b.txt"), "y\n")
	wantFacts(t, quick(t, wt), 1, 0, lopper.MergedFF)
}

func TestQuickUpstreamOfUnbornBranchIsNotGone(t *testing.T) {
	repo := setup(t)
	git(t, repo, "remote", "add", "origin", repo)
	git(t, repo, "update-ref", "refs/remotes/origin/feature", "HEAD")
	wt := addWorktree(t, repo, "-b", "feature")
	git(t, wt.Path, "checkout", "-q", "--orphan", "unborn")
	git(t, wt.Path, "config", "branch.unborn.remote", "origin")
	git(t, wt.Path, "config", "branch.unborn.merge", "refs/heads/feature")
	if f := quick(t, wt); f.UpstreamGone == nil || *f.UpstreamGone {
		t.Errorf("UpstreamGone = %v on an unborn branch whose upstream origin/feature exists, want false", ptr(f.UpstreamGone))
	}
}

type failingGit struct {
	gitx.Exec
	arg string
}

func (g failingGit) Run(ctx context.Context, dir string, args ...string) (string, error) {
	if slices.Contains(args, g.arg) {
		return "", fmt.Errorf("git %s unavailable", g.arg)
	}
	return g.Exec.Run(ctx, dir, args...)
}

func TestQuickCleanStatusCannotSubstituteForIndexFlags(t *testing.T) {
	wt := addWorktree(t, setup(t), "-b", "merged")
	in := Inspector{Git: failingGit{arg: "ls-files"}}
	facts := in.Quick(t.Context(), wt)
	if facts.Dirty == nil || *facts.Dirty != 0 {
		t.Fatalf("Dirty = %v, want clean status", ptr(facts.Dirty))
	}
	if facts.UncheckedFiles != nil || len(facts.Errors) != 1 || !strings.Contains(facts.Errors[0], "ls-files unavailable") {
		t.Fatalf("UncheckedFiles = %v, errors = %q, want unknown and an index error", ptr(facts.UncheckedFiles), facts.Errors)
	}
}

func TestQuickContentMergeKeepsLocalWork(t *testing.T) {
	for _, tc := range []struct {
		name       string
		local      string
		integrated string
		emptyTail  bool
		merged     lopper.MergeKind
	}{
		{"different whitespace", "value = 1\n", "value=1\n", false, lopper.NotMerged},
		{"different binary content", "\x00local\n", "\x00other\n", false, lopper.NotMerged},
		{"binary squash", "\x00local\n", "\x00local\n", false, lopper.MergedSquash},
		{"empty file", "", "", false, lopper.MergedSquash},
		{"empty commit after squash", "change\n", "change\n", true, lopper.NotMerged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := setup(t)
			wt := addWorktree(t, repo, "-b", "feature")
			writeFile(t, filepath.Join(wt.Path, "change.txt"), tc.local)
			git(t, wt.Path, "add", "change.txt")
			git(t, wt.Path, "commit", "-q", "-m", "local")
			writeFile(t, filepath.Join(repo, "change.txt"), tc.integrated)
			git(t, repo, "add", "change.txt")
			git(t, repo, "commit", "-q", "-m", "integrated")
			unpushed := 1
			if tc.emptyTail {
				git(t, wt.Path, "commit", "-q", "--allow-empty", "-m", "local empty")
				unpushed = 2
			}
			wantFacts(t, quick(t, wt), 0, unpushed, tc.merged)
		})
	}
}

func TestQuickSquashCoversMergeResolution(t *testing.T) {
	repo := setup(t)
	initial := git(t, repo, "rev-parse", "HEAD")
	wt := addWorktree(t, repo, "-b", "feature")
	writeFile(t, filepath.Join(wt.Path, "feature.txt"), "feature\n")
	git(t, wt.Path, "add", "feature.txt")
	git(t, wt.Path, "commit", "-q", "-m", "feature")
	git(t, repo, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(repo, "side.txt"), "side\n")
	git(t, repo, "add", "side.txt")
	git(t, repo, "commit", "-q", "-m", "side")
	git(t, wt.Path, "merge", "-q", "--no-ff", "side", "-m", "merge")
	writeFile(t, filepath.Join(wt.Path, "resolution.txt"), "only in merge\n")
	git(t, wt.Path, "add", "resolution.txt")
	git(t, wt.Path, "commit", "-q", "--amend", "--no-edit")

	git(t, repo, "checkout", "-q", "main")
	git(t, repo, "cherry-pick", "feature~1", "side")
	f := quick(t, wt)
	if len(f.Errors) != 0 || f.Merged == nil || *f.Merged != lopper.NotMerged {
		t.Fatalf("Merged = %v, Errors = %q, want none without errors", ptr(f.Merged), f.Errors)
	}

	git(t, repo, "reset", "-q", "--hard", initial)
	git(t, repo, "merge", "-q", "--squash", "feature")
	git(t, repo, "commit", "-q", "-m", "squash including resolution")
	wantFacts(t, quick(t, wt), 0, 3, lopper.MergedSquash)
}

func TestQuickContentMergeKeepsTrailingNewlineChange(t *testing.T) {
	repo := setup(t)
	writeFile(t, filepath.Join(repo, "content.txt"), "one\ntwo\nthree\nfour\nfive\nsix\n")
	git(t, repo, "add", "content.txt")
	git(t, repo, "commit", "-q", "-m", "initial content")
	wt := addWorktree(t, repo, "-b", "feature")
	writeFile(t, filepath.Join(wt.Path, "content.txt"), "one\nfeature\nthree\nfour\nfive\nsix\n\n")
	git(t, wt.Path, "add", "content.txt")
	git(t, wt.Path, "commit", "-q", "-m", "feature and blank line")
	writeFile(t, filepath.Join(repo, "content.txt"), "one\nfeature\nthree\nfour\nbase\nsix\n")
	git(t, repo, "add", "content.txt")
	git(t, repo, "commit", "-q", "-m", "feature without blank line")
	wantFacts(t, quick(t, wt), 0, 1, lopper.NotMerged)
}

func TestQuickSquashOfLargeFileIsNotMerged(t *testing.T) {
	large := strings.Repeat("x", maxMergeSize) + "\n"
	repo := setup(t)
	writeFile(t, filepath.Join(repo, "large.txt"), "one\ntwo\nthree\nfour\nfive\n"+large)
	git(t, repo, "add", "large.txt")
	git(t, repo, "commit", "-q", "-m", "large")
	wt := addWorktree(t, repo, "-b", "feature")
	writeFile(t, filepath.Join(wt.Path, "large.txt"), "feature\ntwo\nthree\nfour\nfive\n"+large)
	git(t, wt.Path, "commit", "-q", "-am", "feature")
	git(t, repo, "merge", "-q", "--squash", "feature")
	git(t, repo, "commit", "-q", "-m", "squash")
	writeFile(t, filepath.Join(repo, "large.txt"), "feature\ntwo\nthree\nfour\nfive\n"+large+"base\n")
	git(t, repo, "commit", "-q", "-am", "later")

	wantFacts(t, quick(t, wt), 0, 1, lopper.NotMerged)
}

func TestQuickHistoryFailureLeavesMergeUnknown(t *testing.T) {
	repo := setup(t)
	wt := addWorktree(t, repo, "-b", "feature")
	writeFile(t, filepath.Join(wt.Path, "change.txt"), "change\n")
	git(t, wt.Path, "add", "change.txt")
	git(t, wt.Path, "commit", "-q", "-m", "local")

	in := Inspector{Git: failingGit{arg: "--diff-merges=first-parent"}}
	f := in.Quick(t.Context(), wt)
	if len(f.Errors) != 0 || f.Merged == nil || *f.Merged != lopper.NotMerged {
		t.Fatalf("Merged = %v, Errors = %q, want none without errors", ptr(f.Merged), f.Errors)
	}

	git(t, repo, "merge", "-q", "--squash", "feature")
	git(t, repo, "commit", "-q", "-m", "squash")
	f = in.Quick(t.Context(), wt)
	if f.Merged != nil || len(f.Errors) != 1 || !strings.Contains(f.Errors[0], "unavailable") {
		t.Fatalf("Merged = %v, Errors = %q, want unknown with history error", ptr(f.Merged), f.Errors)
	}
	if f.Dirty == nil || *f.Dirty != 0 || f.Unpushed == nil || *f.Unpushed != 1 {
		t.Fatalf("Dirty = %v, Unpushed = %v, want 0 and 1", ptr(f.Dirty), ptr(f.Unpushed))
	}
}

func TestQuickMissingAssumeUnchangedFilesRemainUnchecked(t *testing.T) {
	for _, flags := range [][]string{{"--assume-unchanged"}, {"--assume-unchanged", "--skip-worktree"}} {
		t.Run(strings.Join(flags, "+"), func(t *testing.T) {
			repo := setup(t)
			wt := addWorktree(t, repo, "-b", "merged")
			for _, flag := range flags {
				git(t, wt.Path, "update-index", flag, "README")
			}
			if err := os.Remove(filepath.Join(wt.Path, "README")); err != nil {
				t.Fatal(err)
			}
			f := quick(t, wt)
			if f.UncheckedFiles == nil || *f.UncheckedFiles != 1 || len(f.Errors) != 0 {
				t.Errorf("UncheckedFiles = %v, errors = %q, want 1 and no errors", ptr(f.UncheckedFiles), f.Errors)
			}
		})
	}
}

func TestQuickIndexFlagsWithUnusualPathsAndBrokenSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows filenames cannot contain newlines")
	}
	repo := setup(t)
	wt := addWorktree(t, repo, "-b", "merged")
	names := []string{"line\nbreak", " leading space"}
	for _, name := range names {
		writeFile(t, filepath.Join(wt.Path, name), "committed\n")
	}
	link := filepath.Join(wt.Path, "broken")
	if err := os.Symlink("missing", link); err != nil {
		t.Fatal(err)
	}
	git(t, wt.Path, "add", ".")
	git(t, wt.Path, "commit", "-q", "-m", "unusual filenames")
	git(t, wt.Path, "update-index", "--skip-worktree", "--", "broken")
	for _, name := range names {
		git(t, wt.Path, "update-index", "--assume-unchanged", "--", name)
		writeFile(t, filepath.Join(wt.Path, name), "hidden edit\n")
	}
	f := quick(t, wt)
	if f.Dirty == nil || *f.Dirty != 0 || f.UncheckedFiles == nil || *f.UncheckedFiles != 3 || len(f.Errors) != 0 {
		t.Errorf("Dirty = %v, UncheckedFiles = %v, errors = %q, want 0, 3, and no errors", ptr(f.Dirty), ptr(f.UncheckedFiles), f.Errors)
	}
}

func TestCountUncheckedRejectsInvalidRecords(t *testing.T) {
	dir := t.TempDir()
	for _, record := range []string{
		"H README",
		"HREADME\x00",
		"X README\x00",
		"H \x00",
		"S ../outside\x00",
		"S excluded/\x00",
	} {
		if _, err := countUnchecked(t.Context(), dir, record); err == nil {
			t.Errorf("accepted invalid ls-files record %q", record)
		}
	}
}

func TestCountUncheckedReportsLookupErrors(t *testing.T) {
	dir := t.TempDir()
	path := strings.Repeat("a", 256)
	if _, err := os.Lstat(filepath.Join(dir, path)); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("fixture lookup = %v, want an error other than missing path", err)
	}
	_, err := countUnchecked(t.Context(), dir, "S "+path+"\x00")
	if _, ok := errors.AsType[*os.PathError](err); !ok {
		t.Errorf("lookup error = %v, want a path error", err)
	}
}

func TestCountUncheckedAcceptsNamesWindowsReserves(t *testing.T) {
	got, err := countUnchecked(t.Context(), t.TempDir(), "h nul\x00h dir/aux.c\x00h a:b\x00")
	if err != nil || got != 3 {
		t.Errorf("unchecked = %d, error = %v, want 3 and no error", got, err)
	}
}

func sparseWorktree(t *testing.T) lopper.Worktree {
	t.Helper()
	repo := setup(t)
	for _, name := range []string{"included", "excluded"} {
		if err := os.Mkdir(filepath.Join(repo, name), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(repo, name, "file"), "committed\n")
	}
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "sparse files")
	wt := addWorktree(t, repo, "-b", "merged")
	git(t, wt.Path, "sparse-checkout", "set", "--cone", "--sparse-index", "included")
	return wt
}

func TestQuickLeavesSparseIndexAsIs(t *testing.T) {
	wt := sparseWorktree(t)
	index := git(t, wt.Path, "rev-parse", "--git-path", "index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	wantFacts(t, quick(t, wt), 0, 0, lopper.MergedFF)
	after, err := os.ReadFile(index)
	if err != nil || !slices.Equal(before, after) {
		t.Fatalf("inspection changed the index: %v", err)
	}
}

func TestQuickSparseFilesUnderAFileAreAbsent(t *testing.T) {
	wt := sparseWorktree(t)
	writeFile(t, filepath.Join(wt.Path, "excluded"), "untracked\n")
	f := quick(t, wt)
	if f.UncheckedFiles == nil || *f.UncheckedFiles != 0 || len(f.Errors) != 0 {
		t.Errorf("UncheckedFiles = %v, errors = %q, want 0 and no errors: a file holds no copy of excluded/file",
			ptr(f.UncheckedFiles), f.Errors)
	}
}
