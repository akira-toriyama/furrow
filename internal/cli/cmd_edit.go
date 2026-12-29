package cli

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

func newEditCmd() *cobra.Command {
	var body bodyFlags
	var section sectionWrite
	var replace string
	cmd := &cobra.Command{
		Use:   "edit <id>",
		Short: "Edit a task's or an epic's body: all, one section, or some strings",
		Long: "Edit the body of a task or an epic: the whole, one section, or some strings.\n" +
			"\n" +
			"  furrow edit t-k3m9p --body-file plan.md         # replace the whole body\n" +
			"  furrow show t-k3m9p --section Plan > plan.md    # read one section, edit it,\n" +
			"  furrow edit t-k3m9p --section Plan --body-file plan.md   # and write it back\n" +
			"  furrow edit t-k3m9p                             # open it in an editor\n" +
			"  furrow edit t-k3m9p --replace - <<'EOF'    # quote EOF, else $ and ` expand\n" +
			"  {\"old\": \"| port | open |\", \"new\": \"| port | closed |\"}\n" +
			"  {\"old\": \"Next: measure.\\n\", \"new\": \"Next: write it up.\\n\\nMeasured twice.\\n\"}\n" +
			"  EOF\n" +
			"\n" +
			"To add a paragraph, use `furrow note <id>`, which leaves the rest as it is.\n" +
			"\n" +
			"--body is the markdown itself, --body-file is a file that holds it, and `-`\n" +
			"reads stdin for either. The write advances `updated`. A body that reads so\n" +
			"already is not written: the line says `unchanged <id>`, and --json leaves out\n" +
			"`replaced_bytes`, the bytes written.\n" +
			"\n" +
			"--section <heading> replaces one section, with the ones below it: what\n" +
			"`furrow show <id> --section <heading>` prints. The new text may open with the\n" +
			"section's heading, reworded or not. Without one, the heading stays. A heading\n" +
			"that the body does not have (kind section-not-found) or has several times\n" +
			"(section-ambiguous) is exit 2, with the headings in candidates. The start of a\n" +
			"heading will do, so read which one it reached: `edited <id> in ## <heading>`, or\n" +
			"`section` in JSON.\n" +
			"\n" +
			"--replace <file|-> leaves every other byte of the body. It reads NDJSON, one\n" +
			"{\"old\": \"<text>\", \"new\": \"<text>\"} a line, with a line break as \\n and a\n" +
			"backslash as \\\\. An empty `new` takes the text out. The replacements are made\n" +
			"in line order, and each `old` has to be in exactly one place of the body as it\n" +
			"then stands. When one cannot be made, none is: exit 2, and the message says\n" +
			"which and why. One that is in the body already is refused as a rule, but not\n" +
			"always: after a lost answer, read the body before you run it again. --json has\n" +
			"`replacements`, how many were made.\n" +
			"\n" +
			"--expect-updated: a new body or section takes out what others wrote there after\n" +
			"you read it. Pass the `updated` that `furrow show <id> --json` gave with the\n" +
			"body, and a task or epic written since is refused: exit 2, kind `stale-read`,\n" +
			"nothing written. It does not see a hand edit of the body file, or a write in the\n" +
			"same second. --replace reads the body as it writes, so it does not need the\n" +
			"flag. No other command undoes what another writer made, so none takes it.\n" +
			"\n" +
			"Another clone's write is not seen until `furrow sync` brings it here. The sync\n" +
			"where the two writes meet merges the body line by line and keeps both sides'\n" +
			"lines, so a section that both rewrote then holds both versions. Run `furrow\n" +
			"sync` before the read, and read the body again after the sync that follows the\n" +
			"write.\n" +
			"\n" +
			"With no flag, the body opens in $FURROW_EDITOR, else $VISUAL, $EDITOR or vi.\n" +
			"Without a terminal, the command prints the path of bodies/<id>.md for you to\n" +
			"edit. Both are hand edits, which leave `updated` as it was.\n" +
			"\n" +
			"An unknown id is exit 1 (kind not-found), and an unknown epic id is exit 2\n" +
			"(epic-not-found).",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				// `-` after the id is note's way to say stdin, and an unquoted
				// heading or markdown arrives as its words.
				return core.Validationf("", "edit takes one id, received %d arguments — what it writes comes in by a flag: `--body -` reads the markdown on stdin and `--replace -` the replacements; quote a flag's value that has spaces", len(args))
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			a, lock, err := openAppLockLater()
			if err != nil {
				return err
			}
			in := section.heading
			if cmd.Flags().Changed("replace") {
				if body.given(cmd) || in != "" {
					return core.Validationf(args[0], "--replace changes the strings it names wherever they are in the body, so it goes with none of --body, --body-file and --section; pass it alone")
				}
				return editReplace(cmd, a, lock, args[0], replace)
			}
			if body.given(cmd) {
				return editSetBody(cmd, a, lock, args[0], &body, in)
			}
			if err := lock(); err != nil { // EditPath may mint an empty body
				return err
			}
			// From here on nothing is written in-process (the editor is a
			// child process; the no-TTY arm only prints the path), so the
			// post-run autocommit must not fire for this invocation.
			disarmAutoCommit()
			sayCopyWarning() // before the editor has the terminal
			// The guard describes a write; the editor path never writes the
			// shard, so a set flag there would be silently meaningless.
			if cmd.Flags().Changed(expectUpdatedFlag) {
				return core.Validationf(args[0], "--expect-updated only applies to a write: --body, --body-file or --replace")
			}
			if in != "" {
				return core.Validationf(args[0], "--section names the section a --body / --body-file replacement writes; pass the replacement with it (`furrow show %s --section %s` reads that section)", core.ShellQuote(args[0]), core.ShellQuote(in))
			}
			path, err := a.EditPath(args[0])
			if err != nil {
				return err
			}
			// furrow's own part is over: the editor may stay open for an hour,
			// and a body is free prose that needs no lock.
			releaseBoardLock()
			if jsonMode() {
				emitObject(map[string]any{"path": path})
				return nil
			}
			// Non-interactive: emit the path; the caller (or Claude) edits it.
			if !isTTY() {
				fmt.Fprintln(out, path)
				return nil
			}
			editor := firstNonEmpty(os.Getenv("FURROW_EDITOR"), os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi")
			parts := strings.Fields(editor)
			parts = append(parts, path)
			// #nosec G204 -- the command is the operator's own $EDITOR
			// (FURROW_EDITOR/VISUAL/EDITOR), same trust model as git commit.
			ed := exec.Command(parts[0], parts[1:]...)
			ed.Stdin, ed.Stdout, ed.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := ed.Run(); err != nil {
				return core.Internalf(args[0], "editor %q failed: %v", editor, err)
			}
			return nil
		},
	}
	body.register(cmd, "the new body, or the new --section, as the markdown itself ('-' reads stdin)")
	section.register(cmd, "replace only the section under this heading, or the one that begins so, with --body or --body-file")
	cmd.Flags().StringVar(&replace, "replace", "", "change strings in the body: an NDJSON file, one {\"old\", \"new\"} object a line ('-' reads stdin)")
	addExpectUpdatedFlag(cmd)
	return cmd
}

