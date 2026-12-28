// The one thing app.Sync writes into the git directory: the rule that keeps
// git from merging a machine-written file line by line. Same contract as the
// rest of the adapter — which files those are is the caller's to say.

package gitrepo

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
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

// NoLineMerge makes git stop on every file under globs that both sides of a
// merge changed, where it would otherwise merge the two line by line: the
// attribute `-merge`, which leaves the file as the side merged INTO has it and
// reports a conflict (gitattributes(5), "Unset"). A rebase then hands each such
// file to its caller at every commit it replays, also where the two sides'
// lines do not touch.
//
// The rule goes into the repository's info/attributes, appended once under the
// comment why, and stays: it is the place git gives a rule of one clone, read
// by every linked worktree, and it outranks every .gitattributes. The other
// places a rule can be in do not hold through a rebase. A .gitattributes is
// read from the tree the rebase stands on — upstream's, then each replayed
// commit's — so a remote that lacks the line, or a commit that drops it, leaves
// the commits before it unguarded with nothing to say so. core.attributesFile
// given for the one command would replace the operator's own file of that name.
//
// What git answers afterwards is asked, not assumed (`git check-attr`): a rule
// written later into the same file can set `merge` again, and the lines are
// then appended once more, below it. A file that still answers otherwise is an
// error, since the caller would go on to a rebase that merges by line.
func (r *Repo) NoLineMerge(ctx context.Context, why string, globs ...FileGlob) error {
	if len(globs) == 0 {
		return nil
	}
	paths := r.gitPaths(ctx, "info/attributes")
	if paths == nil {
		return gitFailed("git rev-parse --git-path info/attributes: git did not name the file")
	}
	file := paths[0]
	lines := make([]string, len(globs))
	probes := make([]string, len(globs))
	for i, g := range globs {
		lines[i] = g.pattern() + " -merge"
		probes[i] = g.probe()
	}
	held, err := os.ReadFile(file) // #nosec G304 -- the path git names for the clone's attributes
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return noRule(file, "read", "readable", err)
	}
	if hasLines(string(held), lines) {
		if kept, _, err := r.mergeUnset(ctx, probes); err != nil || kept {
			return err
		}
	}
	block := "# " + why + "\n" + strings.Join(lines, "\n") + "\n"
	if len(held) > 0 && !strings.HasSuffix(string(held), "\n") {
		block = "\n" + block
	}
	if err := appendFile(file, block); err != nil {
		return noRule(file, "write", "writable", err)
	}
	kept, said, err := r.mergeUnset(ctx, probes)
	if err != nil {
		return err
	}
	if !kept {
		return gitFailed("git check-attr: %s gives the rule `-merge` for %s, and git still answers %s; something in that file "+
			"outranks the rule", file, strings.Join(probes, ", "), said)
	}
	return nil
}

// noRule is the error of an attributes file that could not be read, or could
// not be written (able is the word for what it has to be). The message has to
// carry the way on: nothing else tells the operator that a sync writes into the
// git directory. The pull has not begun, so the sync after the repair goes
// through.
func noRule(file, verb, able string, err error) *core.Error {
	// An *fs.PathError that names the file itself says the path a second time.
	var at *fs.PathError
	if errors.As(err, &at) && at.Path == file {
		err = at.Err
	}
	return gitFailed("cannot %s %s (%v): sync keeps a rule there that stops git's line-by-line merge of the files sync merges "+
		"itself, and pulls nothing without that rule. Make the file %s for this user, then re-run furrow sync", verb, file, err, able)
}

// hasLines reports whether text holds every one of lines as a line of its own.
func hasLines(text string, lines []string) bool {
	have := map[string]bool{}
	for _, l := range strings.Split(text, "\n") {
		have[strings.TrimSuffix(l, "\r")] = true
	}
	for _, l := range lines {
		if !have[l] {
			return false
		}
	}
	return true
}

// appendFile adds text to the end of the file at path, which it creates with
// its directory when there is none. O_APPEND, not a rewrite: two processes
// that add their lines at once both keep them.
func appendFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// #nosec G302 G304 -- git's own file inside the git directory, at the path git names, with the mode git gives it.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// mergeUnset reports whether git holds the attribute `merge` unset for every
// one of paths, and, when not, what it answers for the first that differs.
func (r *Repo) mergeUnset(ctx context.Context, paths []string) (unset bool, said string, err error) {
	out, stderr, err := runGitStdin(ctx, r.git, r.top, nulList(paths)+"\x00", "check-attr", "-z", "--stdin", "merge")
	if err != nil {
		return false, "", gitFailed("git check-attr: %s", whyFailed(stderr, err))
	}
	// "<path>", "merge", "<value>", each ended by a NUL.
	answers := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(answers) != 3*len(paths) {
		return false, "", gitFailed("git check-attr: %d answers for %d paths", len(answers)/3, len(paths))
	}
	for i := 0; i < len(answers); i += 3 {
		if answers[i+2] != "unset" {
			return false, "`merge: " + answers[i+2] + "` for " + answers[i], nil
		}
	}
	return true, "", nil
}
