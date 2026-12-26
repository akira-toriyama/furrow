package app

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// Board-scope repo derivation (repo = "auto"): turn the enclosing checkout into
// an owner/repo identifier by FILE READS ONLY — no git subprocess. The chain is
// origin URL -> ghq-style path -> nothing (the scope stays empty and add
// creates drafts). The invariant this file guards: every
// value it returns is owner/repo-shaped (core.IsRepoShaped) — a bare directory
// name is NEVER derived, so it can never be written into a task's repos.

// deriveScopeRepo turns a board's/pointer's repo mode into the actual scope
// repo: "auto" -> derive from the nearest enclosing git repo (empty when it
// fails), "" -> no scope, a literal owner/repo -> itself. A
// literal that is not owner/repo-shaped is ignored with a warning
// (clamp-don't-reject; the bare-name invariant holds at the entrance, the
// `furrow lint` shape warn is only a backstop).
//
// declare is the arm's own way to name the repo where the scope is declared
// ("" = the arm has no file to edit: FURROW_BOARD). A failed "auto" names all
// the exits — per task, the checkout's origin, the declaration — because -r
// alone left every later add drafting (t-368k).
//
// The two failures are said at different moments. A checkout with no usable
// origin is a fault to repair, so it is warn, and every command says it. A
// directory outside every git repo is a place to work from — an agent-team lead
// sits above all its checkouts — so nothing is wrong until an add drafts there:
// it comes back as draftExits, which only UnscopedDraftNote says. As a
// warn it was 290 characters beside every read (t-yjn3). It names startDir,
// because a pointer's is the directory of the file, not the cwd.
func deriveScopeRepo(mode, startDir, declare string) (repo string, warn []string, draftExits string) {
	exits := func(first ...string) string {
		if declare != "" {
			first = append(first, declare)
		}
		return orJoin(first)
	}
	switch mode {
	case "auto":
		dir, ok := nearestGitDir(startDir)
		if !ok {
			return "", nil, "no git repo encloses " + startDir + " — " + exits("pass -r <owner/repo>")
		}
		if r, ok := repoOfGitDir(dir); ok {
			return r, nil, ""
		}
		return "", []string{fmt.Sprintf("furrow: cannot derive owner/repo for %s (no usable origin URL or ghq-style path); new tasks are drafts — %s", dir, exits("pass -r <owner/repo>", "give the checkout an origin remote"))}, ""
	case "":
		return "", nil, ""
	default:
		if usableRepoMode(mode) {
			return mode, nil, ""
		}
		return "", []string{fmt.Sprintf("furrow: board repo %q is not owner/repo-shaped; ignoring it (use \"auto\", \"\", or owner/repo)", mode)}, ""
	}
}

// usableRepoMode reports whether mode is one of the three deriveScopeRepo takes.
func usableRepoMode(mode string) bool {
	return mode == "auto" || mode == "" || core.IsRepoShaped(mode)
}

// userRepoWarnings names every [[board]] of the user config at path whose repo
// deriveScopeRepo would ignore. It is the user config's defaultRepoWarning: the
// check needs core.IsRepoShaped, so config.LoadGlobal cannot make it, and
// `config set --user repo nope` was exit 0 while `doctor` called the machine
// healthy. The value comes first because `config set` tells one warning from
// another by the first thing it quotes (warningSubject).
func userRepoWarnings(global *config.Global, path string) []string {
	var warn []string
	for _, e := range global.Entries {
		if !usableRepoMode(e.Repo) {
			at := path
			if e.RepoLine > 0 {
				at = fmt.Sprintf("%s:%d", path, e.RepoLine)
			}
			warn = append(warn, fmt.Sprintf("%s: repo %q of [[board]] %q is not owner/repo-shaped; ignored (write \"auto\", \"\", or owner/repo)", at, e.Repo, e.Path))
		}
	}
	return warn
}

// repoOfGitDir derives owner/repo for a directory that IS a checkout root:
// the origin URL first, the ghq-style path as the fallback.
func repoOfGitDir(gitDir string) (string, bool) {
	if r, ok := originRepo(gitDir); ok {
		return r, true
	}
	return ghqRepo(gitDir)
}

// nearestGitDir walks up from startDir looking for a directory holding a `.git`
// entry (a dir for a normal repo, a file for a worktree/submodule). Returns
// ("", false) when no git repo encloses startDir.
func nearestGitDir(startDir string) (string, bool) {
	return walkUp(startDir, func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, ".git")) // a dir, or a worktree's gitdir file
		return err == nil
	})
}

// originRepo derives owner/repo from repoDir's git config: locate the config
// file (worktree-aware), take the FIRST url of [remote "origin"], parse it.
func originRepo(repoDir string) (string, bool) {
	cfg, ok := gitConfigPath(repoDir)
	if !ok {
		return "", false
	}
	// #nosec G304 -- cfg is a git config path resolved from repoDir (cwd),
	// read only to derive owner/repo; not attacker-supplied.
	data, err := os.ReadFile(cfg)
	if err != nil {
		return "", false
	}
	u, ok := originURL(string(data))
	if !ok {
		return "", false
	}
	return parseGitURL(u)
}

// gitConfigPath resolves repoDir's SHARED git config file. A `.git` directory
// holds it directly. A worktree's lives in the shared .git its `commondir`
// names — this is what makes a worktree named `chord-fix-y` still derive
// akira-toriyama/chord. A submodule gitdir has no commondir and carries its
// own config, which is the right one to read.
func gitConfigPath(repoDir string) (string, bool) {
	gitdir, common, ok := gitDirs(repoDir)
	if !ok {
		return "", false
	}
	if common != "" {
		return filepath.Join(common, "config"), true
	}
	return filepath.Join(gitdir, "config"), true
}

