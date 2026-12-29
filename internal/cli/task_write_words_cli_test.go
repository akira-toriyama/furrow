package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// `SetLane-task: <id> done but not yet` closed its task: what came after the lane
// was dropped, though the help says that a line not spelled as it shows fails.
func TestApplyRefusesWordsAfterTheLane(t *testing.T) {
	initStore(t)
	id := addTask(t, "footer")
	stays := func() bool {
		t.Helper()
		return strings.Contains(mustRun(t, "--json", "show", id), `"lane": "inbox"`)
	}
	line := "SetLane-task: " + id
	for _, on := range []string{"open", "merge"} {
		for _, args := range [][]string{{"--dry-run"}, nil} {
			for _, c := range []struct{ text, says, write string }{
				{line + " done but not yet", `"but not yet" comes after the lane`, "`" + line + " done`"},
				{line + " done <!-- a comment --> but", `"but" comes after the lane`, "`" + line + " done`"},
				{line + " please close", `"please close" is not one word`, "`SetLane-task: <body URL or id> [<lane>]`"},
				{"SetLane-task: see the task", `"the task" is not one word`, "`SetLane-task: <body URL or id> [<lane>]`"},
			} {
				fe, out := runErrIn(t, c.text+"\n", append([]string{"--json", "apply", "--on", on}, args...)...)
				var report struct{ Outcomes []map[string]any }
				if err := json.Unmarshal([]byte(out), &report); err != nil || len(report.Outcomes) != 1 {
					t.Fatalf("%q: want a report of one outcome: %v\n%s", c.text, err, out)
				}
				o := report.Outcomes[0]
				msg, _ := o["message"].(string)
				if fe == nil || fe.Code != core.CodeUnhealthy || fe.Kind != core.KindApplyFailed || o["action"] != "error" || o["kind"] != core.KindValidation || o["id"] != nil {
					t.Errorf("--on %s %v %q: want the failure of a line that is no directive, got %+v, %v", on, args, c.text, fe, o)
				}
				if !strings.Contains(msg, c.says) || !strings.Contains(msg, c.write) {
					t.Errorf("--on %s %v %q: the message must say %q and write %s, got %q", on, args, c.text, c.says, c.write, msg)
				}
				if !stays() {
					t.Fatalf("--on %s %v %q moved the task", on, args, c.text)
				}
			}
		}
	}

	// A comment is not read, wherever it stands, and an example is no footer.
	for _, text := range []string{line + " done <!-- but not yet -->", line + " <!-- a lane: --> done"} {
		if out := mustRunIn(t, text+"\n", "apply", "--on", "merge", "--dry-run"); !strings.Contains(out, id+"  would move → done") {
			t.Errorf("%q must still be read as a close, got %q", text, out)
		}
	}
	if out := mustRunIn(t, "```\n"+line+" done but not yet\n```\n", "apply", "--on", "merge"); !strings.Contains(out, "not read, inside a code block") {
		t.Errorf("an example in a code block is listed, not refused: %q", out)
	}
	if !stays() {
		t.Error("nothing here moves the task, and it left inbox")
	}
}

func mustRunIn(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	out, stderr, code := runSplitIn(t, stdin, args...)
	if code != 0 {
		t.Fatalf("%v exit = %d:\n%s%s", args, code, out, stderr)
	}
	return out
}

// A lane write with a note on a task that was in the lane already said `moved`
// or `done`, so the session that came second read that it had started the task.
func TestLaneWriteThatOnlyNotesSaysNoted(t *testing.T) {
	initStore(t)
	note := []string{"--note", "why"}
	for _, c := range []struct {
		args     func(id string) []string
		from, to string
		moved    string
	}{
		{func(id string) []string { return []string{"move", id, "in-progress"} }, "ready", "in-progress", "moved"},
		{func(id string) []string { return []string{"move", id, "done"} }, "ready", "done", "moved"},
		{func(id string) []string { return []string{"done", id} }, "ready", "done", "done"},
	} {
		for _, noted := range []bool{false, true} {
			id := addTask(t, "a task", "--lane", c.from)
			args, again := c.args(id), "unchanged"
			if noted {
				args, again = append(args, note...), "noted"
			}
			if out, want := mustRun(t, args...), c.moved+" "+id+"  a task\n"; !strings.HasPrefix(out, want) {
				t.Errorf("%v from %s = %q; want %q", args, c.from, out, want)
			}
			if out, want := mustRun(t, args...), again+" "+id+"  a task\n"; out != want {
				t.Errorf("%v in %s already = %q; want %q", args, c.to, out, want)
			}
			// JSON said it before, and says it as it did.
			out := mustRun(t, append([]string{"--json"}, args...)...)
			var envs []struct {
				Changed  []string
				Appended *string
			}
			if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 {
				t.Fatalf("%v --json: %v\n%s", args, err, out)
			}
			if envs[0].Changed == nil || len(envs[0].Changed) != 0 || (envs[0].Appended != nil) != noted {
				t.Errorf("%v --json = %+v; want an empty changed, and appended only with a note", args, envs[0])
			}
		}
	}
}

