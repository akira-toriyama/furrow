package cli

import (
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// Every example of every command parses against the tree it documents, in its
// Example or as an indented command line of its Long: the command resolves, its
// flags parse, its arity holds, every id in it has the board's real shape
// (prefix + 5 chars — a 4-char epic id resolves only as a prefix), and no
// example carries a literal `\n`. The lines are shell: a `# comment` tail is
// dropped, `&&`/`|` split them, redirections are skipped, and a `<placeholder>`
// stands for one word. A line of NDJSON in a heredoc is not shell, and `\n` is
// how it writes a line break.
func TestEveryExampleParses(t *testing.T) {
	initStore(t)
	idShape := regexp.MustCompile(`^[te]-[a-z0-9]+$`)
	inLong := regexp.MustCompile(`^  (furrow |\S.* \| furrow )`)
	placeholder := regexp.MustCompile(`<[a-z][^<>]*>`)
	var walk func(c *cobra.Command, path string)
	walk = func(c *cobra.Command, path string) {
		lines := strings.Split(c.Example, "\n")
		for line := range strings.SplitSeq(c.Long, "\n") {
			if inLong.MatchString(line) {
				lines = append(lines, line)
			}
		}
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "{") {
				continue
			}
			if strings.Contains(line, `\n`) {
				t.Errorf("%s: example carries a literal \\n: %s", path, line)
			}
			if i := strings.Index(line, " #"); i >= 0 {
				line = line[:i]
			}
			line = placeholder.ReplaceAllString(line, "0")
			for _, seg := range regexp.MustCompile(`\s*(&&|\|\||\|)\s*`).Split(line, -1) {
				words := shellWords(seg)
				if len(words) == 0 || words[0] != "furrow" {
					continue
				}
				args := dropRedirections(words[1:])
				// A fresh tree per example: flag state (Changed) would otherwise
				// leak from one example into the next one's Args hook.
				fresh := newRootCmd()
				cmd, rest, err := fresh.Find(args)
				if err != nil || cmd == fresh {
					t.Errorf("%s: example names no command: %s (%v)", path, seg, err)
					continue
				}
				if err := cmd.ParseFlags(rest); err != nil {
					t.Errorf("%s: flags do not parse: %s (%v)", path, seg, err)
					continue
				}
				positional := cmd.Flags().Args()
				if cmd.Args != nil {
					if err := cmd.Args(cmd, positional); err != nil {
						t.Errorf("%s: arity: %s (%v)", path, seg, err)
					}
				}
				for _, w := range args {
					if idShape.MatchString(w) && len(w) != 7 {
						t.Errorf("%s: id %q is not the board's shape (prefix + 5 chars): %s", path, w, seg)
					}
				}
			}
		}
		for _, sub := range c.Commands() {
			walk(sub, strings.TrimSpace(path+" "+sub.Name()))
		}
	}
	walk(newRootCmd(), "furrow")
}

// shellWords splits one shell segment on whitespace, honouring single and
// double quotes and $'…' (enough for help examples; no expansion).
func shellWords(s string) []string {
	var words []string
	var b strings.Builder
	in, escaped := false, false
	var quote rune
	for _, r := range s {
		switch {
		case escaped:
			b.WriteRune(r)
			escaped = false
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				b.WriteRune(r)
			}
		case r == '\\': // outside the quotes, as core.ShellQuote writes a quote
			in, escaped = true, true
		case r == '\'' || r == '"':
			quote = r
			in = true
		case r == ' ' || r == '\t':
			if in {
				words = append(words, b.String())
				b.Reset()
				in = false
			}
		default:
			b.WriteRune(r)
			in = true
		}
	}
	if in {
		words = append(words, b.String())
	}
	return words
}

// dropRedirections removes `< file`, `> file`, `2>/dev/null` style tokens.
func dropRedirections(args []string) []string {
	var out []string
	skip := false
	for _, a := range args {
		if skip {
			skip = false
			continue
		}
		if a == "<" || a == ">" || a == ">>" || a == "2>" {
			skip = true
			continue
		}
		if strings.HasPrefix(a, "<") || strings.HasPrefix(a, ">") || strings.HasPrefix(a, "2>") {
			continue
		}
		out = append(out, a)
	}
	return out
}

// The wording drifts the 2026-10 survey named, each pinned to the help it
// lives in.
func TestHelpWordingDrifts(t *testing.T) {
	initStore(t)
	cases := []struct {
		args    []string
		want    []string
		forbids []string
	}{
		{[]string{"stats", "--help"}, nil, []string{"closed −", "budget"}},
		{[]string{"ls", "--help"}, []string{"a chain ends at a dep in the other store"}, nil},
		{[]string{"epic", "--help"}, []string{"move", "done", "rm"}, []string{"deactivate"}},
		{[]string{"move", "--help"}, []string{"Out of it, a reopen, it clears `closed`"}, nil},
		{[]string{"next", "--help"}, []string{"--lanes REPLACES them for one call"}, []string{"widens"}},
		{[]string{"brief", "--help"}, []string{"brief never touches git"}, []string{"sync → next"}},
		{[]string{"edit", "--help"}, []string{"--body-file plan.md"}, []string{`# rewritten\n`}},
		{[]string{"rm", "--help"}, []string{"the preview and the delete are both exit 2 (kind"}, nil},
		{[]string{"add", "--help"}, []string{"dependency task id (repeatable; comma-separated)"}, nil},
		{[]string{"archive", "--help"}, []string{"apply the previewed write (without --yes the command only previews and writes nothing)"}, []string{"does not read archive/"}},
		// What a gate branches on, which no finding and no refusal says.
		{[]string{"lint", "--help"}, []string{"`--severity warn` is always exit 0", "stdout all the same. Warnings alone are exit 0"}, nil},
		{[]string{"doctor", "--help"}, []string{"Exit 1, kind `doctor-unhealthy`, means an error or a warn."}, nil},
		// sync-task-lane.yml reads the two apart by the report.
		{[]string{"apply", "--help"}, []string{"Any other non-zero exit is an apply with no report"}, nil},
		{[]string{"done", "--help"}, []string{"apply the previewed write (without --yes the command only previews and writes nothing)"}, nil},
	}
	for _, c := range cases {
		help := mustRun(t, c.args...)
		for _, w := range c.want {
			if !strings.Contains(help, w) {
				t.Errorf("%v lacks %q", c.args, w)
			}
		}
		for _, f := range c.forbids {
			if strings.Contains(help, f) {
				t.Errorf("%v still says %q", c.args, f)
			}
		}
	}
}
