package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// TestCLISetVerb pins t-kx76 (e): `set` applies lane+value+effort+label in one
// command and reports {before,after,changed} under --json.
func TestCLISetVerb(t *testing.T) {
	initStore(t)
	id := addTask(t, "triage", "--lane", "inbox")

	out, code := run(t, "--json", "set", id, "--lane", "ready", "--value", "4", "--effort", "2", "--add-label", "bug")
	if code != 0 {
		t.Fatalf("set exit %d:\n%s", code, out)
	}
	var res struct {
		After struct {
			Status string   `json:"lane"`
			Value  int      `json:"value"`
			Effort int      `json:"effort"`
			Labels []string `json:"labels"`
		} `json:"after"`
		Changed []string `json:"changed"`
	}
	if err := json.Unmarshal(soleElement(t, out), &res); err != nil {
		t.Fatalf("parse set --json: %v\n%s", err, out)
	}
	if res.After.Status != "ready" || res.After.Value != 4 || res.After.Effort != 2 {
		t.Errorf("set did not apply all fields: %+v", res.After)
	}
	if len(res.After.Labels) != 1 || res.After.Labels[0] != "bug" {
		t.Errorf("set --add-label failed: %v", res.After.Labels)
	}
	// unknown lane is exit 2 with candidates, like move.
	fe, _ := runErr(t, "set", id, "--lane", "ghost")
	if fe == nil || fe.Code != core.CodeValidation || len(fe.Candidates) == 0 {
		t.Errorf("set to an unknown lane should exit 2 with candidates, got %+v", fe)
	}
	if _, code := run(t, "set", id); code != int(core.CodeValidation) {
		t.Errorf("`set` with no change should exit 2, got %d", code)
	}
}

// TestCLIDepVariadic pins that `set <id> --add-dep <d1> --add-dep <d2>` adds
// both in one call.
func TestCLIDepVariadic(t *testing.T) {
	initStore(t)
	base := addTask(t, "base", "--lane", "ready")
	d1 := addTask(t, "d1", "--lane", "ready")
	d2 := addTask(t, "d2", "--lane", "ready")

	env := setOne(t, base, "--add-dep", d1, "--add-dep", d2)
	if !slices.Contains(env.After.Deps, d1) || !slices.Contains(env.After.Deps, d2) || len(env.After.Deps) != 2 {
		t.Errorf("--add-dep twice should add both deps: %v", env.After.Deps)
	}
	// The comma spelling is the same list (`add --dep a,b`'s).
	env = setOne(t, base, "--rm-dep", d1+","+d2)
	if len(env.After.Deps) != 0 {
		t.Errorf("--rm-dep should drop both: %v", env.After.Deps)
	}
}

// TestCLIAddDashTitleHint pins the おまけ: a title starting with '-' errors with
// a `--` hint, not a bare cobra usage error.
func TestCLIAddDashTitleHint(t *testing.T) {
	initStore(t)
	fe, _ := runErr(t, "add", "--bogus-title")
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("a dash-leading title should exit 2, got %+v", fe)
	}
	if !strings.Contains(fe.Msg, "--") {
		t.Errorf("the error should hint at the `--` separator: %q", fe.Msg)
	}
	// the `--` separator makes it work.
	if _, code := run(t, "add", "--", "-a real title"); code != 0 {
		t.Errorf("`add -- \"-title\"` should succeed, got %d", code)
	}
}

