package tui

import (
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/shinokamix/lopper/apps/lopper/internal/engine"
	"github.com/shinokamix/lopper/apps/lopper/internal/lopper"
	"github.com/shinokamix/lopper/apps/lopper/internal/verdict"
)

var testNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func testApp() *app {
	app := newApp([]alias{{"/home/me", "~"}})
	app.now = func() time.Time { return testNow }
	return app
}

func press(a *app, code rune) tea.Cmd {
	_, cmd := a.Update(tea.KeyPressMsg{Code: code})
	return cmd
}

func settle(a *app, cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.QuitMsg:
		return true
	case tea.BatchMsg:
		for _, c := range msg {
			if settle(a, c) {
				return true
			}
		}
	case spinner.TickMsg, nil:
	default:
		_, next := a.Update(msg)
		return settle(a, next)
	}
	return false
}

func view(a *app) string { return ansi.Strip(a.View().Content) }

func plainLines(a *app) []string {
	return strings.Split(view(a), "\n")
}

func lineWith(t *testing.T, lines []string, s string) int {
	t.Helper()
	for i, l := range lines {
		if strings.Contains(l, s) {
			return i
		}
	}
	t.Fatalf("no line with %q in:\n%s", s, strings.Join(lines, "\n"))
	return 0
}

func statusLine(lines []string) string {
	return strings.TrimSpace(lines[len(lines)-2])
}

func clean() lopper.Facts {
	return lopper.Facts{Dirty: new(0), UncheckedFiles: new(0), Unpushed: new(0), Merged: new(lopper.MergedFF)}
}

func inspected(a *app, id lopper.ID, f lopper.Facts) {
	wt := a.store.byID[id].worktree
	a.Update(eventMsg{ev: engine.FactsUpdated{ID: id, Facts: f, Verdict: verdict.Of(wt, f)}})
}