// gitDirs reads repoDir's `.git` entry without running git. gitdir is the
// `.git` directory itself, or the target of a `.git` FILE's `gitdir: <path>`
// redirect (a linked worktree or a submodule). common is the shared .git a
// linked worktree's `commondir` file points back to, and "" for everything
// else — so common != "" is the test for "repoDir is a linked worktree".
func gitDirs(repoDir string) (gitdir, common string, ok bool) {
	gitPath := filepath.Join(repoDir, ".git")
	fi, err := os.Stat(gitPath)
	if err != nil {
		return "", "", false
	}
	if fi.IsDir() {
		return gitPath, "", true
	}
	// #nosec G304 -- gitPath is repoDir/.git (a git-managed pointer file), read
	// to follow the worktree gitdir redirect; not attacker-supplied.
	data, err := os.ReadFile(gitPath)
	if err != nil {
		return "", "", false
	}
	first, _, _ := strings.Cut(string(data), "\n")
	target, found := strings.CutPrefix(strings.TrimSpace(first), "gitdir:")
	if !found {
		return "", "", false
	}
	gitdir = strings.TrimSpace(target)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(repoDir, gitdir)
	}
	// #nosec G304 -- gitdir comes from the .git pointer file above; reading its
	// commondir follows git's own worktree layout, not attacker-supplied input.
	if cd, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		common = strings.TrimSpace(string(cd))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitdir, common)
		}
		return gitdir, filepath.Clean(common), true
	}
	return gitdir, "", true
}

// originURL extracts the FIRST `url` value of [remote "origin"] from git-config
// text, parsed as section-aware INI. Only that one line counts: never
// `pushurl`, never a second `url` line (a real-world config carried a foreign
// repo's URL as the second url), never another remote's url.
func originURL(data string) (string, bool) {
	inOrigin := false
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inOrigin = isOriginHeader(line)
			continue
		}
		if !inOrigin {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "url") {
			continue
		}
		// The first url line is authoritative even if unusable — falling
		// through to a second line is exactly the misattribution this guards.
		return gitConfigValue(v), true
	}
	return "", false
}

// isOriginHeader reports whether a trimmed `[...]` line opens [remote "origin"]
// (section name case-insensitive, subsection exact — git's own rule).
func isOriginHeader(line string) bool {
	if !strings.HasSuffix(line, "]") {
		return false
	}
	name, sub, ok := strings.Cut(strings.TrimSpace(line[1:len(line)-1]), " ")
	return ok && strings.EqualFold(name, "remote") && strings.TrimSpace(sub) == `"origin"`
}

// gitConfigValue trims a git-config value: surrounding quotes are stripped, an
// unquoted value ends at a `#`/`;` comment.
func gitConfigValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && strings.HasPrefix(v, `"`) && strings.HasSuffix(v, `"`) {
		return v[1 : len(v)-1]
	}
	if i := strings.IndexAny(v, "#;"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}

// parseGitURL turns a git remote URL into owner/repo. Supported forms: scp-like
// (git@github.com:o/r.git), ssh://, git+ssh://, git://, and http(s):// — each
// with or without the .git suffix. Anything whose path is not exactly
// owner/repo-shaped (e.g. a host-less local path, or a forge with nested
// groups) is ok=false, and the caller falls through the derivation chain.
func parseGitURL(u string) (string, bool) {
	u = strings.TrimSpace(u)
	var path string
	if _, rest, ok := strings.Cut(u, "://"); ok {
		_, path, ok = strings.Cut(rest, "/") // drop [user@]host[:port]
		if !ok {
			return "", false
		}
	} else if _, p, ok := strings.Cut(u, ":"); ok {
		path = p // scp-like [user@]host:path
	} else {
		return "", false
	}
	path = strings.TrimPrefix(path, "/")
	path = strings.TrimSuffix(path, "/")
	path = strings.TrimSuffix(path, ".git")
	if !core.IsRepoShaped(path) {
		return "", false
	}
	return path, true
}

// ghqRepo derives owner/repo from a ghq-style path: <host>/<owner>/<repo>
// with <repo> the checkout itself (e.g. ~/src/github.com/me/proj). This is
// the fallback for a checkout with no usable origin (typically a repo not
// pushed yet), keeping the owner/repo invariant without a network guess.
//
// The host is looked for in ONE place, two levels above the checkout. It used
// to be looked for at every ancestor, and the pair after the nearest dotted
// one was returned whatever it named: …/x.y/ws/me/lo filed its tasks under
// "ws/me", two directories that are not the checkout, with no warning — and
// any dotted ancestor does it, a `mktemp -d` directory included (t-368k).
func ghqRepo(repoDir string) (string, bool) {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(repoDir)), "/")
	n := len(parts)
	if n < 3 || !hostLikeRe.MatchString(parts[n-3]) {
		return "", false
	}
	if cand := parts[n-2] + "/" + parts[n-1]; core.IsRepoShaped(cand) {
		return cand, true
	}
	return "", false
}

// hostLikeRe matches a plausible forge host path component (github.com,
// gitlab.example-org.io, …): dotted DNS labels, nothing more exotic.
var hostLikeRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*(\.[A-Za-z0-9][A-Za-z0-9-]*)+$`)