// The `--` hint is advice about a TEXT that starts with '-', so it is printed
// only when the token pflag refused is that text: it sits in the text's slot
// and either holds whitespace or ends the command line. A mistyped flag gets
// the bare unknown-flag error every other command gives — `add "Write tests"
// --lable x` carried the hint, and `add -- "Write tests" --lable x` files a
// task titled "Write tests --lable x". `note`, `epic add`, the two searches
// and `config set` take a text the same way and answer the same way.
func TestCLIDashHintIsForATextNotAMistypedFlag(t *testing.T) {
	initStore(t)
	id := addTask(t, "target")
	const sep = "needs a `--` separator"
	for _, c := range []struct {
		args []string
		hint string // "" = the bare unknown-flag error
	}{
		// A flag typo, with the title before it, after it, or both.
		{[]string{"add", "Write tests", "--lable", "x"}, ""},
		{[]string{"add", "Write tests", "-s", "ready"}, ""},
		{[]string{"add", "-x", "title"}, ""},
		{[]string{"add", "--lable", "x", "title"}, ""},
		// --stdin and --batch bring the titles: no flag error is one beside them.
		{[]string{"add", "--stdin", "--jsno"}, ""},
		{[]string{"add", "--batch", "-", "--jsno"}, ""},
		// The title itself.
		{[]string{"add", "-x is broken"}, "furrow add -- \"<title>\""},
		{[]string{"add", "- bullet", "--lane", "ready"}, "furrow add -- \"<title>\""},
		{[]string{"add", "--bogus-title"}, "furrow add -- \"<title>\""},
		{[]string{"add", "-webkit"}, "furrow add -- \"<title>\""},

		{[]string{"note", id, "x", "--prepnd"}, ""},
		{[]string{"note", id, "--prepnd", "x"}, ""},
		{[]string{"note", id, "- did X"}, "furrow note <id> -- \"<text>\", or pipe the text to furrow note <id> -"},
		{[]string{"note", id, "- one\n- two"}, "furrow note <id> -- \"<text>\", or pipe the text to furrow note <id> -"},
		{[]string{"note", id, "-- separator"}, "furrow note <id> -- \"<text>\", or pipe the text to furrow note <id> -"},
		{[]string{"note", id, "-fixed"}, "furrow note <id> -- \"<text>\", or pipe the text to furrow note <id> -"},

		{[]string{"epic", "add", "E", "--gaol", "x"}, ""},
		{[]string{"epic", "add", "- dash epic"}, "furrow epic add -- \"<title>\""},
		{[]string{"search", "--regx", "foo"}, ""},
		{[]string{"search", "-foo bar"}, "furrow search -- \"<term>\""},
		{[]string{"epic", "search", "- x"}, "furrow epic search -- \"<term>\""},
		{[]string{"config", "set", "priority.step", "5", "--usr"}, ""},
		{[]string{"config", "set", "priority.step", "-5"}, "furrow config set -- <key> <value>"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || !strings.HasPrefix(fe.Msg, "unknown ") {
			t.Errorf("%q = %+v; want the unknown-flag refusal, validation exit 2", c.args, fe)
			continue
		}
		switch hinted := strings.Contains(fe.Msg, sep); {
		case c.hint == "" && hinted:
			t.Errorf("%q is a mistyped flag, and the message sends its caller to `--`: %s", c.args, fe.Msg)
		case c.hint != "" && !strings.HasSuffix(fe.Msg, c.hint):
			t.Errorf("%q: the text starts with '-', and the message does not end with %q: %s", c.args, c.hint, fe.Msg)
		}
	}
	// The two spellings the note's message names both write the bullet.
	mustRun(t, "note", id, "--", "- did X")
	if _, _, code := runSplitIn(t, "- did Y\n", "note", id, "-"); code != 0 {
		t.Fatalf("note <id> - (stdin) exit %d", code)
	}
	if body := mustRun(t, "show", id); !strings.Contains(body, "- did X") || !strings.Contains(body, "- did Y") {
		t.Errorf("the body lacks the two notes:\n%s", body)
	}
}

// bite-exempt: pins the half of the rule above that did not change. A flag's
// VALUE may start with '-': pflag takes the next argument whole, so none of
// these needs a `--`.
func TestCLIFlagValuesMayStartWithADash(t *testing.T) {
	initStore(t)
	id := addTask(t, "target", "--body", "- first", "--check", "- seeded")
	epic := addEpic(t, "an epic", "--goal", "- goal", "--body", "- body")
	for _, args := range [][]string{
		{"edit", id, "--body", "- replaced"},
		{"check", id, "--add", "- appended"},
		{"check", id, "0", "--reword", "- reworded"},
		{"set", id, "--title", "- retitled"},
		{"move", id, "ready", "--note", "- why"},
		{"done", id, "--note", "- closed"},
		{"epic", "set", epic, "--title", "- epic", "--goal", "- new goal"},
	} {
		if _, stderr, code := runSplit(t, args...); code != 0 {
			t.Errorf("%q exit %d: %s", args, code, stderr)
		}
	}
}

// `check <id> <n> --off` unchecks, and its line said `checked`: the one mode
// whose human line named the opposite of what it did. Each mode names itself.
func TestCLICheckLineNamesWhatItDid(t *testing.T) {
	initStore(t)
	id := addTask(t, "steps", "--check", "one")
	for _, c := range []struct {
		args []string
		verb string
	}{
		{[]string{"check", id, "0"}, "checked"},
		{[]string{"check", id, "0", "--off"}, "unchecked"},
		{[]string{"check", id, "--add", "two"}, "checklist+"},
		{[]string{"check", id, "1", "--reword", "TWO"}, "checklist~"},
		{[]string{"check", id, "1", "--rm"}, "checklist-"},
	} {
		if out := mustRun(t, c.args...); !strings.HasPrefix(out, c.verb+" "+id) {
			t.Errorf("%q printed %q, want it to open %q", c.args, out, c.verb+" "+id)
		}
	}
	var env struct {
		After struct {
			Checklist []struct {
				Done bool `json:"done"`
			} `json:"checklist"`
		} `json:"after"`
	}
	mustRun(t, "check", id, "0")
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "check", id, "0", "--off")), &env); err != nil || len(env.After.Checklist) != 1 || env.After.Checklist[0].Done {
		t.Errorf("--json after --off = %+v (%v), want the item not done", env, err)
	}
}

