package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/shinokamix/lopper/apps/lopper/internal/engine"
	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
)

func sized(a *app, id, repo string, size int64) {
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{
		ID: lopper.ID(id), Path: "/w/" + id, Branch: id, Repo: lopper.Repo{Path: repo},
	}}})
	a.Update(eventMsg{ev: engine.FactsUpdated{ID: lopper.ID(id), Facts: lopper.Facts{SizeBytes: &size}}})
}

func typeText(a *app, s string) {
	for _, c := range s {
		a.Update(tea.KeyPressMsg{Code: c, Text: string(c)})
	}
}

func wantOrder(t *testing.T, a *app, texts ...string) {
	t.Helper()
	lines := plainLines(a)
	previous := -1
	for _, text := range texts {
		line := lineWith(t, lines, text)
		if line <= previous {
			t.Errorf("want rows in order %q:\n%s", texts, strings.Join(lines, "\n"))
			return
		}
		previous = line
	}
}

func TestRowsHoldStillWhileTheScanGoesOn(t *testing.T) {
	a := testApp()
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{ID: "small", Branch: "small", Repo: lopper.Repo{Path: "/r/one"}}}})
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{ID: "large", Branch: "large", Repo: lopper.Repo{Path: "/r/two"}}}})
	lines := plainLines(a)
	at := lineWith(t, lines, "small")
	factsAt := strings.Index(lines[at], "checking…")

	size := int64(2_000_000_000)
	a.Update(eventMsg{ev: engine.FactsUpdated{ID: "large", Facts: lopper.Facts{SizeBytes: &size}}})
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{ID: "long", Branch: "feature/a-branch-longer-than-any-before", Repo: lopper.Repo{Path: "/r/two"}}}})

	lines = plainLines(a)
	if now := lineWith(t, lines, "small"); now != at {
		t.Errorf("row moved from line %d to %d as the scan went on:\n%s", at, now, strings.Join(lines, "\n"))
	}
	if now := strings.Index(lines[at], "checking…"); now != factsAt {
		t.Errorf("facts moved from column %d to %d when a longer branch was found:\n%s", factsAt, now, strings.Join(lines, "\n"))
	}
}

func TestSCyclesLargestOldestAndFound(t *testing.T) {
	a := testApp()
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	for _, row := range []struct {
		id, repo string
		size     int64
		days     int
	}{
		{"a-one", "/r/alpha", 100, 365},
		{"a-new", "/r/alpha", 0, 0},
		{"a-two", "/r/alpha", 300, 1},
		{"z-huge", "/r/zeta", 1000, 30},
	} {
		id := lopper.ID(row.id)
		a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{ID: id, Branch: row.id, Path: "/w/" + row.id, Repo: lopper.Repo{Path: row.repo}}}})
		if row.days > 0 {
			inspected(a, id, lopper.Facts{SizeBytes: &row.size, LastCommit: new(testNow.AddDate(0, 0, -row.days))})
		}
	}

	press(a, 's')
	wantOrder(t, a, "zeta", "a-two", "a-one", "a-new")
	if got := statusLine(plainLines(a)); got != "/w/a-one" {
		t.Errorf("sorting moved the cursor from a-one to %q", got)
	}
	if !strings.Contains(plainLines(a)[1], "largest first") {
		t.Errorf("header does not say the list is shown largest first: %q", plainLines(a)[1])
	}

	press(a, 's')
	wantOrder(t, a, "a-one", "a-two", "a-new", "zeta")
	if header := plainLines(a)[1]; !strings.Contains(header, "oldest first") || strings.Contains(header, "largest first") {
		t.Errorf("s again does not say the list is shown oldest first: %q", header)
	}

	press(a, 's')
	wantOrder(t, a, "a-one", "a-new", "a-two", "zeta")
	if strings.Contains(view(a), " first") {
		t.Errorf("header still names a sort order:\n%s", view(a))
	}
}

func TestLargestFirstAfterRemoving(t *testing.T) {
	a, _ := removalApp(t)
	sized(a, "a-big", "/r/alpha", 1000)
	sized(a, "a-small", "/r/alpha", 10)
	sized(a, "b-mid", "/r/beta", 500)
	a.Update(eventMsg{ev: engine.ScanDone{}})
	press(a, 's')

	press(a, 'd')
	settle(a, press(a, tea.KeyEnter))
	press(a, tea.KeyEscape)
	wantOrder(t, a, "beta", "alpha")
}

