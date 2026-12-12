// Package testgit provides Git fixtures for tests in internal packages.
package testgit

import (
	"path/filepath"
	"strings"
	"testing"
)

// Configure isolates Git from the user's system and global configuration.
func Configure(t *testing.T) {
	t.Helper()
	config, err := filepath.Abs("../testdata/gitconfig")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", config)
}

// WorktreeList returns git worktree list --porcelain -z output, main first.
func WorktreeList(main string, linked []string) string {
	var out strings.Builder
	for _, path := range append([]string{main}, linked...) {
		out.WriteString("worktree " + path + "\x00HEAD 1\x00branch refs/heads/" + filepath.Base(path) + "\x00\x00")
	}
	return out.String()
}