// The preview's count line agrees with the words --yes prints.
func TestLanePreviewCountsWhatIsOnlyNoted(t *testing.T) {
	initStore(t)
	in := addTask(t, "in it", "--lane", "ready")
	out := addTask(t, "not in it")
	waits := addTask(t, "waits", "--dep", out)
	pick := func(ids ...string) []string { return []string{"-q", "id:" + strings.Join(ids, ",")} }
	note := []string{"--note", "why"}
	for _, c := range []struct {
		args  []string
		count string
	}{
		{append([]string{"move", "ready"}, pick(in, out)...), "would move to ready 2 task(s)\n"},
		{append(append([]string{"move", "ready"}, pick(out)...), note...), "would move to ready 1 task(s)\n"},
		{append(append([]string{"move", "ready"}, pick(in, out)...), note...), "would move to ready, and only note the 1 in ready already: 2 task(s)\n"},
		{append(append([]string{"move", "ready"}, pick(in)...), note...), "would note 1 task(s)\n"},
		{append(append([]string{"move", "ready"}, pick(in, waits)...), note...), "would move to ready 0 of 2 task(s): 1 refused, and the write is all-or-nothing\n"},
		{append(append([]string{"done"}, pick(in, out)...), note...), "would close 2 task(s)\n"},
	} {
		if got := mustRun(t, c.args...); !strings.HasPrefix(got, c.count) {
			t.Errorf("%v = %q; want it to open with %q", c.args, got, c.count)
		}
	}
	args := append(append([]string{"move", "ready", "--yes"}, pick(in, out)...), note...)
	if got := mustRun(t, args...); !strings.Contains(got, "noted "+in+"  ") || !strings.Contains(got, "moved "+out+"  ") {
		t.Errorf("%v = %q; want %s noted and %s moved", args, got, in, out)
	}
	mustRun(t, "done", out)
	args = append(append([]string{"done"}, pick(in, out)...), note...)
	if got, want := mustRun(t, args...), "would close, and only note the 1 in done already: 2 task(s)\n"; !strings.HasPrefix(got, want) {
		t.Errorf("%v = %q; want it to open with %q", args, got, want)
	}
	if got := mustRun(t, append([]string{"--json"}, args...)...); strings.Contains(got, "only note") || !strings.Contains(got, `"dry_run": true`) {
		t.Errorf("the JSON preview has no count line to change: %s", got)
	}
}