// editReplace is the `edit --replace` arm: read the replacements, make them
// all or none (app.ReplaceInBody), and report how many as `replacements`.
func editReplace(cmd *cobra.Command, a *app.App, lock func() error, ref, src string) error {
	var data []byte
	var err error
	if src == "-" {
		data, err = readStdin(cmd)
	} else if strings.HasPrefix(strings.TrimSpace(src), "{") {
		return core.Validationf("", "--replace takes a file, or `-` for stdin, and was given the replacements themselves; pipe them to `furrow edit %s --replace -`", core.ShellQuote(ref))
	} else {
		var text string
		text, err = readFileArg("--replace", src)
		data = []byte(text)
	}
	if err != nil {
		return err
	}
	reps, err := parseReplacements(data)
	if err != nil {
		return err
	}
	return emitBodyEdit(cmd, a, lock, ref, bodyEdit{
		task: func(on *app.Route, expect *time.Time) (t *core.Task, sec core.Section, wrote bool, err error) {
			t, wrote, err = on.ReplaceInBody(reps, expect)
			return t, sec, wrote, err
		},
		epic: func(expect *time.Time) (before, after *core.Epic, sec core.Section, wrote bool, err error) {
			before, after, wrote, err = a.EpicReplaceInBody(ref, reps, expect)
			return before, after, sec, wrote, err
		},
		wrote: func(core.Section) map[string]any { return map[string]any{"replacements": len(reps)} },
	})
}

