package project

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// realDir resolves symlinks (macOS TempDir lives under a /var symlink) so
// paths compare equal to what git writes.
func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestNameFromConfig(t *testing.T) {
	root := realDir(t)
	projDir := mkdir(t, filepath.Join(root, "frosty-burnell-ed71e8"))
	cwd := mkdir(t, filepath.Join(root, "other"))
	write(t, filepath.Join(projDir, ConfigFile),
		"# cvox: the project name spoken in Claude Code voice notifications.\nproject: My App  \nlanguage: ja\n")
	write(t, filepath.Join(cwd, ConfigFile), "project: from-cwd\n")

	if got := Name(projDir, cwd); got != "My App" {
		t.Errorf("Name(projDir, cwd) = %q, want %q", got, "My App")
	}
	// No CLAUDE_PROJECT_DIR: the cwd's file is used.
	if got := Name("", cwd); got != "from-cwd" {
		t.Errorf("Name(\"\", cwd) = %q, want %q", got, "from-cwd")
	}
	// CLAUDE_PROJECT_DIR has no file: fall back to the cwd's.
	if got := Name(mkdir(t, filepath.Join(root, "empty")), cwd); got != "from-cwd" {
		t.Errorf("Name(empty, cwd) = %q, want %q", got, "from-cwd")
	}
}

func TestNameConfigFallsBack(t *testing.T) {
	cases := map[string]string{
		"empty file":      "",
		"empty project":   "project: \"\"\n",
		"blank project":   "project: '   '\n",
		"no project":      "language: ja\n",
		"invalid yaml":    "project: [unclosed\n",
		"list project":    "project: [a, b]\n",
		"map project":     "project: {a: b}\n",
		"not a mapping":   "- project\n",
		"tab indentation": "project:\n\t- x\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := mkdir(t, filepath.Join(realDir(t), "plain-dir"))
			write(t, filepath.Join(dir, ConfigFile), content)
			if got := Name(dir); got != "plain-dir" {
				t.Errorf("Name = %q, want %q", got, "plain-dir")
			}
		})
	}
}

func TestNameConfigScalarTypes(t *testing.T) {
	dir := realDir(t)
	write(t, filepath.Join(dir, ConfigFile), "project: 2048\n")
	if got := Name(dir); got != "2048" {
		t.Errorf("Name = %q, want %q", got, "2048")
	}
}

func TestNameMainCheckout(t *testing.T) {
	repo := mkdir(t, filepath.Join(realDir(t), "myrepo"))
	mkdir(t, filepath.Join(repo, ".git"))
	sub := mkdir(t, filepath.Join(repo, "pkg", "sub"))
	if got := Name(sub); got != "myrepo" {
		t.Errorf("Name(sub) = %q, want myrepo", got)
	}
	if got := Name(repo); got != "myrepo" {
		t.Errorf("Name(repo) = %q, want myrepo", got)
	}
}

// linkWorktree fakes `git worktree add`: the worktree's .git file points at
// <repoGitDir>/worktrees/<name>, whose commondir points back at repoGitDir.
func linkWorktree(t *testing.T, repoGitDir, wt string, relativeGitdir bool) {
	t.Helper()
	name := filepath.Base(wt)
	gitdir := filepath.Join(repoGitDir, "worktrees", name)
	write(t, filepath.Join(gitdir, "commondir"), "../..\n")
	ref := gitdir
	if relativeGitdir {
		r, err := filepath.Rel(wt, gitdir)
		if err != nil {
			t.Fatal(err)
		}
		ref = filepath.ToSlash(r)
	}
	write(t, filepath.Join(wt, ".git"), "gitdir: "+ref+"\n")
}

