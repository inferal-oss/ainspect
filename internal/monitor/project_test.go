package monitor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveProject(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	// A normal checkout with a linked worktree elsewhere.
	app := filepath.Join(root, "src", "app")
	must(os.MkdirAll(filepath.Join(app, ".git", "worktrees", "feat"), 0o755))
	must(os.WriteFile(filepath.Join(app, ".git", "worktrees", "feat", "commondir"), []byte("../..\n"), 0o644))
	wt := filepath.Join(root, "worktrees", "feat")
	must(os.MkdirAll(filepath.Join(wt, "sub"), 0o755))
	must(os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(app, ".git", "worktrees", "feat")+"\n"), 0o644))
	// A bare repository's worktree, as Codex uses.
	bare := filepath.Join(root, "repos", "lib.git")
	must(os.MkdirAll(filepath.Join(bare, "worktrees", "w"), 0o755))
	must(os.WriteFile(filepath.Join(bare, "worktrees", "w", "commondir"), []byte("../..\n"), 0o644))
	bwt := filepath.Join(root, "wt2")
	must(os.MkdirAll(bwt, 0o755))
	must(os.WriteFile(filepath.Join(bwt, ".git"), []byte("gitdir: "+filepath.Join(bare, "worktrees", "w")+"\n"), 0o644))

	a := resolveProject(filepath.Join(app))
	b := resolveProject(filepath.Join(wt, "sub"))
	if a.Key != b.Key || a.Name != "app" || b.Root != wt {
		t.Fatalf("checkout %+v, worktree %+v", a, b)
	}
	if p := resolveProject(bwt); p.Name != "lib" || p.Key != filepath.Clean(bare) {
		t.Fatalf("bare worktree %+v", p)
	}
	plain := filepath.Join(root, "notes")
	must(os.MkdirAll(plain, 0o755))
	if p := resolveProject(plain); p.Name != "notes" {
		t.Fatalf("plain dir %+v", p)
	}
}