// TestCLIChecklistModes pins t-abj3 (c-extra): `add --check` seeds items, and
// `check --reword`/`--rm` edit them by index.
func TestCLIChecklistModes(t *testing.T) {
	initStore(t)
	id := addTask(t, "steps", "--check", "one", "--check", "two")

	out, _ := run(t, "--json", "show", id)
	if !strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Fatalf("add --check should seed items:\n%s", out)
	}

	if _, code := run(t, "check", id, "0", "--reword", "ONE"); code != 0 {
		t.Fatalf("check --reword exit %d", code)
	}
	if _, code := run(t, "check", id, "1", "--rm"); code != 0 {
		t.Fatalf("check --rm exit %d", code)
	}
	out, _ = run(t, "--json", "show", id)
	var task struct {
		Checklist []struct {
			Text string `json:"text"`
		} `json:"checklist"`
	}
	if err := json.Unmarshal([]byte(out), &task); err != nil {
		t.Fatalf("parse show --json: %v\n%s", err, out)
	}
	if len(task.Checklist) != 1 || task.Checklist[0].Text != "ONE" {
		t.Errorf("after reword+rm want [ONE], got %+v", task.Checklist)
	}
	// mode flags are mutually exclusive.
	if _, code := run(t, "check", id, "0", "--rm", "--reword", "x"); code != int(core.CodeValidation) {
		t.Errorf("--rm + --reword should be exit 2, got %d", code)
	}
}

