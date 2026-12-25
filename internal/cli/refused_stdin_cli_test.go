package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// keptStdin lists the files the board of this test holds for refused commands.
func keptStdin(t *testing.T) []string {
	t.Helper()
	kept, err := filepath.Glob(filepath.Join(os.Getenv(app.EnvDir), ".local", "stdin-*"))
	if err != nil {
		t.Fatal(err)
	}
	return kept
}

// The text a refused command read on stdin is in the file its error names, byte
// for byte, and the corrected command takes it from there. The rest of the
// refusal is what the same command answers when it reads no stdin, and that
// one leaves no file.
func TestARefusedCommandKeepsItsStdin(t *testing.T) {
	const text = "it's `$HOME`\n\n  \"two\" lines, no newline at the end"
	const batch = `{"title":"a"}` + "\n" + `{"title":"b","lane":"nolane"}` + "\n"
	long := `{"title":""}` + "\n" + `{"title":"b","body":"` + strings.Repeat("x", 100<<10) + `"}` + "\n" // past what a line reader takes in to answer line 1
	reads := regexp.MustCompile("`< ([^`]+)`")
	for _, c := range []struct {
		name    string
		stdin   string
		refused []string
		inline  []string // the same mistake with no stdin; ID stands for the task, FILE for a file of stdin's bytes
		kind    string
		fix     func(string) string // the correction, when the mistake is in the text
		fixed   []string
	}{
		{"note", text, []string{"note", "t-nope", "-"}, []string{"note", "t-nope", text}, core.KindNotFound, nil, []string{"note", "ID", "-"}},
		{"move", text, []string{"move", "ID", "nolane", "--note", "-"}, []string{"move", "ID", "nolane", "--note", text}, core.KindUnknownLane, nil, []string{"move", "ID", "backlog", "--note", "-"}},
		{"done", text, []string{"done", "t-nope", "--note", "-"}, []string{"done", "t-nope", "--note", text}, core.KindNotFound, nil, []string{"done", "ID", "--note", "-"}},
		{"edit", text, []string{"edit", "ID", "--body-file", "-", "--expect-updated", "2020-01-01T00:00:00Z"}, []string{"edit", "ID", "--body-file", "FILE", "--expect-updated", "2020-01-01T00:00:00Z"}, core.KindStaleRead, nil, []string{"edit", "ID", "--body-file", "-"}},
		{"edit --replace", `{"old":"Target","new":"x"}` + "\n", []string{"edit", "ID", "--replace", "-"}, []string{"edit", "ID", "--replace", "FILE"}, core.KindValidation, func(s string) string { return strings.Replace(s, "Target", "target line", 1) }, []string{"edit", "ID", "--replace", "-"}},
		{"epic add", text, []string{"epic", "add", "E", "--lane", "nolane", "--body", "-"}, []string{"epic", "add", "E", "--lane", "nolane", "--body", text}, core.KindUnknownLane, nil, []string{"epic", "add", "E", "--body", "-"}},
		{"add --stdin", "a\n\nb", []string{"add", "--stdin", "--lane", "nolane"}, nil, core.KindUnknownLane, nil, []string{"add", "--stdin"}},
		{"add --batch", batch, []string{"add", "--batch", "-"}, []string{"add", "--batch", "FILE"}, core.KindUnknownLane, func(s string) string { return strings.Replace(s, "nolane", "ready", 1) }, []string{"add", "--batch", "-"}},
		{"add --batch, line 1 of a long text", long, []string{"add", "--batch", "-"}, []string{"add", "--batch", "FILE"}, core.KindValidation, func(s string) string { return strings.Replace(s, `""`, `"first"`, 1) }, []string{"add", "--batch", "-"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			id := addTask(t, "target", "--lane", "ready", "--body", "a target line\n")
			file := filepath.Join(t.TempDir(), "stdin")
			if err := os.WriteFile(file, []byte(c.stdin), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{c.refused, c.inline, c.fixed} {
				for i := range args {
					args[i] = strings.NewReplacer("ID", id, "FILE", file).Replace(args[i])
				}
			}

			var plain *core.Error
			if c.inline != nil {
				if plain, _ = runErrIn(t, "never read", c.inline...); plain == nil {
					t.Fatalf("%v succeeded; the case proves nothing", c.inline)
				}
				if kept := keptStdin(t); len(kept) != 0 || strings.Contains(plain.Msg, "stdin") {
					t.Errorf("%v read no stdin; kept %v, error %q", c.inline, kept, plain.Msg)
				}
			}

			fe, _ := runErrIn(t, c.stdin, c.refused...)
			if fe == nil || fe.Kind != c.kind || fe.Retryable {
				t.Fatalf("%v = %+v, want kind %s", c.refused, fe, c.kind)
			}
			if plain != nil {
				got := *fe
				if got.Msg = plain.Msg; !strings.HasPrefix(fe.Msg, plain.Msg) || !reflect.DeepEqual(&got, plain) {
					t.Errorf("reading stdin changed the refusal:\n%+v\nwant, with more after the message:\n%+v", fe, plain)
				}
			}
			m := reads.FindStringSubmatch(fe.Msg)
			if m == nil {
				t.Fatalf("the error names no file: %s", fe.Msg)
			}
			got, err := os.ReadFile(m[1])
			if err != nil || string(got) != c.stdin {
				t.Fatalf("%s holds %d bytes (%v), want the %d of stdin", m[1], len(got), err, len(c.stdin))
			}

			again := string(got)
			if c.fix != nil {
				again = c.fix(again)
			}
			stdout, code := runIn(t, again, append([]string{"--json"}, c.fixed...)...)
			if code != 0 {
				t.Fatalf("the corrected %v = exit %d", c.fixed, code)
			}
			if c.stdin == text && !strings.Contains(allBodies(t), text) {
				t.Errorf("%v wrote no body with the text:\n%s", c.fixed, stdout)
			}
			if kept := keptStdin(t); len(kept) != 1 {
				t.Errorf("a command that succeeds keeps nothing more: %v", kept)
			}
		})
	}
}

// allBodies is every body of the test's board, joined.
func allBodies(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(os.Getenv(app.EnvDir), "bodies", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
	}
	return b.String()
}

// The failures that leave no file (keepRefusedStdin), and stdin with no text.
func TestAFailureThatKeepsNoStdin(t *testing.T) {
	quiet := func(t *testing.T, fe *core.Error) {
		t.Helper()
		if fe == nil {
			t.Fatal("the command succeeded; the case proves nothing")
		}
		if kept := keptStdin(t); len(kept) != 0 || strings.Contains(fe.Msg, ".local") {
			t.Errorf("kept %v, error %q", kept, fe.Msg)
		}
	}
	t.Run("nothing but white space", func(t *testing.T) {
		initStore(t)
		id := addTask(t, "target")
		fe, _ := runErrIn(t, " \n\n", "note", id, "-")
		quiet(t, fe)
	})
	t.Run("apply: the pull request has the text", func(t *testing.T) {
		initStore(t)
		fe, _ := runErrIn(t, "SetLane-task: t-nope done\n", "apply", "--on", "merge")
		quiet(t, fe)
	})
	t.Run("the text is in a body already", func(t *testing.T) {
		// A command's write is put back when it fails (the test below), so a
		// failure with the text in a body is left to a board that undoes
		// nothing: one whose lock cannot be had. An App that holds no lock
		// writes as that board is written.
		initStore(t)
		id := addTask(t, "target")
		a, err := app.Open(".")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.AddNote(id, "landed"); err != nil {
			t.Fatal(err)
		}
		stdinRead = []byte("landed")
		t.Cleanup(func() { stdinRead = nil })
		fe := core.Internalf(id, "the write after the note failed")
		if got := keepRefusedStdin(a, fe); got != fe {
			t.Errorf("the failure was rewritten: %q", got.Msg)
		}
		quiet(t, fe)
		if !strings.Contains(allBodies(t), "landed") {
			t.Error("the text is in no body; the case proves nothing")
		}
	})
}

// A write of several files that failed part-way was put back, so its text is in
// no body and is kept: the note, or the body of what the command adds, lands
// with the shard as one write.
func TestAWriteThatWasPutBackKeepsItsStdin(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only directory")
	}
	for name, c := range map[string]struct {
		readOnly string
		args     func(id string) []string
	}{
		"done --note":     {"tasks", func(id string) []string { return []string{"done", id, "--note", "-"} }},
		"epic add --body": {"epics", func(string) []string { return []string{"epic", "add", "second", "--body", "-"} }},
	} {
		t.Run(name, func(t *testing.T) {
			initStore(t)
			id := addTask(t, "target")
			mustRun(t, "epic", "add", "first") // epics/ is there from here on
			dir := filepath.Join(os.Getenv(app.EnvDir), c.readOnly)
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			fe, _ := runErrIn(t, "landed", c.args(id)...)
			if fe == nil {
				t.Fatal("the command succeeded; the case proves nothing")
			}
			if strings.Contains(allBodies(t), "landed") {
				t.Error("the text stayed in a body after the write that put it there failed")
			}
			if kept := keptStdin(t); len(kept) != 1 || !strings.Contains(fe.Msg, kept[0]) {
				t.Errorf("kept %v, error %q", kept, fe.Msg)
			}
		})
	}
}