func TestLargestFirstReranksAroundTheCursor(t *testing.T) {
	a := testApp()
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 10})
	for i := 1; i <= 8; i++ {
		sized(a, fmt.Sprintf("r%d", i), "/r", int64(900-100*i))
	}
	press(a, 's')
	for range 6 {
		press(a, tea.KeyDown)
	}
	view(a)
	press(a, tea.KeyUp)
	lines := plainLines(a)
	at := lineWith(t, lines, "r6")

	sized(a, "r9", "/r", 850)
	sized(a, "r10", "/r", 250)
	if lines := plainLines(a); lineWith(t, lines, "r6") != at || !strings.Contains(lines[at+1], "r7") {
		t.Errorf("list changed before its re-ranking:\n%s", strings.Join(lines, "\n"))
	}

	a.Update(rankMsg{a.ranking})
	lines = plainLines(a)
	if now := lineWith(t, lines, "r6"); now != at {
		t.Errorf("cursor row moved from line %d to %d when rows landed above it:\n%s", at, now, strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[at+1], "r10") {
		t.Errorf("r10 (250 B) is not ranked below r6 (300 B):\n%s", strings.Join(lines, "\n"))
	}
	if got := statusLine(lines); got != "/w/r6" {
		t.Errorf("cursor left r6: status line shows %q", got)
	}

	sized(a, "r11", "/r", 275)
	a.Update(eventMsg{ev: engine.ScanDone{}})
	if lines := plainLines(a); !strings.Contains(lines[at+1], "r11") {
		t.Errorf("the end of the scan did not rank r11 (275 B) below r6 (300 B):\n%s", strings.Join(lines, "\n"))
	}
}

func searchApp() *app {
	a := testApp()
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	for _, wt := range []struct {
		id, repo string
		facts    lopper.Facts
	}{
		{"feature/login", "/r/app", clean()},
		{"fix/typo", "/r/app", lopper.Facts{Dirty: new(3), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.NotMerged)}},
		{"chore/deps", "/r/api", lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(2), Merged: new(lopper.NotMerged)}},
	} {
		a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{
			ID: lopper.ID(wt.id), Path: "/w/" + wt.id, Branch: wt.id, Repo: lopper.Repo{Path: wt.repo},
		}}})
		inspected(a, lopper.ID(wt.id), wt.facts)
	}
	return a
}

func TestSearchShowsMatchingRows(t *testing.T) {
	app := searchApp()
	for _, query := range []struct{ text, match string }{
		{"safe", "feature/login"},
		{"APP not", "fix/typo"},
		{"unpushed", "chore/deps"},
	} {
		typeText(app, "/"+query.text)
		screen := view(app)
		for _, branch := range []string{"feature/login", "fix/typo", "chore/deps"} {
			if strings.Contains(screen, branch) != (branch == query.match) {
				t.Errorf("search %q should only show %s:\n%s", query.text, query.match, screen)
			}
		}
		press(app, tea.KeyEscape)
	}
	wantOrder(t, app, "feature/login", "fix/typo", "chore/deps")
}

func TestKeysTypedIntoTheSearch(t *testing.T) {
	a := searchApp()
	typeText(a, "/deps")
	v := view(a)
	if strings.Contains(v, "Remove") || strings.Contains(v, "largest first") || !strings.Contains(plainLines(a)[1], "/ deps") {
		t.Errorf("letters typed into the search acted as keys:\n%s", v)
	}
	press(a, tea.KeyEnter)
	press(a, 's')
	v = view(a)
	if !strings.Contains(v, "largest first") || strings.Contains(v, "feature/login") {
		t.Errorf("after enter, s does not sort the rows found:\n%s", v)
	}
}