// TestCLICheckAddRepeatable pins that `check --add A --add B` appends BOTH items
// (was: cobra StringVar kept only the last), and that a comma inside an item is
// preserved verbatim — i.e. the flag is StringArrayVar, not StringSliceVar which
// would wrongly split free-text on commas. Regression for t-hgxw leg (c).
func TestCLICheckAddRepeatable(t *testing.T) {
	initStore(t)
	id := addTask(t, "task")
	out, code := run(t, "--json", "check", id, "--add", "buy milk, eggs", "--add", "second")
	if code != 0 {
		t.Fatalf("check --add exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, "buy milk, eggs") || !strings.Contains(out, "second") {
		t.Errorf("both --add items should be appended verbatim (comma not split):\n%s", out)
	}
	// An empty --add is a validation error (exit 2), never a silent mode switch —
	// see TestCLICheckAddEmptyIsExit2NotToggle for the with-index regression.
	if _, code := run(t, "check", id, "--add", ""); code != int(core.CodeValidation) {
		t.Errorf(`check --add "" should exit 2, got %d`, code)
	}
}

// TestCLICheckAddEmptyIsExit2NotToggle is the t-fr3e regression: `check <id>
// <idx> --add ""` used to DROP the blank add, fall through to the toggle path,
// and mark item <idx> DONE at exit 0 — an empty value silently switching the
// command's mode. It must exit 2 and leave the item untouched.
func TestCLICheckAddEmptyIsExit2NotToggle(t *testing.T) {
	initStore(t)
	id := addTask(t, "task")
	if _, code := run(t, "check", id, "--add", "step one"); code != 0 {
		t.Fatalf("seed --add exit = %d", code)
	}
	if _, code := run(t, "check", id, "0", "--add", ""); code != int(core.CodeValidation) {
		t.Fatalf(`check <id> 0 --add "" must exit 2, got %d`, code)
	}
	out, code := run(t, "--json", "show", id)
	if code != 0 {
		t.Fatalf("show exit = %d:\n%s", code, out)
	}
	var task struct {
		Checklist []struct {
			Text string `json:"text"`
			Done bool   `json:"done"`
		} `json:"checklist"`
	}
	if err := json.Unmarshal([]byte(out), &task); err != nil {
		t.Fatalf("parse show: %v\n%s", err, out)
	}
	if len(task.Checklist) != 1 {
		t.Fatalf("want 1 checklist item, got %d:\n%s", len(task.Checklist), out)
	}
	if task.Checklist[0].Done {
		t.Error(`item 0 was toggled done by an empty --add "" (t-fr3e mode-switch regression)`)
	}
	// --reword "" is the same class: an explicit empty value is exit 2.
	if _, code := run(t, "check", id, "0", "--reword", ""); code != int(core.CodeValidation) {
		t.Errorf(`check <id> 0 --reword "" should exit 2, got %d`, code)
	}
}

func TestCLICheckOutOfRangeExit2(t *testing.T) {
	initStore(t)
	id := addTask(t, "task", "--lane", "ready")
	run(t, "check", id, "--add", "step one")
	// index 5 is out of range -> validation error exit 2 (not a silent exit 0).
	if _, code := run(t, "check", id, "5"); code != int(core.CodeValidation) {
		t.Errorf("out-of-range check should exit 2, got %d", code)
	}
	if _, code := run(t, "check", id, "0"); code != 0 {
		t.Errorf("in-range check should exit 0, got %d", code)
	}
}

// t-25cv: `check <id> 1` meant as "the first item". On a one-item list the
// refusal said `index 1 out of range (have 1 item(s))` — a count that reads as
// enough — and never the base. Every index mode names the base and the range;
// an empty checklist names the write that starts one.
func TestCLICheckOutOfRangeNamesTheBase(t *testing.T) {
	initStore(t)
	id := addTask(t, "steps", "--check", "only")
	for _, args := range [][]string{
		{"check", id, "1"},
		{"check", id, "1", "--off"},
		{"check", id, "1", "--rm"},
		{"check", id, "1", "--reword", "x"},
	} {
		fe, _ := runErr(t, args...)
		if exitOf(fe) != int(core.CodeValidation) || !strings.Contains(fe.Msg, "checklist index 1 out of range: the index is zero-based (0..0 for 1 item(s))") || !strings.Contains(fe.Msg, "`furrow show "+id+"`") {
			t.Errorf("%q: want exit 2 with the base and the range, got %v", args, fe)
		}
	}
	mustRun(t, "check", id, "--add", "second", "--add", "third")
	if fe, _ := runErr(t, "check", id, "3"); fe == nil || !strings.Contains(fe.Msg, "(0..2 for 3 item(s))") {
		t.Errorf("the range follows the list: %v", fe)
	}
	bare := addTask(t, "no steps")
	if fe, _ := runErr(t, "check", bare, "0"); exitOf(fe) != int(core.CodeValidation) || !strings.Contains(fe.Msg, "the task has no checklist items (`furrow check "+bare+" --add <text>` adds one)") {
		t.Errorf("an empty checklist names the write that starts one: %v", fe)
	}
}

// t-25cv: on a list of two or more the same slip is IN range: `check <id> 1`
// marked the second item and printed `checked <id>  <title>`, a success that
// named no item. Each mode echoes the item it touched under its line, drawn as
// `show` draws it (index, box, text), so the wrong row is on the screen.
func TestCLICheckEchoesTheItemItTouched(t *testing.T) {
	initStore(t)
	id := addTask(t, "steps", "--check", "first", "--check", "second", "--check", "third")
	line := "  steps\n"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"check", id, "1"}, "checked " + id + line + "  1  [x] second\n"},
		{[]string{"check", id, "1", "--off"}, "unchecked " + id + line + "  1  [ ] second\n"},
		{[]string{"check", id, "2", "--reword", "third, reworded"}, "checklist~ " + id + line + "  2  [ ] third, reworded\n"},
		{[]string{"check", id, "--add", "fourth", "--add", "fifth"}, "checklist+ " + id + line + "  3  [ ] fourth\n  4  [ ] fifth\n"},
		{[]string{"check", id, "0", "--rm"}, "checklist- " + id + line + "  0  [ ] first  (removed)\n"},
	} {
		if got := mustRun(t, c.args...); got != c.want {
			t.Errorf("%q printed\n%q\nwant\n%q", c.args, got, c.want)
		}
	}
	// The row is `show`'s own: the same index beside the same text.
	if got := mustRun(t, "show", id); !strings.Contains(got, "  0  [ ] second\n") {
		t.Errorf("show draws the row the same way:\n%s", got)
	}
	// --json is the envelope alone: before and after carry the checklist.
	if got := mustRun(t, "--json", "check", id, "0"); strings.Contains(got, "[x] second") || !json.Valid([]byte(got)) {
		t.Errorf("--json must stay one JSON value:\n%s", got)
	}
}

