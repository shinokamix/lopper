package verdict

import (
	"slices"
	"testing"

	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
)

func TestSafe(t *testing.T) {
	repo := lopper.Worktree{Repo: lopper.Repo{DefaultBranch: "main"}}
	noBase := lopper.Worktree{}
	locked := repo
	locked.Locked = true
	lockedGone := lopper.Worktree{State: lopper.StateGone, Locked: true}
	moved := repo
	moved.State, moved.MovedFrom = lopper.StateMoved, "/old/wt"
	unconfirmed := repo
	unconfirmed.State, unconfirmed.Reason = lopper.StateUnconfirmed, "git worktree list failed"
	clean := lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF), NestedRepos: new(0)}

	cases := []struct {
		name  string
		wt    lopper.Worktree
		facts lopper.Facts
		want  bool
	}{
		{"merged and clean", repo, clean, true},
		{"index flags hide files", repo, lopper.Facts{Dirty: new(0), UncheckedFiles: new(2), Unpushed: new(0), Merged: new(lopper.MergedFF), NestedRepos: new(0)}, false},
		{"index flags unknown", repo, lopper.Facts{Dirty: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF), NestedRepos: new(0)}, false},
		{"squash merged, local commits only", repo, lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(3), Merged: new(lopper.MergedSquash), NestedRepos: new(0)}, true},
		{"merged but dirty", repo, lopper.Facts{Dirty: new(2), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF), NestedRepos: new(0)}, false},
		{"unmerged and unpushed", repo, lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(1), Merged: new(lopper.NotMerged), NestedRepos: new(0)}, false},
		{"unmerged but pushed", repo, lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.NotMerged), NestedRepos: new(0)}, false},
		{"unmerged, pushed, upstream branch gone", repo, lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.NotMerged), UpstreamGone: new(true), NestedRepos: new(0)}, false},
		{"dirty, upstream branch gone", repo, lopper.Facts{Dirty: new(1), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.NotMerged), UpstreamGone: new(true), NestedRepos: new(0)}, false},
		{"merged, clean, upstream branch gone", repo, lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF), UpstreamGone: new(true), NestedRepos: new(0)}, true},
		{"merged and clean, contains another repository", repo, lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF), NestedRepos: new(1)}, false},
		{"nested repos unknown", repo, lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF)}, false},
		{"locked", locked, clean, false},
		{"folder gone", lopper.Worktree{State: lopper.StateGone}, lopper.Facts{}, true},
		{"folder gone but locked", lockedGone, lopper.Facts{}, false},
		{"moved, merged and clean", moved, clean, false},
		{"unconfirmed, merged and clean", unconfirmed, clean, false},
		{"orphaned", lopper.Worktree{State: lopper.StateOrphaned}, lopper.Facts{SizeBytes: new(int64(4096))}, false},
		{"status failed but merged", repo, lopper.Facts{UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF), NestedRepos: new(0), Errors: []string{"could not read status: boom"}}, false},
		{"unpushed unknown but merged", repo, lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Merged: new(lopper.MergedFF), NestedRepos: new(0)}, false},
		{"no base branch", noBase, lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), NestedRepos: new(0)}, false},
		{"nothing known", repo, lopper.Facts{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := Of(tc.wt, tc.facts)
			if v.Safe != tc.want {
				t.Errorf("Safe = %v, want %v", v.Safe, tc.want)
			}
			if !v.Safe && !slices.ContainsFunc(v.Notes, func(n lopper.Note) bool { return n.Blocks }) {
				t.Errorf("not safe, but no note says why: %v", v.Notes)
			}
		})
	}
}

func TestNotesCountUnpushedOnlyUntilMerged(t *testing.T) {
	repo := lopper.Worktree{Repo: lopper.Repo{DefaultBranch: "main"}}
	for _, tc := range []struct {
		merged lopper.MergeKind
		want   []lopper.Note
	}{
		{lopper.MergedSquash, []lopper.Note{{Text: "merged", Kind: lopper.NoteMerged}}},
		{lopper.NotMerged, []lopper.Note{{Text: "3 unpushed", Kind: lopper.NoteWork, Blocks: true}, {Text: "not merged", Kind: lopper.NotePlain, Blocks: true}}},
	} {
		f := lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(3), Merged: new(tc.merged), NestedRepos: new(0)}
		if got := Of(repo, f).Notes; !slices.Equal(got, tc.want) {
			t.Errorf("Notes with 3 local commits, merged %s = %v, want %v", tc.merged, got, tc.want)
		}
	}
}

func TestNoBaseBranchIsNotAFailedCheck(t *testing.T) {
	f := lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), NestedRepos: new(0)}
	want := []lopper.Note{{Text: "no base branch", Kind: lopper.NotePlain, Blocks: true}}
	if got := Of(lopper.Worktree{}, f).Notes; !slices.Equal(got, want) {
		t.Errorf("Notes without a base branch = %v, want %v", got, want)
	}
}

func TestRemoteBranchGoneIsANoteThatDoesNotBlock(t *testing.T) {
	repo := lopper.Worktree{Repo: lopper.Repo{DefaultBranch: "main"}}
	f := lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.NotMerged), UpstreamGone: new(true), NestedRepos: new(0)}
	want := []lopper.Note{
		{Text: "not merged", Kind: lopper.NotePlain, Blocks: true},
		{Text: "upstream branch gone", Kind: lopper.NotePlain},
	}
	if got := Of(repo, f).Notes; !slices.Equal(got, want) {
		t.Errorf("Notes of a pushed, unmerged branch whose remote is gone = %v, want %v", got, want)
	}
}

func TestNestedRepoNoteBlocksBeforeMerged(t *testing.T) {
	repo := lopper.Worktree{Repo: lopper.Repo{DefaultBranch: "main"}}
	f := lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF), NestedRepos: new(2)}
	want := []lopper.Note{
		{Text: "contains another repository", Kind: lopper.NoteWork, Blocks: true},
		{Text: "merged", Kind: lopper.NoteMerged},
	}
	if got := Of(repo, f).Notes; !slices.Equal(got, want) {
		t.Errorf("Notes with nested repos = %v, want %v", got, want)
	}
}