func TestSelectionHiddenBySearchIsCounted(t *testing.T) {
	a := searchApp()
	press(a, tea.KeyDown)
	press(a, ' ')
	typeText(a, "/login")
	press(a, tea.KeyEnter)
	lines := plainLines(a)
	if got := statusLine(lines); !strings.Contains(got, "1 selected (1 hidden)") {
		t.Errorf("status line does not count the selected row the search hides: %q", got)
	}
	if !strings.Contains(lines[lineWith(t, lines, "app")], "1 of 2 worktrees") {
		t.Errorf("repository header does not say a row is hidden: %q", lines[lineWith(t, lines, "app")])
	}
	press(a, 'd')
	if v := view(a); !strings.Contains(v, "fix/typo") || strings.Contains(v, "feature/login") {
		t.Errorf("remove does not act on the hidden selected row:\n%s", v)
	}
}

func TestKeyHelpOnNarrowScreen(t *testing.T) {
	app := searchApp()
	app.Update(tea.WindowSizeMsg{Width: 28, Height: 12})
	if !strings.Contains(view(app), "? more keys") {
		t.Error("missing hint for opening key help")
	}
	press(app, '?')
	if screen := view(app); !strings.Contains(screen, "↑/k") || !strings.Contains(screen, "? close") {
		t.Fatalf("cannot open key help:\n%s", screen)
	}
	for range 8 {
		press(app, tea.KeyDown)
	}
	if screen := view(app); !strings.Contains(screen, "quit") || strings.Count(screen, "\n") >= 12 {
		t.Errorf("last shortcut is not reachable within the screen:\n%s", screen)
	}
	press(app, '?')
	if !strings.Contains(view(app), "fix/typo") {
		t.Error("closing help did not restore the list")
	}
}

func TestRemovingAHiddenRowKeepsTheCursor(t *testing.T) {
	a, _ := removalApp(t)
	sized(a, "match-a", "/r", 30)
	sized(a, "match-b", "/r", 20)
	sized(a, "hidden", "/r", 10)
	press(a, tea.KeyDown)
	press(a, tea.KeyDown)
	press(a, ' ')
	typeText(a, "/match")
	press(a, tea.KeyEnter)
	if got := statusLine(plainLines(a)); !strings.HasPrefix(got, "/w/match-a ") {
		t.Fatalf("cursor shows %q, want /w/match-a", got)
	}

	press(a, 'd')
	settle(a, press(a, tea.KeyEnter))
	press(a, tea.KeyEscape)
	if got := statusLine(plainLines(a)); got != "/w/match-a" {
		t.Errorf("removing the hidden row moved the cursor to %q", got)
	}
}

func TestNavigationKeepsSelectionVisible(t *testing.T) {
	a := testApp()
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 8})
	for _, branch := range []string{"first", "second", "third"} {
		a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{ID: lopper.ID(branch), Branch: branch}}})
	}
	a.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	a.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	a.Update(tea.KeyPressMsg{Code: ' '})
	view := a.View().Content
	if !strings.Contains(view, "third") || !strings.Contains(view, "1 selected") || strings.Contains(view, "first") {
		t.Errorf("selected third row is not visible: %s", view)
	}
	a.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	a.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	view = a.View().Content
	if !strings.Contains(view, "first") || strings.Contains(view, "third") {
		t.Errorf("returning to first row did not scroll up: %s", view)
	}
	a.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 7})
	view = a.View().Content
	if !strings.Contains(view, "second") || strings.Contains(view, "first") || strings.Contains(view, "third") {
		t.Errorf("resize hid the current row: %s", view)
	}
}

