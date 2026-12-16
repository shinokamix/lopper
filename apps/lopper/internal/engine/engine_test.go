package engine

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
	"github.com/shinokamix/lopper/apps/lopper/internal/testgit"
)

type fakeGit struct {
	n           int
	blockedRepo string
	started     chan<- string
}

func (f fakeGit) RunRaw(ctx context.Context, dir, _ string, args ...string) (string, error) {
	return f.Run(ctx, dir, args...)
}

func (f fakeGit) Run(ctx context.Context, dir string, args ...string) (string, error) {
	listing := len(args) > 1 && args[0] == "worktree" && args[1] == "list"
	if listing && dir != f.blockedRepo {
		paths := make([]string, f.n)
		for i := range f.n {
			paths[i] = filepath.Join(dir, "wt", strconv.Itoa(i))
		}
		return testgit.WorktreeList(dir, paths), nil
	}
	if f.started != nil && (listing || filepath.Base(filepath.Dir(dir)) == "wt") {
		select {
		case f.started <- dir:
		default:
		}
		<-ctx.Done()
		return "", ctx.Err()
	}
	return "", errors.New("fake git: unsupported")
}

func newRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "repo", ".git", "worktrees", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestScanEventOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n = 300
		eng := Engine{git: fakeGit{n: n}}
		final := make(map[lopper.ID]bool)
		done := false
		for event := range eng.Scan(t.Context(), Options{Roots: []string{newRepo(t)}}) {
			if done {
				t.Fatalf("event %T after ScanDone", event)
			}
			switch ev := event.(type) {
			case Entry:
				id := ev.Worktree().ID
				finished, seen := final[id]
				if seen != ev.Checked() || finished {
					t.Fatalf("unexpected entry for %s: found=%t final=%t", id, seen, finished)
				}
				final[id] = ev.Final()
			case ScanDone:
				if ev.Err != nil {
					t.Fatal(ev.Err)
				}
				done = true
			}
		}
		if !done || len(final) != n {
			t.Fatalf("ScanDone=%t, got %d worktrees, want %d", done, len(final), n)
		}
		for id, finished := range final {
			if !finished {
				t.Errorf("missing final update for %s", id)
			}
		}
	})
}

func TestScanSendsVerdictWithNotes(t *testing.T) {
	_, path := gitRepo(t)
	git(t, path, "commit", "-q", "--allow-empty", "-m", "work")

	want := []lopper.Note{
		{Text: "1 unpushed", Kind: lopper.NoteWork, Blocks: true},
		{Text: "not merged", Kind: lopper.NotePlain, Blocks: true},
	}
	var updates []bool
	for ev := range New().Scan(t.Context(), Options{Roots: []string{path}}) {
		switch ev := ev.(type) {
		case Entry:
			if !ev.Checked() {
				continue
			}
			updates = append(updates, ev.Final())
			if ev.Verdict.Safe || !slices.Equal(ev.Verdict.Notes, want) {
				t.Errorf("verdict = %+v, want unsafe with notes %+v", ev.Verdict, want)
			}
		case ScanDone:
			if ev.Err != nil {
				t.Fatal(ev.Err)
			}
		}
	}
	if !slices.Equal(updates, []bool{false, true}) {
		t.Errorf("Final = %v, want a preliminary update then a final one", updates)
	}
}

func TestScanLimitsConcurrentInspectionsAndCancelsThem(t *testing.T) {
	for _, limit := range []int{1, 3} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			first, second := newRepo(t), newRepo(t)
			for i := range limit {
				if err := os.MkdirAll(filepath.Join(first, "repo", "wt", strconv.Itoa(i), ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			blocked := filepath.Join(second, "repo")
			started := make(chan string, limit+1)
			eng := Engine{git: fakeGit{n: limit, blockedRepo: blocked, started: started}}
			events := eng.Scan(ctx, Options{Roots: []string{first, second}, Concurrency: limit})
			synctest.Wait()
			var active []string
			for len(started) > 0 {
				active = append(active, <-started)
			}
			if len(active) == 0 || len(active) > limit || limit > 1 && (!slices.Contains(active, blocked) || len(active) < 2) {
				t.Errorf("active Git calls = %v, want listing and inspection within limit %d", active, limit)
			}
			cancel()
			done := false
			for ev := range events {
				if done {
					t.Fatalf("event %T after ScanDone", ev)
				}
				_, done = ev.(ScanDone)
			}
		})
	}
}

func TestScanAbandonedConsumer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		eng := Engine{git: fakeGit{n: 500}}
		events := eng.Scan(ctx, Options{Roots: []string{newRepo(t)}})
		<-events
		synctest.Wait()
		cancel()
	})
}

func TestScanSizesEveryWorktree(t *testing.T) {
	repo, inside := gitRepo(t)
	outside := filepath.Join(t.TempDir(), "outside")
	gone := filepath.Join(filepath.Dir(repo), "gone")
	git(t, repo, "worktree", "add", "-q", "-b", "outside", outside)
	git(t, repo, "worktree", "add", "-q", "-b", "gone", gone)
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"gone": 0}
	for path, size := range map[string]int{inside: 1000, outside: 300} {
		if err := os.WriteFile(filepath.Join(path, "data.bin"), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(path, ".git"))
		if err != nil {
			t.Fatal(err)
		}
		want[filepath.Base(path)] = int64(size) + info.Size()
	}

	got := map[string]int64{}
	for ev := range New().Scan(t.Context(), Options{Roots: []string{filepath.Dir(repo)}}) {
		switch ev := ev.(type) {
		case Entry:
			if !ev.Checked() {
				continue
			}
			if ev.Final() && ev.Facts.SizeBytes != nil {
				got[filepath.Base(string(ev.Worktree().ID))] = *ev.Facts.SizeBytes
			}
		case ScanDone:
			if ev.Err != nil {
				t.Fatal(ev.Err)
			}
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("sizes = %v, want %v", got, want)
	}
}

func TestScanSkipSizes(t *testing.T) {
	_, path := gitRepo(t)
	updates := 0
	for event := range New().Scan(t.Context(), Options{Roots: []string{path}, SkipSizes: true}) {
		if update, ok := event.(Entry); ok && update.Checked() {
			updates++
			if !update.Final() || update.Facts.SizeBytes != nil || !update.Verdict.Safe {
				t.Fatalf("expected final safe result without size: %+v", update)
			}
		}
	}
	if updates != 1 {
		t.Fatalf("got %d updates, want 1", updates)
	}
}

func TestCollectErrorsAndCancellation(t *testing.T) {
	t.Run("missing root", func(t *testing.T) {
		res, err := New().Collect(t.Context(), Options{Roots: []string{filepath.Join(t.TempDir(), "missing")}})
		if res != nil || err == nil {
			t.Fatalf("Collect = (%v, %v), want (nil, error)", res, err)
		}
	})

	t.Run("cancelled during inspection", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			root := newRepo(t)
			for i := range 2 {
				if err := os.MkdirAll(filepath.Join(root, "repo", "wt", strconv.Itoa(i), ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			started := make(chan string, 4)
			eng := Engine{git: fakeGit{n: 2, started: started}}
			type outcome struct {
				res []Entry
				err error
			}
			done := make(chan outcome, 1)
			go func() {
				res, err := eng.Collect(ctx, Options{Roots: []string{root}, Concurrency: 4, SkipSizes: true})
				done <- outcome{res, err}
			}()
			<-started
			cancel()
			got := <-done
			if got.res != nil || !errors.Is(got.err, context.Canceled) {
				t.Fatalf("Collect = (%v, %v), want (nil, context.Canceled)", got.res, got.err)
			}
		})
	})
}
