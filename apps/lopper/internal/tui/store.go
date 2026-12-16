package tui

import (
	"cmp"
	"math"
	"slices"

	"github.com/shinokamix/lopper/apps/lopper/internal/engine"
	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
)

type row = engine.Entry

type store struct {
	order    []lopper.ID
	byID     map[lopper.ID]*row
	scanning bool
	err      error
	grouped  []group
}

func newStore() *store {
	return &store{byID: map[lopper.ID]*row{}, scanning: true}
}

func (s *store) remove(id lopper.ID) {
	s.grouped = nil
	delete(s.byID, id)
	s.order = slices.DeleteFunc(s.order, func(o lopper.ID) bool { return o == id })
}

func (s *store) apply(ev engine.Event) {
	s.grouped = nil
	switch ev := ev.(type) {
	case engine.Entry:
		id := ev.Worktree().ID
		if existing := s.byID[id]; existing != nil {
			if ev.Checked() && !existing.Final() {
				*existing = ev
			}
		} else if !ev.Checked() {
			s.order = append(s.order, id)
			s.byID[id] = &ev
		}
	case engine.ScanDone:
		s.scanning, s.err = false, ev.Err
	}
}

type group struct {
	repo  lopper.Repo
	rows  []*row
	found int
}

func (s *store) groups() []group {
	if s.grouped == nil {
		s.grouped = s.group()
	}
	return s.grouped
}

func (s *store) group() []group {
	byRepo := map[string]int{}
	var out []group
	for _, id := range s.order {
		r := s.byID[id]
		i, ok := byRepo[r.Worktree().Repo.Path]
		if !ok {
			i = len(out)
			byRepo[r.Worktree().Repo.Path] = i
			out = append(out, group{repo: r.Worktree().Repo})
		}
		out[i].rows = append(out[i].rows, r)
		out[i].found++
	}
	return out
}

type ranks struct {
	rows  map[lopper.ID]int
	repos map[string]int
}

func sizeRanks(groups []group) ranks {
	measured := func(r *row) int64 {
		if r.Facts.SizeBytes == nil {
			return -1
		}
		return *r.Facts.SizeBytes
	}
	total := func(rows []*row) int64 {
		var sum int64
		for _, r := range rows {
			sum += sizeOf(r)
		}
		return sum
	}
	return rankBy(groups, measured, total)
}

func ageRanks(groups []group) ranks {
	staleness := func(r *row) int64 {
		if r.Facts.LastCommit == nil {
			return math.MinInt64
		}
		return -r.Facts.LastCommit.Unix()
	}
	oldest := func(rows []*row) int64 {
		most := int64(math.MinInt64)
		for _, r := range rows {
			most = max(most, staleness(r))
		}
		return most
	}
	return rankBy(groups, staleness, oldest)
}

func rankBy(groups []group, rowKey func(*row) int64, repoKey func([]*row) int64) ranks {
	rk := ranks{rows: map[lopper.ID]int{}, repos: map[string]int{}}
	keys := map[string]int64{}
	for _, g := range groups {
		rows := slices.Clone(g.rows)
		slices.SortStableFunc(rows, func(a, b *row) int { return cmp.Compare(rowKey(b), rowKey(a)) })
		for i, r := range rows {
			rk.rows[r.Worktree().ID] = i
		}
		keys[g.repo.Path] = repoKey(g.rows)
	}
	byKey := slices.Clone(groups)
	slices.SortStableFunc(byKey, func(a, b group) int {
		return cmp.Compare(keys[b.repo.Path], keys[a.repo.Path])
	})
	for i, g := range byKey {
		rk.repos[g.repo.Path] = i
	}
	return rk
}

func (rk ranks) sort(groups []group) {
	for _, g := range groups {
		slices.SortStableFunc(g.rows, func(a, b *row) int {
			return cmp.Compare(rankOf(rk.rows, a.Worktree().ID), rankOf(rk.rows, b.Worktree().ID))
		})
	}
	slices.SortStableFunc(groups, func(a, b group) int {
		return cmp.Compare(rankOf(rk.repos, a.repo.Path), rankOf(rk.repos, b.repo.Path))
	})
}

func sizeOf(r *row) int64 {
	if r.Facts.SizeBytes == nil {
		return 0
	}
	return *r.Facts.SizeBytes
}

func sizeText(rows []*row, spin string) string {
	var total int64
	unknown := false
	for _, r := range rows {
		switch {
		case r.Facts.SizeBytes != nil:
			total += *r.Facts.SizeBytes
		case !r.Final():
			return spin
		default:
			unknown = true
		}
	}
	if unknown {
		return "?"
	}
	return formatBytes(total)
}

func totalSize(rows []*row) *int64 {
	total := new(int64)
	for _, r := range rows {
		if r.Facts.SizeBytes == nil {
			return nil
		}
		*total += *r.Facts.SizeBytes
	}
	return total
}

func rankOf[K comparable](m map[K]int, k K) int {
	if i, ok := m[k]; ok {
		return i
	}
	return len(m)
}

func safeSize(s *store) string {
	var total int64
	known := false
	for _, r := range s.byID {
		if r.Verdict.Safe && r.Facts.SizeBytes != nil {
			total += *r.Facts.SizeBytes
			known = true
		}
	}
	if !known {
		return ""
	}
	return formatBytes(total)
}