func TestRowShowsFactsAndPathUnderRepository(t *testing.T) {
	a := testApp()
	repo := lopper.Repo{Path: "/home/me/code/app", DefaultBranch: "main"}
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{
		ID: "wt", Path: "/home/me/code/app/.claude/worktrees/fix-login-redirect", Branch: "fix/login", Repo: repo,
	}}})
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{
		ID: "deps", Path: "/home/me/code/api-deps", Branch: "chore/deps", Repo: lopper.Repo{Path: "/home/me/code/api"},
	}}})
	inspected(a, "wt", lopper.Facts{Dirty: new(3), UncheckedFiles: new(0), Unpushed: new(2), Merged: new(lopper.NotMerged)})

	a.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	lines := plainLines(a)
	i := lineWith(t, lines, "fix/login")
	if !strings.HasPrefix(strings.TrimSpace(lines[i-1]), filepath.FromSlash("app  ~/code ")) {
		t.Errorf("row is not under its repository header: %q", lines[i-1])
	}
	j := lineWith(t, lines, "chore/deps")
	if !strings.HasPrefix(strings.TrimSpace(lines[j-1]), filepath.FromSlash("api  ~/code ")) {
		t.Errorf("row of another repository is not under its own header: %q", lines[j-1])
	}
	if !strings.Contains(lines[i], "3 uncommitted · 2 unpushed") {
		t.Errorf("row under the cursor does not show its facts: %q", lines[i])
	}
	if got := statusLine(lines); got != filepath.FromSlash("~/code/app/.claude/worktrees/fix-login-redirect") {
		t.Errorf("status line does not show the path of the row under the cursor: %q", got)
	}

	a.Update(tea.WindowSizeMsg{Width: 30, Height: 20})
	lines = plainLines(a)
	if path := statusLine(lines); path != filepath.FromSlash("~/…/fix-login-redirect") {
		t.Errorf("narrow path does not keep whole trailing directories: %q", path)
	}
}

func TestLongPathsFitTheScreen(t *testing.T) {
	a := testApp()
	a.list = newList([]alias{{"/private/tmp", "tmp"}, {"/home/me", "~"}})
	scratch := "/private/tmp/claude-501/-Users-me-Documents-projects-workspace-cleaner--claude-worktrees-discovery/scratchpad"
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{
		ID: "c3", Path: scratch + "/lab/outside/c3", Branch: "c3-dotbare",
		Repo: lopper.Repo{Path: scratch + "/lab/proj/.bare"},
	}}})
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 20})

	lines := plainLines(a)
	for _, l := range lines {
		if w := ansi.StringWidth(l); w > 80 {
			t.Errorf("line is %d cells wide on an 80-cell screen: %q", w, l)
		}
	}
	i := lineWith(t, lines, "c3-dotbare")
	if !strings.HasPrefix(strings.TrimSpace(lines[i-1]), filepath.FromSlash("proj  tmp/…/")) {
		t.Errorf("bare repository header is not named after its project with a short path: %q", lines[i-1])
	}
	if path := statusLine(lines); path != filepath.FromSlash("tmp/…/scratchpad/lab/outside/c3") {
		t.Errorf("worktree path is not shortened by directories: %q", path)
	}
}

func TestRowShowsAllFactsOrCountsTheRest(t *testing.T) {
	a := testApp()
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{
		ID: "wt", Path: "/w/wt", Branch: "fix/login", State: lopper.StateUnconfirmed, Reason: "HEAD is missing",
	}}})
	inspected(a, "wt", lopper.Facts{Dirty: new(3), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF)})

	a.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	if row := plainLines(a)[lineWith(t, plainLines(a), "fix/login")]; !strings.Contains(row, "3 uncommitted · not confirmed by git · merged") {
		t.Errorf("wide row does not show every fact: %q", row)
	}
	a.Update(tea.WindowSizeMsg{Width: 50, Height: 20})
	if row := plainLines(a)[lineWith(t, plainLines(a), "fix/login")]; !strings.Contains(row, "3 uncommitted +2") {
		t.Errorf("narrow row does not lead with the work at stake and count the rest: %q", row)
	}
}

func TestNarrowRowShowsUncheckedFilesBeforeMerged(t *testing.T) {
	a := testApp()
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{
		ID: "wt", Path: "/w/wt", Branch: "fix/login",
	}}})
	inspected(a, "wt", lopper.Facts{Dirty: new(0), UncheckedFiles: new(2), Unpushed: new(0), Merged: new(lopper.MergedFF)})
	a.Update(tea.WindowSizeMsg{Width: 50, Height: 20})
	lines := plainLines(a)
	line := lines[lineWith(t, lines, "fix/login")]
	if !strings.Contains(line, "2 unchecked +1") {
		t.Errorf("narrow row hides the unchecked files: %q", line)
	}
}

func spinning(a *app) string { return strings.TrimSpace(a.spin.View()) }

