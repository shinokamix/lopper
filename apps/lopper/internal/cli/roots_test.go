package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestDefaultRoots(t *testing.T) {
	home := t.TempDir()
	temp := realDir(t, t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	t.Setenv("TEMP", temp)

	roots, err := defaultRoots()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) == 0 || roots[0] != home {
		t.Errorf("roots = %v, want %s first", roots, home)
	}
	if !slices.ContainsFunc(roots, func(root string) bool {
		rel, err := filepath.Rel(root, temp)
		return err == nil && filepath.IsLocal(rel)
	}) {
		t.Errorf("roots %v do not cover %s", roots, temp)
	}
}

func TestDefaultRootsWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if _, err := defaultRoots(); err == nil {
		t.Error("defaultRoots() succeeded without a home directory")
	}
}

func TestTempRoots(t *testing.T) {
	home := realDir(t, t.TempDir())
	out := realDir(t, t.TempDir())
	appTemp := filepath.Join(home, "AppData", "Local", "Temp")
	inHome := filepath.Join(home, "tmp")
	nested := filepath.Join(out, "sub")
	for _, dir := range []string{appTemp, inHome, nested} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	locked := filepath.Join(out, "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	// Windows ignores the mode bits, and root reads everything.
	unreadable := runtime.GOOS != "windows" && os.Geteuid() != 0
	link := filepath.Join(t.TempDir(), "link")
	// Symlinks need a privilege on Windows.
	linked := os.Symlink(out, link) == nil

	type testCase struct {
		name  string
		temps []string
		want  []string
	}
	cases := []testCase{
		{"outside home", []string{out}, []string{home, out}},
		{"unset or missing", []string{"", filepath.Join(out, "missing")}, []string{home}},
		{"reached from home", []string{inHome, appTemp}, []string{home}},
		{"inner first", []string{nested, out}, []string{home, out}},
		{"outer first", []string{out, nested}, []string{home, out}},
	}
	if unreadable {
		cases = append(cases, testCase{"unreadable", []string{locked}, []string{home}})
	}
	if linked {
		cases = append(cases, testCase{"one directory by two paths", []string{link, out}, []string{home, out}})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := withTemps([]string{home}, tc.temps); !slices.Equal(got, tc.want) {
				t.Errorf("withTemps() = %v, want %v", got, tc.want)
			}
		})
	}
}

// realDir resolves symlinks, since on macOS the temporary directory lies
// under /var, a link to /private/var.
func realDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestUnderMatchesARootSpelledInAnotherCase(t *testing.T) {
	dir := realDir(t, t.TempDir())
	wt := filepath.Join(dir, "CaseAgents", "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "caseagents")
	if _, err := os.Stat(root); err != nil {
		t.Skip("the file system tells names apart by case")
	}
	other := filepath.Join(dir, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	roots, err := statRoots([]string{root, other})
	if err != nil {
		t.Fatal(err)
	}
	if !under(roots[:1], wt) {
		t.Errorf("under([%s], %s) = false, want true: the root is the same folder", root, wt)
	}
	if under(roots[1:], wt) {
		t.Errorf("under reports %s under a folder that does not hold it", wt)
	}
}
