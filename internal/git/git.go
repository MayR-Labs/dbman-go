// Package git reads which branch a folder is on, straight from .git, so git
// itself doesn't have to be installed
package git

import (
	"os"
	"path/filepath"
	"strings"
)

// Branch returns the checked-out branch of the repository dir is in. It is
// empty outside a repository; a detached HEAD gives the short commit id.
func Branch(dir string) string {
	head, err := os.ReadFile(filepath.Join(gitDir(dir), "HEAD"))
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
