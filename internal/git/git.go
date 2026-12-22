// Package git reads which branch a folder is on, straight from .git, so git
// itself needn't be installed for that
package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Branch returns the checked-out branch of the repository dir is in. It is
// empty outside a repository; a detached HEAD gives the short commit id.
func Branch(dir string) string {
	g := gitDir(dir)
	if g == "" {
		return ""
	}
	head, err := os.ReadFile(filepath.Join(g, "HEAD"))
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(head))
	if ref, ok := strings.CutPrefix(s, "ref: "); ok {
		return strings.TrimPrefix(ref, "refs/heads/")
	}
	if len(s) >= 7 {
		return s[:7]
	}
	return ""
}

// Ignores reports whether git leaves a file out of commits. Outside a
// repository there is nothing to commit it to.
func Ignores(dir, file string) bool {
	if gitDir(dir) == "" {
		return true
	}
	return exec.Command("git", "-C", dir, "check-ignore", "-q", "--", file).Run() == nil
}

func gitDir(dir string) string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for {
		p := filepath.Join(dir, ".git")
		if st, err := os.Stat(p); err == nil {
			if st.IsDir() {
				return p
			}
			// a worktree or submodule: a file that says where the folder is
			b, err := os.ReadFile(p)
			if err != nil {
				return ""
			}
			to, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
			if !ok {
				return ""
			}
			if !filepath.IsAbs(to) {
				to = filepath.Join(dir, to)
			}
			return to
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}
