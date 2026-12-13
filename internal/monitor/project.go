package monitor

import (
	"os"
	"path/filepath"
	"strings"
)

// Project identifies the repository a chat works in. Git worktrees (Codex
// runs threads in its own worktrees) resolve to their main repository, so
// every chat on the same codebase shares a project.
type Project struct {
	Key  string // the repository's common git directory, or the directory itself
	Name string
	Root string // working tree root for display (the worktree for worktrees)
}

// resolveProject finds the project for dir by walking up to a .git entry.
func resolveProject(dir string) Project {
	if dir == "" {
		return Project{}
	}
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		gitPath := filepath.Join(d, ".git")
		fi, err := os.Stat(gitPath)
		if err == nil {
			common := gitPath
			if !fi.IsDir() {
				common = worktreeCommonDir(gitPath)
			}
			return Project{Key: common, Name: repoName(common), Root: d}
		}
		if parent := filepath.Dir(d); parent == d {
			break
		}
	}
	// Not in a repository: the directory itself is the project.
	return Project{Key: dir, Name: filepath.Base(dir), Root: dir}
}

// worktreeCommonDir follows a worktree's ".git" file ("gitdir: …") to the
// repository's common directory.
func worktreeCommonDir(gitFile string) string {
	b, err := os.ReadFile(gitFile)
	if err != nil {
		return gitFile
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return gitFile
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(filepath.Dir(gitFile), gitdir)
	}
	if c, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		common := strings.TrimSpace(string(c))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitdir, common)
		}
		return filepath.Clean(common)
	}
	return filepath.Clean(gitdir)
}

// repoName is "app" for /src/app/.git and for a bare /repos/app.git.
func repoName(common string) string {
	base := filepath.Base(common)
	if base == ".git" {
		return filepath.Base(filepath.Dir(common))
	}
	return strings.TrimSuffix(base, ".git")
}