// editSetBody is the `edit --body` / `--body-file` arm: resolve the flag pair,
// replace the body, or the one section when section is not "", and report.
// `changed` tracks metadata only, so the envelope surfaces the effect as
// `replaced_bytes` — the byte count written, of the section when it is one,
// not the text echoed back: unlike a note, a body is unbounded and the caller
// just supplied it.
func editSetBody(cmd *cobra.Command, a *app.App, lock func() error, ref string, body *bodyFlags, section string) error {
	text, err := body.text(cmd, true)
	if err != nil {
		return err
	}
	if section != "" {
		return emitBodyEdit(cmd, a, lock, ref, bodyEdit{
			task: func(on *app.Route, expect *time.Time) (*core.Task, core.Section, bool, error) {
				return on.SetSection(section, text, expect)
			},
			epic: func(expect *time.Time) (*core.Epic, *core.Epic, core.Section, bool, error) {
				return a.EpicSetSection(ref, section, text, expect)
			},
			wrote: func(sec core.Section) map[string]any {
				return map[string]any{"replaced_bytes": sec.End - sec.Start}
			},
		})
	}
	// The count must match the file: the write appends the trailing newline
	// the normalizer guarantees (a test pins this against the disk).
	written := len(strings.TrimRight(text, "\n")) + 1
	return emitBodyEdit(cmd, a, lock, ref, bodyEdit{
		task: func(on *app.Route, expect *time.Time) (t *core.Task, sec core.Section, wrote bool, err error) {
			t, wrote, err = on.SetBody(text, expect)
			return t, sec, wrote, err
		},
		epic: func(expect *time.Time) (before, after *core.Epic, sec core.Section, wrote bool, err error) {
			before, after, wrote, err = a.EpicSetBody(ref, text, expect)
			return before, after, sec, wrote, err
		},
		wrote: func(core.Section) map[string]any { return map[string]any{"replaced_bytes": written} },
	})
}

// bodyEdit is one write of `edit` to a body: the write itself for a task (asked
// of the route that read the ref, app.Route) and
// for an epic, and the envelope key that says what it did. sec is the section
// the write was for, as the body holds it afterwards, the zero one when it named
// none; changed is false when the body read so already.
type bodyEdit struct {
	task  func(on *app.Route, expect *time.Time) (t *core.Task, sec core.Section, changed bool, err error)
	epic  func(expect *time.Time) (before, after *core.Epic, sec core.Section, changed bool, err error)
	wrote func(sec core.Section) map[string]any
}

// emitBodyEdit runs e on what ref names, a task or an epic by store membership
// (note's contract), and reports it. --expect-updated is parsed before the lock
// and judged inside the write, so a stale read is refused with nothing written.
// A write that changed nothing reads "unchanged", and its own key is OMITTED
// (as `renumbered` is when no lane was respaced), never 0; the section is named
// either way.
func emitBodyEdit(cmd *cobra.Command, a *app.App, lock func() error, ref string, e bodyEdit) error {
	expect, err := expectUpdatedArg(cmd, ref)
	if err != nil {
		return err
	}
	if err := lock(); err != nil { // after stdin, before the first store read
		return err
	}
	var sec core.Section
	verb := "unchanged"
	effect := func() map[string]any {
		if verb == "unchanged" {
			return sectionEffect(nil, sec)
		}
		return sectionEffect(e.wrote(sec), sec)
	}
	route, err := a.Route(ref)
	if err != nil {
		return err
	}
	if route.Epic {
		before, after, s, changed, err := e.epic(expect)
		if err != nil {
			return err
		}
		if sec = s; changed {
			verb = "edited"
		}
		printEpicMutation(a, verb, before, after, effect())
		return nil
	}
	return emitMutationVerb(a, func() string { return verb },
		func() (*core.Task, error) {
			t, s, changed, err := e.task(route, expect)
			if sec = s; changed {
				verb = "edited"
			}
			return t, err
		},
		func(*core.Task) map[string]any { return effect() })
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