// A dep that is an archived task or an epic was "does not exist", and an epic
// flag given a task was "unknown epic" alone: both read as a mistyped id.
func TestAFlagsRefSaysWhatTheIdIs(t *testing.T) {
	boxOne, boxTwo, task := epicRefBoard(t)
	gone := addTask(t, "finished")
	mustRun(t, "done", gone)
	mustRun(t, "archive", gone, "--yes")
	batch := func(field, value string) string {
		return fmt.Sprintf(`{"title":"x","due":"2027-01-05",%q:%s}`+"\n", field, value)
	}

	archived := func(id string) string {
		return fmt.Sprintf("dependency %q is archived: the task is done, so nothing has to wait for it — leave the dep out, or bring the task back first with `furrow unarchive %s`", id, id)
	}
	epic := func(id string) string {
		return fmt.Sprintf("dependency %q is not a task: it is an epic, and a dep names one task (`furrow epic show %s` lists its tasks)", id, id)
	}
	for _, c := range []struct{ ref, want, batch string }{
		{gone, archived(gone), archived(gone)},
		{strings.ToUpper(gone), archived(gone), archived(gone)},
		{boxOne, epic(boxOne), epic(boxOne)},
		{strings.ToUpper(boxOne), epic(boxOne), epic(boxOne)},
		{"t-nope0", `dependency "t-nope0" does not exist`, `dependency "t-nope0" is neither an existing task id nor a key in this batch`},
	} {
		for _, call := range []struct {
			stdin, want string
			args        []string
		}{
			{"", c.want, []string{"add", "x", "--dep", c.ref}},
			{"", c.want, []string{"set", task, "--add-dep", c.ref}},
			{batch("deps", `["`+c.ref+`"]`), `--batch line 1 ("x"): ` + c.batch, []string{"add", "--batch", "-"}},
		} {
			fe, _ := runErrIn(t, call.stdin, call.args...)
			if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || !strings.HasPrefix(fe.Msg, call.want) {
				t.Errorf("%v %s = %+v; want exit 2 saying %q", call.args, call.stdin, fe, call.want)
			}
		}
	}

	for _, c := range []struct{ ref, clause string }{
		{task, " (it is a task)"},
		{strings.ToUpper(task), " (it is a task)"},
		{gone, " (it is an archived task)"},
		{"t-nope0", ""},
	} {
		for _, call := range []struct {
			stdin string
			args  []string
		}{
			{"", []string{"add", "x", "-e", c.ref}},
			{"", []string{"add", "x", "--due", "2027-01-05", "--follows", c.ref}},
			{"", []string{"set", task, "-e", c.ref}},
			{"", []string{"set", task, "--follows", c.ref}},
			{"", []string{"epic", "set", boxOne, "--add-dep", c.ref}},
			{"", []string{"epic", "set", boxOne, "--rm-dep", c.ref}},
			{"", []string{"epic", "set", boxOne, "--successor", c.ref}},
			{"", []string{"epic", "done", boxOne, "--activate", c.ref}},
			{"", []string{"epic", "move", boxOne, "someday", "--activate", c.ref}},
			{"", []string{"ls", "-e", c.ref}},
			{"", []string{"ls", "--tree", "-e", c.ref}},
			{"", []string{"next", "-e", c.ref}},
			{"", []string{"epic", "search", "x", "-e", c.ref}},
			{"", []string{"ls", "-q", "epic:" + c.ref}},
			{"", []string{"ls", "-q", "epic:'" + c.ref + "'"}},
			{"", []string{"ls", "-q", "follows:" + c.ref}},
			{batch("epic", `"`+c.ref+`"`), []string{"add", "--batch", "-"}},
			{batch("follows", `"`+c.ref+`"`), []string{"add", "--batch", "-"}},
		} {
			fe, _ := runErrIn(t, call.stdin, call.args...)
			want := `unknown epic "` + c.ref + `"` + c.clause
			if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindEpicNotFound || len(fe.Candidates) != 2 {
				t.Errorf("%v %s = %+v; want epic-not-found exit 2 with its candidates", call.args, call.stdin, fe)
				continue
			}
			got, _, _ := strings.Cut(strings.TrimPrefix(fe.Msg, `--batch line 1 ("x"): `), ". What this command read on stdin")
			if got != want {
				t.Errorf("%v %s says %q; want %q", call.args, call.stdin, got, want)
			}
		}
	}

	// What the refusals name is there to run.
	if out := mustRun(t, "epic", "show", boxOne); !strings.Contains(out, task) {
		t.Errorf("epic show %s does not list its task %s:\n%s", boxOne, task, out)
	}
	mustRun(t, "unarchive", gone)
	mustRun(t, "set", task, "--add-dep", gone)
	mustRun(t, "epic", "set", boxOne, "--add-dep", boxTwo)
}

// With one active epic an add files there and says so. With two that use the
// repo it files nowhere, and the only sign was the note that did not come.
func TestAddNamesTheActiveEpicsItDidNotChoose(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "default_repo", "me/app")
	one, two := addEpic(t, "one"), addEpic(t, "two")
	addTask(t, "in one", "-e", one)
	addTask(t, "in two", "-e", two)
	silent := func(what, stdin string, args ...string) {
		t.Helper()
		if _, stderr, code := runSplitIn(t, stdin, args...); code != 0 || strings.Contains(stderr, "in no epic") {
			t.Errorf("%s: exit %d, stderr %q; want no word of an epic not chosen", what, code, stderr)
		}
	}
	says := func(n int, stdin string, args ...string) {
		t.Helper()
		_, stderr, code := runSplitIn(t, stdin, args...)
		want := fmt.Sprintf("note: %d task(s) in no epic: 2 active epics use me/app (", n)
		if code != 0 || strings.Count(stderr, "in no epic") != 1 || !strings.Contains(stderr, want) ||
			!strings.Contains(stderr, one) || !strings.Contains(stderr, two) || !strings.Contains(stderr, "-e <epic>") {
			t.Errorf("%v: exit %d, stderr %q; want one note that opens with %q and names %s and %s", args, code, stderr, want, one, two)
		}
	}

	silent("no active epic", "", "add", "none")
	mustRun(t, "epic", "move", one, "active")
	silent("one active epic", "", "add", "single")
	mustRun(t, "epic", "move", two, "active")

	says(1, "", "add", "plain")
	says(1, "", "--json", "add", "machine")
	says(1, "", "add", "another repo's", "-r", "o/lib")
	silent("-e", "", "add", "chosen", "-e", one)
	silent("--unfiled", "", "add", "none on purpose", "--unfiled")
	lines := `{"title":"a"}` + "\n" + `{"title":"b"}` + "\n" + `{"title":"c","epic":"` + one + `"}` + "\n" + `{"title":"d","unfiled":true}` + "\n"
	says(2, lines, "add", "--batch", "-")
	silent("a batch under -e", titleLines(t, "x", "y"), "add", "--batch", "-", "-e", two)

	if _, stderr, code := runSplit(t, "add", "refused", "--dep", "t-nope0"); code != 2 || strings.Contains(stderr, "in no epic") {
		t.Errorf("a refused add made no task to speak of: exit %d, %q", code, stderr)
	}
	// What the note names is there to run.
	id := addTask(t, "filed after")
	mustRun(t, "set", id, "-e", one)

	// An epic that uses other repos alone is none of this checkout's.
	three := addEpic(t, "three")
	addTask(t, "in three", "-e", three, "-r", "o/other", "--assignee-repo", "o/other")
	mustRun(t, "epic", "move", three, "active")
	if _, stderr := mustSplit(t, "add", "plain"); strings.Contains(stderr, three) || !strings.Contains(stderr, "2 active epics use me/app") {
		t.Errorf("%s uses o/other alone and is no choice here: %q", three, stderr)
	}
}