// Where the text cannot be kept the refusal still stands, and says the text is
// lost instead of naming a file that is not there.
func TestARefusalSaysWhenStdinCouldNotBeKept(t *testing.T) {
	initStore(t)
	if err := os.WriteFile(filepath.Join(os.Getenv(app.EnvDir), ".local"), nil, 0o600); err != nil { // no directory can be made here
		t.Fatal(err)
	}
	fe, _ := runErrIn(t, "text", "note", "t-nope", "-")
	if fe == nil || fe.Kind != core.KindNotFound || !strings.Contains(fe.Msg, "could not be kept") || strings.Contains(fe.Msg, "`< ") {
		t.Errorf("note on an unknown id = %+v, want not-found that says stdin is lost", fe)
	}
}

// A directory that waits for its first write stays one when that write is
// refused: a .local/ made there would read as what a removed board leaves, and
// the corrected command would be refused too.
func TestARefusedFirstWriteLeavesTheStoreToBe(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(app.EnvDir, dir)
	refused := func(kind string, args ...string) {
		t.Helper()
		fe, _ := runErrIn(t, "text", args...)
		if fe == nil || fe.Kind != kind || !strings.Contains(fe.Msg, "could not be kept") {
			t.Errorf("%v = %+v, want %s that says stdin is lost", args, fe, kind)
		}
		if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
			t.Errorf("%v left %v in the directory (%v)", args, left, err)
		}
	}
	refused(core.KindUnknownLane, "add", "T", "--lane", "nolane", "--body", "-")
	shortBoardLockWait(t)
	held := holdBoard(t)
	refused(core.KindBoardBusy, "add", "T", "--body", "-")
	held.Release()
	if _, code := runIn(t, "text", "add", "T", "--body", "-"); code != 0 || !strings.Contains(allBodies(t), "text") {
		t.Errorf("the corrected command = exit %d, want the first write to stamp the directory", code)
	}
}

