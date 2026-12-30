// The rule app.Sync runs its own rebase under: git is to merge no
// machine-written file line by line there. Same contract as the rest of the
// adapter — which files those are is the caller's to say.

package gitrepo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// FileGlob names the files of one directory for a git attribute: Dir is the
// directory relative to the work-tree toplevel, taken literally, and Name a
// glob for the file's own name ("*.json"), which matches no deeper directory.
type FileGlob struct{ Dir, Name string }

// pattern is the glob as a line of an attributes file starts with it: anchored
// at the toplevel, Dir's own glob characters escaped, and the whole in git's C
// quoting, which a blank or a leading `#` in Dir needs and nothing is harmed by.
func (g FileGlob) pattern() string {
	dir := strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(g.Dir)
	var quoted strings.Builder
	quoted.WriteByte('"')
	for _, c := range []byte("/" + dir + "/" + g.Name) {
		switch {
		case c == '"' || c == '\\':
			quoted.WriteByte('\\')
			quoted.WriteByte(c)
		case c < 0x20 || c == 0x7f:
			quoted.WriteString(`\` + string([]byte{'0' + c>>6, '0' + c>>3&7, '0' + c&7}))
		default:
			quoted.WriteByte(c)
		}
	}
	quoted.WriteByte('"')
	return quoted.String()
}

// probe is a path the glob matches, for asking git what it would do there.
func (g FileGlob) probe() string {
	return g.Dir + "/" + strings.ReplaceAll(g.Name, "*", "x")
}

// NoLineMerge is the rule one rebase runs under (Repo.NoLineMerge): the file
// its git commands read the rule from. nil is no rule, git as it is.
type NoLineMerge struct{ file string }

// config is what a git command carries ahead of its name to run under the
// rule.
func (n *NoLineMerge) config() []string {
	if n == nil {
		return nil
	}
	return []string{"-c", "core.attributesFile=" + n.file}
}

// Close ends the rule: its file is removed. A rebase the rule's holder left
// midway goes on as git's own from there.
func (n *NoLineMerge) Close() {
	if n != nil {
		_ = os.Remove(n.file)
	}
}

// NoLineMerge makes the rule that has a rebase onto the commit onto stop on
// every file under globs that both sides changed, where git would otherwise
// merge the two line by line: the attribute `-merge`, which leaves the file as
// the side merged INTO has it and reports a conflict (gitattributes(5),
// "Unset"). The rebase commands that are given the rule (RebaseUpstream,
// ContinueRebase, SkipRebase) then hand each such file to their caller at every
// commit they replay, also where the two sides' lines do not touch. The caller
// closes the rule when its rebase is over.
//
// The rule holds for those commands alone, and nothing of it stays in the
// clone. A rule the clone kept (info/attributes) also met the operator's own
// `git pull --rebase`: the file it stopped on held upstream's text whole, with
// no conflict markers, and `git add` there dropped what this checkout had
// written to it, where git's own stop leaves markers that no reader takes for a
// shard (t-z812's review). The other place a rule can be in does not hold
// through a rebase. A .gitattributes is read from the tree the rebase stands on
// — upstream's, then each replayed commit's — so a remote that lacks the line
// leaves every commit unguarded with nothing to say so.
//
// What carries it is core.attributesFile, set for the one command: the
// operator's own file of that name, which the setting replaces, is copied into
// the rule's, above the rule's lines. Both places above are read after it and
// outrank it. So git is asked what it answers at onto, the tree the rebase
// replays the commits in (`git check-attr --source`), and a rule there that
// sets `merge` for one of the files is an error: the caller would go on to a
// rebase that merges by line. Three rules pass unseen. One that a commit being
// replayed adds holds for the commits after it. One in a .gitattributes that
// git does not track is in no commit, and the rebase reads it from the working
// tree all the same (a sync under git 2.56.1, 2026-12-28: it merged a list by
// line). And a git older than 2.40 has no `--source` to be asked with.
func (r *Repo) NoLineMerge(ctx context.Context, onto string, globs ...FileGlob) (*NoLineMerge, error) {
	if len(globs) == 0 {
		return nil, nil
	}
	var text strings.Builder
	// What git cannot read there holds no rule for git either.
	if own, err := os.ReadFile(r.ownAttributesFile(ctx)); err == nil && len(own) > 0 {
		text.Write(own)
		if own[len(own)-1] != '\n' {
			text.WriteByte('\n')
		}
	}
	text.WriteString("# furrow sync, for the git commands of one rebase: git is not to merge these files line by line.\n")
	probes := make([]string, len(globs))
	for i, g := range globs {
		text.WriteString(g.pattern() + " -merge\n")
		probes[i] = g.probe()
	}
	rule, err := writeRule(text.String())
	if err != nil {
		return nil, gitFailed("cannot write the rule that keeps git's rebase from merging line by line the files sync merges itself "+
			"(%v): sync pulls nothing without it. Make %s writable for this user, then re-run %s", err, os.TempDir(), r.Again)
	}
	if err := r.unsetAt(ctx, rule, onto, globs, probes); err != nil {
		rule.Close()
		return nil, err
	}
	return rule, nil
}

// writeRule puts text into a file of its own, outside the repository: a rule
// that is one process's leaves nothing in the clone when the process dies.
func writeRule(text string) (*NoLineMerge, error) {
	f, err := os.CreateTemp("", "furrow-sync-attributes-*")
	if err != nil {
		return nil, err
	}
	rule := &NoLineMerge{file: f.Name()}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		rule.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		rule.Close()
		return nil, err
	}
	return rule, nil
}

// ownAttributesFile is the file git reads the operator's own attributes from:
// core.attributesFile where a config sets it, and else git's default,
// $XDG_CONFIG_HOME/git/attributes, with $HOME/.config for an XDG_CONFIG_HOME
// that is unset or empty (git-config(1)). "" when there is none to name.
func (r *Repo) ownAttributesFile(ctx context.Context) string {
	if out, _, err := runGit(ctx, r.git, r.top, "config", "--type=path", "--get", "core.attributesFile"); err == nil {
		file := strings.TrimRight(out, "\r\n")
		if file != "" && !filepath.IsAbs(file) {
			file = filepath.Join(r.top, file) // git opens it from the toplevel
		}
		return file
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "git", "attributes")
	}
	home := os.Getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "git", "attributes")
}

// unsetAt reports as an error a file of probes, one per glob, for which git
// under rule does not hold the attribute `merge` unset in the tree of rev.
func (r *Repo) unsetAt(ctx context.Context, rule *NoLineMerge, rev string, globs []FileGlob, probes []string) error {
	args := append(rule.config(), "check-attr", "--source="+rev, "-z", "--stdin", "merge")
	out, stderr, err := runGitStdin(ctx, r.git, r.top, nulList(probes)+"\x00", args...)
	if err != nil {
		// git's exit for an option it does not know: `--source`, before 2.40.
		if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == 129 {
			return nil
		}
		return gitFailed("git check-attr: %s", whyFailed(stderr, err))
	}
	// "<path>", "merge", "<value>", each ended by a NUL.
	answers := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(answers) != 3*len(probes) {
		return gitFailed("git check-attr: %d answers for %d paths", len(answers)/3, len(probes))
	}
	for i, g := range globs {
		if said := answers[3*i+2]; said != "unset" {
			info := "the repository's info/attributes"
			if paths := r.gitPaths(ctx, "info/attributes"); paths != nil {
				info = paths[0]
			}
			return gitFailed("git check-attr: the attribute `merge` is `%s` for %s/%s in %s, the commit this sync rebases onto, "+
				"so git would merge those files line by line there, and sync merges them itself. A rule in a .gitattributes of that "+
				"commit, or in %s, outranks the one sync gives git. Remove that rule, or narrow it to leave those files out. One "+
				"in a .gitattributes has to be gone upstream: commit its removal and push that with git itself. Then re-run "+
				"%s", said, g.Dir, g.Name, abbreviated(rev), info, r.Again)
		}
	}
	return nil
}

// abbreviated is rev at the length git prints a commit id in a hint, where
// rev is a whole one.
func abbreviated(rev string) string {
	if len(rev) < 40 || strings.Trim(rev, "0123456789abcdef") != "" {
		return rev
	}
	return rev[:12]
}
