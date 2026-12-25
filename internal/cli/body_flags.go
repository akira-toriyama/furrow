package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// bodyFlags is the --body / --body-file pair `add`, `edit` and `epic add`
// share: --body carries the markdown ITSELF, --body-file names a file holding
// it, and either spelled "-" reads stdin (readTextArg's convention). Every
// command resolves the pair through text, so the two can never disagree about
// what a path-shaped value means.
type bodyFlags struct {
	body string
	file string
}

func (b *bodyFlags) register(cmd *cobra.Command, bodyUsage string) {
	cmd.Flags().StringVar(&b.body, "body", "", bodyUsage)
	cmd.Flags().StringVar(&b.file, "body-file", "", "read the body markdown from this file ('-' reads stdin); --body takes the markdown itself, never a path")
	cmd.MarkFlagsMutuallyExclusive("body", "body-file")
}

func (b *bodyFlags) given(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("body") || cmd.Flags().Changed("body-file")
}

// stdinFlag names the flag that will consume stdin, "" when neither does — a
// caller with another stdin reader (`add --stdin`, `--batch -`) refuses the
// combination before text reads anything.
func (b *bodyFlags) stdinFlag() string {
	switch {
	case b.body == "-":
		return "--body"
	case b.file == "-":
		return "--body-file"
	}
	return ""
}

// text resolves the pair to the body markdown ("" when neither flag was given).
// stdinFree is false when another reader owns stdin, so the refusal below never
// offers a stdin spelling that the same call would reject.
//
// A --body that names an existing file is refused (textSource.refusePath).
func (b *bodyFlags) text(cmd *cobra.Command, stdinFree bool) (string, error) {
	if flag := b.stdinFlag(); flag != "" {
		s, err := readTextArg(cmd, "-")
		if err != nil {
			return "", err
		}
		// The file spelling refuses an empty file; stdin refuses the same
		// (a default heading used to be written for an empty pipe).
		if strings.TrimSpace(s) == "" {
			return "", core.Validationf("", "%s -: stdin was empty; a body named as the body must carry one", flag)
		}
		return s, nil
	}
	if cmd.Flags().Changed("body-file") {
		return readBodyFile(b.file)
	}
	if cmd.Flags().Changed("body") && strings.TrimSpace(b.body) == "" {
		return "", core.Validationf("", "--body was given an empty value; pass the markdown, or drop the flag")
	}
	src := textSource{takes: "--body takes the markdown", noun: "body", file: "--body-file"}
	if stdinFree {
		src.stdin = "--body -"
	}
	if err := src.refusePath(b.body); err != nil {
		return "", err
	}
	return b.body, nil
}

// textSource is one argument that carries text itself, and the spellings beside
// it that read the text from somewhere else.
type textSource struct {
	takes string // the argument and what it takes, opening the refusal
	noun  string // what the text is stored as
	file  string // the flag that reads a file; "" when the command has none
	stdin string // the argument spelled to read stdin; "" when another reader owns stdin
}

// refusePath refuses a one-line text that names an existing file: the caller
// meant the file's contents, and exit 0 with the path as the whole text is the
// confident wrong answer (t-4x3c, t-72at — a recurring agent mistake). The
// escape for a text that really is that one line is stdin, which is never
// path-checked.
func (src textSource) refusePath(text string) error {
	if !namesFile(text) {
		return nil
	}
	path := strings.TrimSpace(text) // the name that resolved: a padded one opens nothing
	word := core.ShellQuote(path)
	var reads, candidates []string
	if src.file != "" {
		reads = append(reads, fmt.Sprintf("`%s %s`", src.file, word))
		candidates = append(candidates, src.file+" "+word)
	}
	if src.stdin != "" {
		reads = append(reads, fmt.Sprintf("`%s` with the file on stdin", src.stdin))
		candidates = append(candidates, src.stdin+" < "+word)
	}
	msg := fmt.Sprintf("%s itself, and %q is an existing file — to read it, pass %s", src.takes, path, strings.Join(reads, " or "))
	if src.stdin != "" {
		msg += fmt.Sprintf("; to store that one line as the %s, pass `%s` with the line on stdin", src.noun, src.stdin)
	}
	e := core.Validationf("", "%s", msg)
	e.Candidates = candidates
	return e
}

// readBodyFile reads the file --body-file names. A file with no text is exit 2
// like an unreadable one: the caller named a body, and seeding the default
// heading instead would hide that it never arrived.
func readBodyFile(path string) (string, error) {
	s, err := readFileArg("--body-file", path)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(s) == "" {
		return "", core.Validationf("", "--body-file: %q is empty; a file named as the body must carry one", path)
	}
	return s, nil
}

// readFileArg reads the file a file flag (--body-file, apply's --text-file,
// note's --file) names, whatever it holds; flag is the spelling the refusal
// names. A path that does not resolve is the operator's input: exit 2, not an
// internal failure (t-xypx). Whether an empty file is an answer is the
// caller's rule.
func readFileArg(flag, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", core.Validationf("", "%s was given an empty value; pass a path, or drop the flag", flag)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- the path is the caller's own file-flag argument, read once and never written
	if err != nil {
		return "", core.Validationf("", "%s: %v", flag, err)
	}
	return string(data), nil
}

// namesFile reports whether s is a single line that resolves to something
// readable as a file — a regular file, but also the /dev/fd/N a `<(cmd)`
// substitution leaves behind. A directory is not a body anyone could have
// meant to read, and a stat failure of any kind (absent, unreadable, too long
// to be a path) leaves s the literal markdown it was passed as.
func namesFile(s string) bool {
	s = strings.TrimSpace(s) // " notes.md " still names notes.md once the shell's padding is gone
	// "-" is stdin, even beside a file of that name.
	if s == "" || s == "-" || strings.Contains(s, "\n") {
		return false
	}
	fi, err := os.Stat(s)
	return err == nil && !fi.IsDir()
}
