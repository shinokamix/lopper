package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/shinokamix/lopper/apps/lopper/internal/engine"
)

func updatingApp(t *testing.T, install func(context.Context, string) error) (a *app, scans *int, putOff *[]string) {
	a = testApp()
	a.ctx = t.Context()
	scans, putOff = new(int), new([]string)
	a.scan = func(context.Context) <-chan engine.Event {
		*scans++
		ch := make(chan engine.Event)
		close(ch)
		return ch
	}
	a.start(Updates{
		Current: "v0.1.0", Latest: "v0.2.0", Repo: "https://github.com/shinokamix/lopper",
		Install:  install,
		Postpone: func(tag string) { *putOff = append(*putOff, "postpone "+tag) },
		Skip:     func(tag string) { *putOff = append(*putOff, "skip "+tag) },
	})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	return a, scans, putOff
}

func TestNewerReleaseIsOfferedBeforeTheScan(t *testing.T) {
	for _, tc := range []struct {
		key  rune
		want string
	}{
		{tea.KeyEscape, "postpone v0.2.0"},
		{'s', "skip v0.2.0"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			a, scans, putOff := updatingApp(t, nil)
			if *scans != 0 {
				t.Fatal("scan started while the update is offered")
			}

			settle(a, press(a, tc.key))
			if screen := view(a); *scans != 1 || strings.Contains(screen, "v0.2.0") {
				t.Errorf("did not go on to scan (%d scans):\n%s", *scans, screen)
			}
			if !slices.Equal(*putOff, []string{tc.want}) {
				t.Errorf("remembered %q, want %q", *putOff, tc.want)
			}
		})
	}
}

func TestOfferedReleaseIsInstalledWithEnter(t *testing.T) {
	var installed []string
	a, scans, _ := updatingApp(t, func(_ context.Context, tag string) error {
		installed = append(installed, tag)
		if len(installed) == 1 {
			return errors.New("download: connection reset")
		}
		return nil
	})

	screen := view(a)
	for _, want := range []string{"lopper v0.1.0 → v0.2.0", "https://github.com/shinokamix/lopper/releases/tag/v0.2.0", "enter update", "esc not now", "s skip this version"} {
		if !strings.Contains(screen, want) {
			t.Errorf("update screen lacks %q:\n%s", want, screen)
		}
	}
	settle(a, press(a, tea.KeyEnter))
	if screen := view(a); !strings.Contains(screen, "update failed: download: connection reset") || !strings.Contains(screen, "enter update") {
		t.Errorf("failed install is not shown with a way to retry:\n%s", screen)
	}
	settle(a, press(a, tea.KeyEnter))
	if len(installed) != 2 || installed[1] != "v0.2.0" {
		t.Fatalf("installed %q, want v0.2.0 again after the failure", installed)
	}
	if screen := view(a); !strings.Contains(screen, "Updated to lopper v0.2.0") || !strings.Contains(screen, "enter restart") || strings.Contains(screen, "failed") {
		t.Errorf("finished install is not shown:\n%s", screen)
	}
	if _, isQuit := press(a, tea.KeyEnter)().(tea.QuitMsg); !isQuit || !a.restart {
		t.Errorf("enter after the update did not quit to restart")
	}
	if *scans != 0 {
		t.Errorf("scan started though lopper restarts")
	}
}

type brokenTerminal struct{}

func (brokenTerminal) Read([]byte) (int, error) { return 0, errors.New("input/output error") }

func TestEndingWhileInstallingStopsIt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		input   io.Reader
		failure bool
	}{
		{"q", strings.NewReader("q"), false},
		{"terminal error", brokenTerminal{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			a, _, _ := updatingApp(t, func(ctx context.Context, _ string) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			})
			var cancel context.CancelFunc
			a.ctx, cancel = context.WithCancel(a.ctx)
			defer cancel()
			go a.install()()
			<-started
			if screen := view(a); !strings.Contains(screen, "installing…") || !strings.Contains(screen, "q quit") {
				t.Errorf("installing screen does not offer q:\n%s", screen)
			}
			done := make(chan error, 1)
			go func() { done <- a.run(cancel, tea.WithInput(tc.input), tea.WithOutput(io.Discard)) }()
			select {
			case err := <-done:
				if (err != nil) != tc.failure || a.restart {
					t.Errorf("TUI ended with %v, restart %v", err, a.restart)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the install went on after the TUI ended")
			}
		})
	}
}

func TestSmallScreenShowsPermissionErrorWithoutRetry(t *testing.T) {
	var tries int
	a, _, _ := updatingApp(t, func(context.Context, string) error {
		tries++
		return fmt.Errorf("cannot write to /usr/local/bin: open /usr/local/bin/.lopper-update-3141592: %w; run sudo lopper update", fs.ErrPermission)
	})
	check := func(height int, want ...string) {
		t.Helper()
		a.Update(tea.WindowSizeMsg{Width: 34, Height: height})
		lines := plainLines(a)
		if len(lines) > height {
			t.Errorf("%d lines on a %d-line screen", len(lines), height)
		}
		for _, line := range lines {
			if width := ansi.StringWidth(line); width > 34 {
				t.Errorf("line is %d cells wide on a 34-cell screen: %q", width, line)
			}
		}
		text := strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
		for _, label := range append(want, "esc not now", "s skip this version", "q quit") {
			if !strings.Contains(text, label) {
				t.Errorf("34×%d screen lacks %q: %s", height, label, text)
			}
		}
	}
	check(8, "enter update")
	settle(a, press(a, tea.KeyEnter))
	check(8, "update failed", "run sudo lopper update")
	settle(a, press(a, tea.KeyEnter))
	if tries != 1 || strings.Contains(view(a), "enter update") {
		t.Errorf("install without permission is offered again (%d tries)", tries)
	}
	check(6, "run sudo lopper update")
}

func TestInstallDroppedByQuitNeitherRunsNorHoldsExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _, _ := updatingApp(t, func(context.Context, string) error {
			t.Fatal("install ran after the TUI quit")
			return nil
		})
		cmd := a.install()
		a.installs.close()
		if msg := cmd(); msg != nil {
			t.Errorf("dropped install returned %v", msg)
		}
	})
}

func TestExitWaitsForRunningInstall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, finish := make(chan struct{}), make(chan struct{})
		a, _, _ := updatingApp(t, func(context.Context, string) error {
			close(started)
			<-finish
			return nil
		})
		go a.install()()
		<-started
		exited := false
		go func() {
			a.installs.close()
			exited = true
		}()
		synctest.Wait()
		if exited {
			t.Error("exit did not wait for the running install")
		}
		close(finish)
	})
}