func TestCLIDepAddRemove(t *testing.T) {
	initStore(t)
	base := addTask(t, "base", "--lane", "ready")
	dependent := addTask(t, "dependent", "--lane", "ready")

	// add a dep, then confirm `next` blocks the dependent until base is done.
	if _, code := run(t, "set", dependent, "--add-dep", base); code != 0 {
		t.Fatalf("dep add exit = %d", code)
	}
	out, _ := run(t, "next", "--ndjson")
	if strings.Contains(out, "dependent") {
		t.Errorf("dependent should be blocked after --add-dep wired the edge:\n%s", out)
	}

	// self-dep and cycle are validation errors (exit 2).
	if _, code := run(t, "set", base, "--add-dep", base); code != int(core.CodeValidation) {
		t.Errorf("self-dep should exit 2, got %d", code)
	}
	if _, code := run(t, "set", base, "--add-dep", dependent); code != int(core.CodeValidation) {
		t.Errorf("cycle-creating dep should exit 2, got %d", code)
	}

	// remove it; the dependent becomes actionable again.
	if _, code := run(t, "set", dependent, "--rm-dep", base); code != 0 {
		t.Fatalf("--rm-dep exit = %d", code)
	}
	out, _ = run(t, "next", "--ndjson")
	if !strings.Contains(out, "dependent") {
		t.Errorf("dependent should be actionable after the dep was removed:\n%s", out)
	}
	// Removing a dep the task does not hold is a no-op, as it is for every
	// list `set` edits: exit 0, nothing in `changed`.
	if env := setOne(t, dependent, "--rm-dep", base); len(env.Changed) != 0 {
		t.Errorf("removing a dep not held should change nothing, got %v", env.Changed)
	}
}

