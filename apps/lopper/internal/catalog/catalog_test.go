package catalog

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
)

func TestRememberReplacesOnlyBelowRoots(t *testing.T) {
	dir := t.TempDir()
	c := Catalog{filepath.Join(dir, "cache", "repos.json")}
	code, other := filepath.Join(dir, "code"), filepath.Join(dir, "other")
	gone := filepath.Join(code, "gone", ".git")
	kept := filepath.Join(code, "kept", ".git")
	elsewhere := filepath.Join(other, "repo", ".git")
	if err := c.Remember([]string{dir}, []string{gone, kept, elsewhere}); err != nil {
		t.Fatal(err)
	}

	added := filepath.Join(code, "added", ".git")
	if err := c.Remember([]string{code}, []string{kept, added}); err != nil {
		t.Fatal(err)
	}

	want := []string{added, kept, elsewhere}
	slices.Sort(want)
	if got := c.Known(); !slices.Equal(got, want) {
		t.Errorf("Known() = %v, want %v", got, want)
	}
}

func TestKnownIgnoresUnusableFile(t *testing.T) {
	for name, content := range map[string]string{
		"damaged":       `{"version": 1, "places": [`,
		"other version": `{"version": 2, "places": ["/repo/.git"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "repos.json")
			c := Catalog{path}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := c.Known(); got != nil {
				t.Errorf("Known() = %v, want none", got)
			}
			place := filepath.Join(dir, ".git")
			if err := c.Remember(nil, []string{place}); err != nil {
				t.Fatal(err)
			}
			if got := c.Known(); !slices.Equal(got, []string{place}) {
				t.Errorf("Known() = %v after Remember, want [%s]", got, place)
			}
		})
	}
}

func TestRememberConcurrentWritersKeepAllPlaces(t *testing.T) {
	dir := t.TempDir()
	c := Catalog{filepath.Join(dir, "cache", "repos.json")}
	const n = 32
	start := make(chan struct{})
	want := make([]string, 0, n)
	var wg sync.WaitGroup
	for i := range n {
		place := filepath.Join(dir, "repo-"+strconv.Itoa(i), ".git")
		want = append(want, place)
		wg.Go(func() {
			<-start
			if err := c.Remember(nil, []string{place}); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()

	slices.Sort(want)
	if got := c.Known(); !slices.Equal(got, want) {
		t.Fatalf("Known() = %v, want %v", got, want)
	}
}