func TestSizeSpinsOnlyWhileBeingMeasured(t *testing.T) {
	a := testApp()
	a.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	for _, id := range []string{"measuring", "unmeasurable"} {
		a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{ID: lopper.ID(id), Branch: id}}})
	}
	a.Update(eventMsg{ev: engine.FactsUpdated{ID: "measuring"}})
	a.Update(eventMsg{ev: engine.FactsUpdated{ID: "unmeasurable", Final: true}})

	lines := plainLines(a)
	if row := strings.TrimRight(lines[lineWith(t, lines, "measuring")], " "); !strings.HasSuffix(row, spinning(a)) {
		t.Errorf("size being measured does not show the spinner: %q", row)
	}
	if row := strings.TrimRight(lines[lineWith(t, lines, "unmeasurable")], " "); !strings.HasSuffix(row, "?") {
		t.Errorf("size that could not be measured does not show as unknown: %q", row)
	}
}

func TestNarrowScreenKeepsEveryLineWithinWidth(t *testing.T) {
	a := testApp()
	a.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	repo := lopper.Repo{Path: "/home/me/code/a-repository-with-a-long-name"}
	a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{
		ID: "wt", Path: repo.Path + "/.claude/worktrees/x", Branch: "feature/a-branch-name-longer-than-the-screen", Repo: repo,
	}}})
	inspected(a, "wt", lopper.Facts{Dirty: new(3), UncheckedFiles: new(0), Unpushed: new(2), Merged: new(lopper.NotMerged), SizeBytes: new(int64(1_200_000_000))})
	a.Update(tea.KeyPressMsg{Code: ' '})

	lines := plainLines(a)
	for _, l := range lines {
		if w := ansi.StringWidth(l); w > 40 {
			t.Errorf("line is %d cells wide on a 40-cell screen: %q", w, l)
		}
	}
	if row := lines[lineWith(t, lines, "feature/")]; !strings.Contains(row, "1.2 GB") || !strings.Contains(row, "3 un… +2") {
		t.Errorf("narrow row lost its facts or size: %q", row)
	}
}

func TestASelectsTheSafeRowsShownAndAgainClears(t *testing.T) {
	a := testApp()
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	found(a, "done", 0, clean())
	found(a, "old", 0, clean())
	found(a, "wip", 0, lopper.Facts{Dirty: new(1), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF)})

	typeText(a, "/done")
	press(a, tea.KeyEnter)
	press(a, 'a')
	press(a, tea.KeyEscape)
	if got := statusLine(plainLines(a)); !strings.Contains(got, "1 selected") {
		t.Errorf("a with only done shown does not select just done: %q", got)
	}

	press(a, 'a')
	if got := statusLine(plainLines(a)); !strings.Contains(got, "2 selected") {
		t.Errorf("a does not select done and old, leaving the dirty wip: %q", got)
	}

	press(a, 'a')
	if got := statusLine(plainLines(a)); strings.Contains(got, "selected") {
		t.Errorf("a with every safe row selected does not clear the selection: %q", got)
	}
}

func TestHeaderSumsTheSafeSizeAsItArrives(t *testing.T) {
	a := testApp()
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	for _, id := range []lopper.ID{"done", "old", "wip"} {
		a.Update(eventMsg{ev: engine.WorktreeFound{Worktree: lopper.Worktree{ID: id, Path: "/w/" + string(id), Branch: string(id), Repo: lopper.Repo{Path: "/r/app"}}}})
	}
	inspected(a, "done", clean())
	inspected(a, "old", clean())
	if h := plainLines(a)[1]; strings.Contains(h, "safe to free") {
		t.Errorf("header gives a size before any safe worktree is measured: %q", h)
	}

	measured := func(id lopper.ID, f lopper.Facts, size int64) {
		f.SizeBytes = &size
		inspected(a, id, f)
	}
	measured("done", clean(), 1_500_000_000)
	measured("wip", lopper.Facts{Dirty: new(1), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF)}, 9_000_000_000)
	if h := plainLines(a)[1]; !strings.HasSuffix(strings.TrimSpace(h), "1.5 GB safe to free") {
		t.Errorf("header does not end with the size of done alone: %q", h)
	}
	measured("old", clean(), 600_000_000)
	if h := plainLines(a)[1]; !strings.HasSuffix(strings.TrimSpace(h), "2.1 GB safe to free") {
		t.Errorf("header does not add old once it is measured: %q", h)
	}
}
