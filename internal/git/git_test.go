package git

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBranch(t *testing.T) {
	dir := t.TempDir()
	if b := Branch(dir); b != "" {
		t.Skipf("the temporary folder is itself in a repository (%s)", b)
	}
	write(t, filepath.Join(dir, "repo", ".git", "HEAD"), "ref: refs/heads/feature/pay\n")
	write(t, filepath.Join(dir, "repo", "src", "x"), "")
	write(t, filepath.Join(dir, "repo", ".git", "worktrees", "w", "HEAD"), "ref: refs/heads/other\n")
	write(t, filepath.Join(dir, "w", ".git"), "gitdir: ../repo/.git/worktrees/w\n")
	write(t, filepath.Join(dir, "detached", ".git", "HEAD"), "0123456789abcdef0123456789abcdef01234567\n")
	for d, want := range map[string]string{"repo": "feature/pay", "repo/src": "feature/pay", "w": "other", "detached": "0123456"} {
		if got := Branch(filepath.Join(dir, d)); got != want {
			t.Errorf("%s: got %q, want %q", d, got, want)
		}
	}
}
