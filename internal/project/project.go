// Package project resolves the name spoken for the {project} placeholder.
package project

import (
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ConfigFile is the optional project-level config file at the project root.
// Its only field is `project`, the name to speak.
const ConfigFile = ".cvox.yml"

// Name returns the project name for the {project} placeholder. dirs are the
// candidate directories in priority order (CLAUDE_PROJECT_DIR, then the hook's
// cwd); empty and repeated entries are skipped. The name is, in order:
//
//  1. `project` from the first ConfigFile found in dirs that sets it;
//  2. the directory name of the main repository, inferred from git metadata
//     (so a linked worktree such as a Claude Desktop worktree named
//     frosty-burnell-ed71e8 speaks its repository's name);
//  3. the name of the first directory.
//
// It only reads files and never starts a process. Every failure falls through
// to the next source.
func Name(dirs ...string) string {
	dirs = uniqueNonEmpty(dirs)
	for _, d := range dirs {
		if n := fromConfig(d); n != "" {
			return n
		}
	}
	for _, d := range dirs {
		if n := mainRepoName(d); n != "" {
			return n
		}
	}
	if len(dirs) > 0 {
		return dirName(dirs[0])
	}
	return ""
}

func uniqueNonEmpty(dirs []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		d = filepath.Clean(d)
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// fromConfig returns the trimmed `project` of dir's ConfigFile, or "" when the
// file is missing, unreadable, not valid YAML or doesn't set it. Other fields
// are ignored.
func fromConfig(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, ConfigFile))
	if err != nil {
		return ""
	}
	var c struct {
		Project string `yaml:"project"`
	}
	if yaml.Unmarshal(b, &c) != nil {
		return ""
	}
	return strings.TrimSpace(c.Project)
}

// mainRepoName walks up from dir to the nearest .git and returns the directory
// name of the main repository, or "" when dir is not inside a git checkout or
// the metadata can't be read.
//
//   - .git is a directory: dir's ancestor holding it is the main checkout.
//   - .git is a file ("gitdir: <path>"): a linked worktree or a submodule. A
//     linked worktree's gitdir (<repo>/.git/worktrees/<name>) holds a
//     commondir file pointing at the main repository's git dir; without one
//     (a submodule, a --separate-git-dir checkout) the checkout is itself the
//     main one.
func mainRepoName(dir string) string {
	for d := dir; ; {
		gitPath := filepath.Join(d, ".git")
		if fi, err := os.Stat(gitPath); err == nil {
			switch {
			case fi.IsDir():
				return dirName(d)
			case fi.Mode().IsRegular():
				return nameFromGitFile(d, gitPath)
			}
			return ""
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
}

// nameFromGitFile resolves the main repository name for the checkout at
// worktree whose .git file is gitFile.
func nameFromGitFile(worktree, gitFile string) string {
	b, err := os.ReadFile(gitFile)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	gitDir, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
	if !ok {
		return ""
	}
	gitDir = resolve(worktree, strings.TrimSpace(gitDir))

	c, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return dirName(worktree)
	}
	common := strings.TrimSpace(string(c))
	if common == "" {
		return dirName(worktree)
	}
	return repoNameFromGitDir(resolve(gitDir, common))
}

// repoNameFromGitDir names the repository owning the git dir: the parent of a
// ".git" directory, a bare "<name>.git" without its suffix, the parent of
// another hidden directory (such as ".bare"), or the directory itself.
func repoNameFromGitDir(gitDir string) string {
	base := filepath.Base(gitDir)
	switch {
	case base == ".git":
		return dirName(filepath.Dir(gitDir))
	case strings.HasSuffix(base, ".git") && len(base) > len(".git"):
		return strings.TrimSuffix(base, ".git")
	case strings.HasPrefix(base, "."):
		return dirName(filepath.Dir(gitDir))
	}
	return dirName(gitDir)
}

// resolve returns p as an absolute, cleaned path, relative paths being taken
// from base.
func resolve(base, p string) string {
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

// dirName returns the last element of dir, or "" for a root or empty path.
func dirName(dir string) string {
	n := filepath.Base(dir)
	if n == "." || n == string(filepath.Separator) || n == "/" || strings.HasSuffix(n, ":\\") {
		return ""
	}
	return n
}