// A preview of a selection that read its --note on stdin has spent it, and the
// run with --yes needs it again: the text is in the file stderr names, and
// that run lands it. A preview that read no stdin keeps nothing.
func TestASelectionPreviewKeepsItsStdin(t *testing.T) {
	const text = "why: `$HOME`\n\ntwo lines"
	reads := regexp.MustCompile("`< ([^`]+)`")
	for _, c := range []struct{ name, verb string }{{"done", "done"}, {"move", "move backlog"}, {"set", "set --lane backlog"}} {
		for _, mode := range [][]string{nil, {"--json"}} {
			t.Run(c.name+strings.Join(mode, ""), func(t *testing.T) {
				initStore(t)
				id := addTask(t, "target", "--lane", "ready")
				write := slices.Concat(mode, strings.Fields(c.verb), []string{"-q", "lane:ready", "--note"})

				stdout, stderr, code := runSplit(t, append(slices.Clone(write), "inline")...)
				if code != 0 || strings.Contains(stderr, "stdin") || len(keptStdin(t)) != 0 {
					t.Fatalf("a preview that read no stdin: exit %d, stderr %q, kept %v\n%s", code, stderr, keptStdin(t), stdout)
				}

				stdout, stderr, code = runSplitIn(t, text, append(slices.Clone(write), "-")...)
				m := reads.FindStringSubmatch(stderr)
				if code != 0 || m == nil || !strings.Contains(stderr, "run with --yes") {
					t.Fatalf("the preview: exit %d, stderr %q; want the kept file named\n%s", code, stderr, stdout)
				}
				kept, err := os.ReadFile(strings.Trim(m[1], "'"))
				if err != nil || string(kept) != text {
					t.Fatalf("the kept file holds %q (%v), want stdin byte for byte", kept, err)
				}
				if strings.Contains(allBodies(t), "two lines") {
					t.Fatalf("the preview wrote the note")
				}
				if out, code := runIn(t, string(kept), append(slices.Clone(write), "-", "--yes")...); code != 0 || !strings.HasSuffix(readBody(t, id), "\n"+text+"\n") {
					t.Errorf("the run with --yes from the kept file: exit %d, body %q\n%s", code, readBody(t, id), out)
				}
			})
		}
	}
}