func TestCLISetLabelAddRemove(t *testing.T) {
	initStore(t)
	id := addTask(t, "task", "--lane", "ready", "-l", "chord", "-l", "shared")

	res := setOne(t, id, "--add-label", "sill", "--rm-label", "chord")
	if got := strings.Join(res.After.Labels, ","); got != "shared,sill" {
		t.Errorf("after labels = %q, want %q", got, "shared,sill")
	}
	if !slices.Contains(res.Changed, "labels") {
		t.Errorf("changed should include \"labels\": %v", res.Changed)
	}

	// no edit flag is a bad-usage error (exit 2).
	if _, code := run(t, "set", id); code != int(core.CodeValidation) {
		t.Errorf("set with no flags should exit 2, got %d", code)
	}
	// unknown id is not-found (exit 1).
	if _, code := run(t, "set", "t-9999", "--add-label", "x"); code != int(core.CodeNotFound) {
		t.Errorf("set on unknown id should exit 1, got %d", code)
	}
}

func TestCLIBatchAddStdin(t *testing.T) {
	initStore(t)
	out, code := runIn(t, "alpha\nbeta\n\ngamma\n", "--ndjson", "add", "--stdin", "--lane", "ready")
	if code != 0 {
		t.Fatalf("batch add exit = %d:\n%s", code, out)
	}
	// the blank line is skipped -> exactly 3 created tasks (one NDJSON line each).
	lines := 0
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(l) != "" {
			lines++
		}
	}
	if lines != 3 {
		t.Errorf("expected 3 created tasks, got %d:\n%s", lines, out)
	}
	ls, _ := run(t, "--ndjson", "ls", "--lane", "ready")
	for _, want := range []string{"alpha", "beta", "gamma"} {
		if !strings.Contains(ls, want) {
			t.Errorf("ready lane should contain %q:\n%s", want, ls)
		}
	}
	// --stdin combined with positional args is a usage error.
	if _, code := runIn(t, "x\n", "add", "--stdin", "extra"); code != int(core.CodeValidation) {
		t.Errorf("--stdin with title args should exit 2, got %d", code)
	}
}

func TestCLIValueEffort(t *testing.T) {
	initStore(t)
	id := addTask(t, "estimate me", "--lane", "ready")

	res := setOne(t, id, "--value", "4")
	if res.After.Value == nil || *res.After.Value != 4 {
		t.Errorf("value should be 4, got %v", res.After.Value)
	}
	if !slices.Contains(res.Changed, "value") {
		t.Errorf("changed should list value, got %v", res.Changed)
	}

	res = setOne(t, id, "--effort", "2")
	if res.After.Effort == nil || *res.After.Effort != 2 {
		t.Errorf("effort should be 2, got %v", res.After.Effort)
	}

	// show --json carries both (so ROI = value/effort is derivable downstream).
	out, _ := run(t, "show", id, "--json")
	if !strings.Contains(out, `"value": 4`) || !strings.Contains(out, `"effort": 2`) {
		t.Errorf("show --json missing value/effort:\n%s", out)
	}

	// clamp-don't-reject: 9 lands as 5.
	res = setOne(t, id, "--value", "9")
	if res.After.Value == nil || *res.After.Value != 5 {
		t.Errorf("out-of-range value should clamp to 5, got %v", res.After.Value)
	}

	// --clear-value returns the task to unset.
	res = setOne(t, id, "--clear-value")
	if res.After.Value != nil {
		t.Errorf("--clear-value should unset value, got %v", res.After.Value)
	}
}

