package engine

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/shinokamix/lopper/apps/lopper/internal/discovery"
	"github.com/shinokamix/lopper/apps/lopper/internal/gitx"
	"github.com/shinokamix/lopper/apps/lopper/internal/inspect"
	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
	"github.com/shinokamix/lopper/apps/lopper/internal/pathx"
	"github.com/shinokamix/lopper/apps/lopper/internal/verdict"
)

// NotSafeError reports why a worktree cannot be safely removed.
type NotSafeError struct{ Verdict lopper.Verdict }

func (e *NotSafeError) Error() string {
	why := e.Verdict.Reasons()
	for _, n := range e.Verdict.Notes {
		if n.Hint != "" {
			why = append(why, n.Hint)
		}
	}
	return "not safe to delete: " + strings.Join(why, " · ")
}

// RecordLeftError means the directory was deleted but git kept its record.
type RecordLeftError struct{ Repo string }

func (e *RecordLeftError) Error() string {
	return "git's record of it is left in " + e.Repo + ": `git worktree prune` there removes it"
}

var ErrChanged = errors.New("worktree changed since scan; scan again")

// RemoveSafe removes a linked worktree at an absolute path if it is currently safe.
func (e *Engine) RemoveSafe(ctx context.Context, path string) error {
	wt, err := discovery.Probe(ctx, e.git, path)
	if err != nil {
		return err
	}
	return e.checkAndRemove(ctx, wt, nil)
}

// ForceRemove removes the linked worktree at an absolute path regardless of its safety.
func (e *Engine) ForceRemove(ctx context.Context, path string) error {
	wt, err := discovery.Probe(ctx, e.git, path)
	if err != nil {
		return err
	}
	return e.execute(ctx, wt, gitx.ForceLocked)
}

// RemoveConfirmed rechecks the version the user confirmed.
func (e *Engine) RemoveConfirmed(ctx context.Context, seen Entry) error {
	if !seen.Checked() {
		return ErrChanged
	}
	wt := seen.worktree
	var now lopper.Worktree
	var err error
	if wt.State == lopper.StateGone {
		now, err = discovery.LookupGone(ctx, e.git, wt.Repo.Path, wt.Path)
	} else {
		now, err = discovery.Probe(ctx, e.git, wt.Path)
	}
	if errors.Is(err, discovery.ErrNotFound) {
		return ErrChanged
	}
	if err != nil {
		return err
	}
	if !sameWorktree(wt, now) {
		return ErrChanged
	}
	return e.checkAndRemove(ctx, now, seen.risk)
}

func sameWorktree(seen, now lopper.Worktree) bool {
	if !pathx.SameDirectory(seen.Repo.Path, now.Repo.Path) {
		return false
	}
	now.Repo.Path = seen.Repo.Path
	return now == seen
}

func (e *Engine) checkAndRemove(ctx context.Context, wt lopper.Worktree, risk *verdict.Risk) error {
	var nested int
	if wt.State != lopper.StateGone {
		var err error
		nested, err = discovery.NestedRepos(ctx, wt.Path)
		if err != nil {
			return err
		}
	}
	facts := (inspect.Inspector{Git: e.git}).Quick(ctx, wt)
	if err := ctx.Err(); err != nil {
		return err
	}
	facts.NestedRepos = &nested
	force := gitx.ForceNone
	if decision := verdict.Of(wt, facts); !decision.Safe {
		if risk == nil || !verdict.CanConfirm(wt, facts) {
			return &NotSafeError{Verdict: decision}
		}
		if *risk != verdict.Risks(facts) {
			return ErrChanged
		}
		if wt.Locked {
			force = gitx.ForceLocked
		} else if facts.Dirty != nil && *facts.Dirty > 0 {
			force = gitx.ForceDirty
		}
	}
	return e.execute(ctx, wt, force)
}

func (e *Engine) execute(ctx context.Context, wt lopper.Worktree, force gitx.Force) error {
	if wt.State != lopper.StateGone {
		if err := pathx.GuardCWD(wt.Path); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	switch wt.State {
	case lopper.StateTracked, lopper.StateGone:
	case lopper.StateOrphaned:
		return os.RemoveAll(wt.Path)
	case lopper.StateUnconfirmed:
		if err := os.RemoveAll(wt.Path); err != nil {
			return err
		}
		if gitx.RemoveWorktree(ctx, e.git, wt.Repo.Path, wt.Path, gitx.ForceLocked) != nil {
			return &RecordLeftError{Repo: wt.Repo.Path}
		}
		return nil
	case lopper.StateMoved:
		if err := gitx.RepairWorktree(ctx, e.git, wt.Path); err != nil {
			return err
		}
	}
	return gitx.RemoveWorktree(ctx, e.git, wt.Repo.Path, wt.Path, force)
}
