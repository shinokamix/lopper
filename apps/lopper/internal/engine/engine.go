// Package engine scans for worktrees and removes them.
package engine

import (
	"context"
	"runtime"
	"slices"
	"sync"

	"github.com/shinokamix/lopper/apps/lopper/internal/discovery"
	"github.com/shinokamix/lopper/apps/lopper/internal/gitx"
	"github.com/shinokamix/lopper/apps/lopper/internal/inspect"
	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
	"github.com/shinokamix/lopper/apps/lopper/internal/verdict"
)

// Event is a sealed sum type.
//
//sumtype:decl
type Event interface{ isEvent() }

// Entry is one version of a scan result.
type Entry struct {
	worktree lopper.Worktree
	risk     *verdict.Risk
	stage    stage
	Facts    lopper.Facts
	Verdict  lopper.Verdict
}

type stage uint8

const (
	pending stage = iota
	checked
	complete
)

func (entry Entry) Worktree() lopper.Worktree { return entry.worktree }
func (entry Entry) Checked() bool             { return entry.stage != pending }
func (entry Entry) Final() bool               { return entry.stage == complete }

func Pending(wt lopper.Worktree) Entry {
	return Entry{worktree: wt}
}

func Inspected(wt lopper.Worktree, facts lopper.Facts, final bool) Entry {
	entry := Pending(wt)
	entry.Facts, entry.Verdict = facts, verdict.Of(wt, facts)
	entry.stage = checked
	if final {
		entry.stage = complete
	}
	if !entry.Verdict.Safe {
		entry.risk = new(verdict.Risks(facts))
	}
	return entry
}

// ScanDone is the last event of a scan.
type ScanDone struct{ Err error }

func (Entry) isEvent()    {}
func (ScanDone) isEvent() {}

// Options control a scan.
type Options struct {
	Roots []string
	// Concurrency caps the git processes a scan runs at once. Less than 1
	// means runtime.GOMAXPROCS.
	Concurrency int
	// Known are places where an earlier scan met repositories. The scan
	// visits them first and finds the same worktrees without them.
	Known []string
	// Remember, if set, receives the places where a complete scan met
	// repositories, for a later scan's Known.
	Remember func(places []string)
	// SkipSizes skips statting regular files for disk usage, leaving SizeBytes
	// nil while still checking for nested repositories.
	SkipSizes bool
}

func budget(n int) (listers, workers int) {
	if n <= 0 {
		n = runtime.GOMAXPROCS(0)
	}
	listers = max(n/4, 1)
	workers = n - listers
	return listers, workers
}

// Engine runs scans of worktrees and removes them.
type Engine struct {
	git gitx.Runner
}

// New returns an Engine that runs the git binary in PATH.
func New() *Engine {
	return &Engine{git: gitx.Exec{}}
}

// Check reports whether the tools a scan depends on are available.
func (e *Engine) Check(ctx context.Context) error {
	return gitx.Check(ctx)
}

// Collect runs a scan to completion and returns every worktree in discovery order.
func (e *Engine) Collect(ctx context.Context, opts Options) ([]Entry, error) {
	var results []Entry
	index := make(map[lopper.ID]int)
	for event := range e.Scan(ctx, opts) {
		switch ev := event.(type) {
		case Entry:
			id := ev.worktree.ID
			if pos, ok := index[id]; ok {
				results[pos] = ev
			} else {
				index[id] = len(results)
				results = append(results, ev)
			}
		case ScanDone:
			if ev.Err != nil {
				return nil, ev.Err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// Scan starts a scan and returns its events. Each pending entry precedes its
// final inspected version. ScanDone comes last, then the channel closes.
// Cancelling ctx stops the scan early. The channel still closes, but ScanDone
// may be dropped if nobody reads.
func (e *Engine) Scan(ctx context.Context, opts Options) <-chan Event {
	events := make(chan Event, 256)
	found := make(chan lopper.Worktree, 256)
	insp := inspect.Inspector{Git: e.git}
	listers, n := budget(opts.Concurrency)
	sizes := discovery.NewSizes()
	sizes.SkipBytes = opts.SkipSizes

	var workers, sizing sync.WaitGroup
	inspectOne := func(wt lopper.Worktree) {
		facts := insp.Quick(ctx, wt)
		sizing.Go(func() {
			if size, nested, err := sizes.Wait(ctx, wt.Path); err != nil {
				what := "measure size"
				if opts.SkipSizes {
					what = "check nested repositories"
				}
				facts.Errors = append(slices.Clip(facts.Errors), "could not "+what+": "+err.Error())
			} else {
				if !opts.SkipSizes {
					facts.SizeBytes = &size
				}
				facts.NestedRepos = &nested
			}
			send[Event](ctx, events, Inspected(wt, facts, true))
		})
	}
	for range n {
		workers.Go(func() {
			for wt := range found {
				inspectOne(wt)
			}
		})
	}

	go func() {
		dopts := discovery.Options{
			Roots:   opts.Roots,
			Listers: listers,
			Known:   opts.Known,
			Met:     opts.Remember,
			Sizes:   sizes,
		}
		err := discovery.Scan(ctx, e.git, dopts, func(wt lopper.Worktree) {
			if !send[Event](ctx, events, Pending(wt)) {
				return
			}
			if n == 0 {
				inspectOne(wt)
			} else {
				send(ctx, found, wt)
			}
		})
		close(found)
		workers.Wait()
		sizing.Wait()
		if err == nil {
			err = ctx.Err()
		}
		done := ScanDone{Err: err}
		select {
		case events <- done:
		default:
			send[Event](ctx, events, done)
		}
		close(events)
	}()

	return events
}

func send[T any](ctx context.Context, ch chan<- T, v T) bool {
	select {
	case ch <- v:
		return true
	case <-ctx.Done():
		return false
	}
}