func TestCLIAddWithEstimate(t *testing.T) {
	initStore(t)
	out, code := run(t, "--json", "add", "scoped", "--lane", "ready", "--value", "3", "--effort", "2")
	if code != 0 {
		t.Fatalf("add exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, `"value": 3`) || !strings.Contains(out, `"effort": 2`) {
		t.Errorf("add --json missing value/effort:\n%s", out)
	}
}

// bite-exempt: characterisation — pflag already refused both spellings.
func TestCLIValueRequiresAScore(t *testing.T) {
	initStore(t)
	id := addTask(t, "x", "--lane", "ready")
	// --value with no score is a usage error, and so is a score beside the clear.
	if _, code := run(t, "set", id, "--value"); code != int(core.CodeValidation) {
		t.Errorf("--value with no score should exit 2, got %d", code)
	}
	if _, code := run(t, "set", id, "--value", "3", "--clear-value"); code != int(core.CodeValidation) {
		t.Errorf("--value beside --clear-value should exit 2, got %d", code)
	}
}

func TestCLISetTitle(t *testing.T) {
	initStore(t)
	id := addTask(t, "old title", "--lane", "ready") // body seeded "# old title\n"

	out, code := run(t, "set", id, "--title", "a brand new title")
	if code != 0 {
		t.Fatalf("set --title exit = %d:\n%s", code, out)
	}
	if !strings.Contains(out, "set "+id) || !strings.Contains(out, "a brand new title") {
		t.Errorf("unexpected set --title output:\n%s", out)
	}

	// The shard title moved...
	out, _ = run(t, "--json", "show", id)
	if !strings.Contains(out, `"title": "a brand new title"`) {
		t.Errorf("show does not reflect the new title:\n%s", out)
	}
	// ...and the body heading was synced on disk (real fsstore, not memstore).
	body, err := os.ReadFile(filepath.Join(os.Getenv(app.EnvDir), "bodies", id+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "# a brand new title\n" {
		t.Errorf("body heading not synced on disk, got %q", string(body))
	}

	// An empty title is a usage error that names the flag.
	fe, _ := runErr(t, "set", id, "--title", "")
	if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "--title") {
		t.Errorf("set --title '' want exit 2 naming the flag, got %+v", fe)
	}
}

func TestCLIShowDisplaysEstimate(t *testing.T) {
	initStore(t)
	id := addTask(t, "x", "--lane", "ready", "--value", "4", "--effort", "2")
	out, code := run(t, "show", id) // human output (no --json)
	if code != 0 {
		t.Fatalf("show exit = %d:\n%s", code, out)
	}
	for _, want := range []string{"value:", "effort:", "roi:"} {
		if !strings.Contains(out, want) {
			t.Errorf("human show should display %q:\n%s", want, out)
		}
	}
}

// `furrow edit <id>` with no TTY prints the body file path instead of launching
// $EDITOR — the contract an agent depends on to read and edit the body
// directly. It had no test at any layer, so nothing caught a regression in the
// one shape a non-interactive caller sees.
//
// bite-exempt: characterization. This pins shipped, documented behaviour that
// nothing tested; there is no accompanying production change to fail without.
func TestCLIEditNoTTYPrintsBodyPath(t *testing.T) {
	initStore(t)
	id := addTask(t, "editable")

	out, code := run(t, "edit", id)
	if code != int(core.CodeOK) {
		t.Fatalf("edit should exit 0 with no TTY, got %d:\n%s", code, out)
	}
	path := strings.TrimSpace(out)
	want := filepath.Join(os.Getenv(app.EnvDir), "bodies", id+".md")
	if path != want {
		t.Errorf("edit printed %q, want the body file %q", path, want)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the printed path must exist: %v", err)
	}

	// --json emits the same path as an object, since --json is honored wherever
	// furrow emits JSON — not just on the read commands.
	out, code = run(t, "--json", "edit", id)
	if code != int(core.CodeOK) {
		t.Fatalf("edit --json exit = %d:\n%s", code, out)
	}
	var got struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("edit --json should be an object: %v\n%s", err, out)
	}
	if got.Path != want {
		t.Errorf("edit --json path = %q, want %q", got.Path, want)
	}

	// A body deleted by hand is recreated rather than handing back a path to
	// nothing — an editor opening a missing file is how an edit lands nowhere.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, code := run(t, "edit", id); code != int(core.CodeOK) {
		t.Fatalf("edit should recreate a missing body, exit = %d", code)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("edit must recreate the missing body: %v", err)
	}

	// An unknown id is exit 1 (a specifically requested id), never a path.
	if out, code := run(t, "edit", "t-nope1"); code != int(core.CodeNotFound) {
		t.Errorf("edit on an unknown id should exit 1, got %d:\n%s", code, out)
	}
}