// A date that cannot be read sends the operator to the field it was given in: a
// rule's `until` said --due, and a batch line, which has keys, named flags.
func TestDateRefusalsNameTheFieldTheyWereGivenIn(t *testing.T) {
	initStore(t)
	id := addTask(t, "dated", "--due", "2027-01-05")
	line := func(fields string) string { return `{"title":"x",` + fields + "}\n" }
	const until = "`until tomorrow`: "
	for _, c := range []struct {
		stdin string
		args  []string
		want  string
	}{
		{"", []string{"add", "x", "--due", "tomorrow"}, `--due "tomorrow" is not a date`},
		{"", []string{"add", "x", "--start", "tomorrow"}, `--start "tomorrow" is not a date`},
		{"", []string{"add", "x", "--due", "2027-01-05", "--repeat", "daily until tomorrow"}, until + `--repeat "tomorrow" is not a date`},
		{"", []string{"add", "x", "--due", "2027-01-05", "--repeat", "daily until 2027-02-30"}, "`until 2027-02-30`: " + `--repeat "2027-02-30": February 2027 has 28 days`},
		{"", []string{"add", "x", "--due", "2027-01-05", "--repeat", "daily until +0d"}, "`until +0d`: " + `--repeat "+0d" is a zero offset, which ends the series at this very second`},
		{"", []string{"set", id, "--due", "tomorrow"}, `--due "tomorrow" is not a date`},
		{"", []string{"set", id, "--start", "tomorrow"}, `--start "tomorrow" is not a date`},
		{"", []string{"set", id, "--repeat", "daily until tomorrow"}, until + `--repeat "tomorrow" is not a date`},
		{"", []string{"set", "-q", "id:" + id, "--repeat", "daily until tomorrow"}, until + `--repeat "tomorrow" is not a date`},
		{line(`"due":"tomorrow"`), nil, `due "tomorrow" is not a date`},
		{line(`"start":"tomorrow"`), nil, `start "tomorrow" is not a date`},
		{line(`"due":"2027-02-30"`), nil, `due "2027-02-30": February 2027 has 28 days`},
		{line(`"due":"+0d"`), nil, `due "+0d" is a zero offset`},
		{line(`"due":"2027-01-05","repeat":"daily until tomorrow"`), nil, until + `repeat "tomorrow" is not a date`},
		{line(`"repeat":"daily"`), nil, "repeat needs a due or a start"},
		{line(`"due":"2027-01-05","start":"2027-02-05"`), nil, "start 2027-02-05"},
	} {
		args, want := c.args, c.want
		if c.stdin != "" {
			args, want = []string{"add", "--batch", "-"}, `--batch line 1 ("x"): `+want
		}
		fe, _ := runErrIn(t, c.stdin, args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.HasPrefix(fe.Msg, want) {
			t.Errorf("%v %s = %+v; want exit 2 opening with %q", args, c.stdin, fe, want)
			continue
		}
		if c.stdin != "" {
			for _, flag := range []string{"--due", "--start", "--repeat"} {
				if strings.Contains(fe.Msg, flag) {
					t.Errorf("%s: a line has keys, and the refusal names the flag %s: %q", c.stdin, flag, fe.Msg)
				}
			}
		}
	}
}