func TestNameLinkedWorktree(t *testing.T) {
	root := realDir(t)
	repo := mkdir(t, filepath.Join(root, "myrepo"))
	gitDir := mkdir(t, filepath.Join(repo, ".git"))

	// Claude Desktop puts worktrees inside the repository.
	desktop := mkdir(t, filepath.Join(repo, ".claude", "worktrees", "frosty-burnell-ed71e8"))
	linkWorktree(t, gitDir, desktop, false)
	if got := Name(desktop); got != "myrepo" {
		t.Errorf("Desktop worktree: Name = %q, want myrepo", got)
	}
	if got := Name(mkdir(t, filepath.Join(desktop, "src"))); got != "myrepo" {
		t.Errorf("Desktop worktree subdir: Name = %q, want myrepo", got)
	}

	// A sibling worktree with a relative gitdir (extensions.relativeWorktrees).
	sibling := mkdir(t, filepath.Join(root, "wt", "feature-x"))
	linkWorktree(t, gitDir, sibling, true)
	if got := Name(sibling); got != "myrepo" {
		t.Errorf("relative gitdir: Name = %q, want myrepo", got)
	}

	// A committed .cvox.yml checked out in the worktree still wins.
	write(t, filepath.Join(desktop, ConfigFile), "project: Spoken Name\n")
	if got := Name(desktop); got != "Spoken Name" {
		t.Errorf("config in worktree: Name = %q, want Spoken Name", got)
	}
}

func TestNameBareRepoWorktree(t *testing.T) {
	root := realDir(t)
	for bare, want := range map[string]string{
		"proj.git": "proj",
		".bare":    "container",
		"plain":    "plain",
	} {
		container := mkdir(t, filepath.Join(root, "container"))
		gitDir := mkdir(t, filepath.Join(container, bare))
		wt := mkdir(t, filepath.Join(root, "wts", bare, "main"))
		linkWorktree(t, gitDir, wt, false)
		if got := Name(wt); got != want {
			t.Errorf("bare %q: Name = %q, want %q", bare, got, want)
		}
	}
}

func TestNameSubmodule(t *testing.T) {
	// A submodule's .git file points into the superproject's modules dir,
	// which has no commondir: the submodule checkout is its own main one.
	root := realDir(t)
	super := mkdir(t, filepath.Join(root, "super"))
	modGit := mkdir(t, filepath.Join(super, ".git", "modules", "libfoo"))
	sub := mkdir(t, filepath.Join(super, "vendor", "libfoo"))
	write(t, filepath.Join(sub, ".git"), "gitdir: "+modGit+"\n")
	if got := Name(sub); got != "libfoo" {
		t.Errorf("Name = %q, want libfoo", got)
	}
}

func TestNameBrokenGitFile(t *testing.T) {
	// Garbage .git file or a gitdir that doesn't exist: fall back to the
	// directory name rather than guessing.
	root := realDir(t)
	a := mkdir(t, filepath.Join(root, "garbage"))
	write(t, filepath.Join(a, ".git"), "not a gitdir line\n")
	if got := Name(a); got != "garbage" {
		t.Errorf("garbage .git: Name = %q, want garbage", got)
	}
	b := mkdir(t, filepath.Join(root, "dangling"))
	write(t, filepath.Join(b, ".git"), "gitdir: /nonexistent/.git/worktrees/x\n")
	if got := Name(b); got != "dangling" {
		t.Errorf("dangling gitdir: Name = %q, want dangling", got)
	}
}

func TestNameNoGit(t *testing.T) {
	root := realDir(t)
	projDir := mkdir(t, filepath.Join(root, "proj"))
	cwd := mkdir(t, filepath.Join(root, "cwd"))
	if got := Name(projDir, cwd); got != "proj" {
		t.Errorf("Name = %q, want proj", got)
	}
	if got := Name("", cwd); got != "cwd" {
		t.Errorf("Name = %q, want cwd", got)
	}
	if got := Name(); got != "" {
		t.Errorf("Name() = %q, want empty", got)
	}
}

// TestNameRealGitWorktree checks the file layout assumptions against a real
// `git worktree add`. Skipped when git is not installed.
func TestNameRealGitWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := realDir(t)
	repo := mkdir(t, filepath.Join(root, "realrepo"))
	gitRun := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun(repo, "init", "-q")
	gitRun(repo, "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(repo, ".claude", "worktrees", "frosty-burnell-ed71e8")
	gitRun(repo, "worktree", "add", "-q", "-b", "wt", wt)
	if got := Name(wt); got != "realrepo" {
		t.Errorf("real worktree: Name = %q, want realrepo", got)
	}
	outside := filepath.Join(root, "elsewhere", "jolly-noether-1a2b3c")
	gitRun(repo, "worktree", "add", "-q", "-b", "wt2", outside)
	if got := Name(outside); got != "realrepo" {
		t.Errorf("real outside worktree: Name = %q, want realrepo", got)
	}
}
