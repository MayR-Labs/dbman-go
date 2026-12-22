package git

import (
	"os"
	"os/exec"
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

func TestIgnores(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git isn't installed")
	}
	dir := t.TempDir()
	if !Ignores(dir, ".env") {
		t.Error("outside a repository nothing can be committed")
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if Ignores(dir, ".env") {
		t.Error("nothing is ignored yet")
	}
	write(t, filepath.Join(dir, ".gitignore"), ".env*\n")
	if !Ignores(dir, ".env") {
		t.Error(".env* covers .env")
	}
}
