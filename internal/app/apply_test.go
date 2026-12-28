package app

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// newSeededApp builds an App over a memstore with deterministic sequential ids
// (t-00001, t-00002, …) so directive links can be built against known ids.
func bodyLink(id string) string {
	return "https://github.com/akira-toriyama/projects/blob/main/.furrow/bodies/" + id + ".md"
}

func TestParseDirectives(t *testing.T) {
	text := "Implements the thing.\n\n" +
		"SetLane-task: " + bodyLink("t-0011") + " done\n" +
		"- SetLane-task: t-0042 in-progress\n" +
		"> SetLane-task: " + bodyLink("t-00007") + "\r\n" + // a PR body arrives with CRLF
		"setlane-TASK: t-0050 ready\n" +
		"this is not a directive\n"

	ds := parseDirectives(text)
	if len(ds) != 4 {
		t.Fatalf("expected 4 directives, got %d: %+v", len(ds), ds)
	}
	for i, d := range ds {
		if d.Unreadable {
			t.Errorf("d%d = %+v, want a readable directive", i, d)
		}
	}
	if ds[0].ID != "t-0011" || ds[0].Lane != "done" {
		t.Errorf("d0 = %+v, want id t-0011 lane done", ds[0])
	}
	if ds[1].ID != "t-0042" || ds[1].Lane != "in-progress" {
		t.Errorf("d1 = %+v, want id t-0042 lane in-progress (bare id + markdown bullet)", ds[1])
	}
	if ds[2].ID != "t-00007" || ds[2].Lane != "" {
		t.Errorf("d2 = %+v, want id t-00007 no lane (annotate-only)", ds[2])
	}
	if ds[3].ID != "t-0050" || ds[3].Lane != "ready" {
		t.Errorf("d3 = %+v, want id t-0050 lane ready (the keyword's letter case is free)", ds[3])
	}
}

// A line that reads as a directive to its author and is not one used to match
// nothing: the apply said "no directives found", exited 0, and the PR merged
// with its task left where it was. The keyword's rename (SetStatus-task, a
// task's lane being `status` until schema v13) would have made every footer
// written from habit that line (t-e2f8).
func TestParseDirectivesMarksAShapedLineItCannotRead(t *testing.T) {
	for _, line := range []string{
		"SetStatus-task: " + bodyLink("t-0011") + " done", // the keyword before v11
		"setstatus-task: t-0011 done",
		"- SetStatus-task: t-0011 done",
		"> SetLanes-task: t-0011 done",
		"Set-Lane-task: t-0011 done",
		"SetLane-tasks: t-0011 done",
		"SetLane-task : t-0011 done", // a blank before the colon
		"SetLane-task:",              // names no task
		"SetLane-task:   \r",
	} {
		ds := parseDirectives("intro\n" + line + "\noutro\n")
		if len(ds) != 1 || !ds[0].Unreadable || ds[0].ID != "" || ds[0].Raw != strings.TrimSpace(line) {
			t.Errorf("%q: want one unreadable directive carrying the line, got %+v", line, ds)
		}
	}

	// Prose is not looked at: a line is a candidate only when its FIRST word
	// starts with `Set`, contains `-task` and is followed by a colon.
	for _, line := range []string{
		"Use SetStatus-task: t-0011 done in the footer",
		"`SetStatus-task: t-0011 done`",
		"SetStatus-task t-0011 done",
		"Settings: task t-0011 done",
		"Set the lane with SetLane-task: t-0011 done",
		"Reset-task: t-0011 done",
		"Status-task: t-0011 done",
	} {
		if ds := parseDirectives(line + "\n"); len(ds) != 0 {
			t.Errorf("%q is prose and must match nothing, got %+v", line, ds)
		}
	}
}

// The unreadable line is one failed outcome among the others, in the order
// written: the valid directives beside it still apply.
func TestApplyReportsAShapedLineItCannotReadAndAppliesTheRest(t *testing.T) {
	a := newSeededApp()
	tk, _ := a.Add("ship", AddOpts{Lane: "ready"})
	old, _ := a.Add("written from habit", AddOpts{Lane: "ready"})

	text := "SetStatus-task: " + bodyLink(old.ID) + " done\n" +
		"SetLane-task: " + bodyLink(tk.ID) + " done\n"
	for _, run := range []struct {
		name string
		do   func(string, string, ApplyMode, string) (ApplyResult, error)
	}{{"dry run", a.PreviewDirectives}, {"apply", a.ApplyDirectives}} {
		res, err := run.do(text, "furrow#42", OnMerge, "")
		if err != nil {
			t.Fatalf("%s: %v", run.name, err)
		}
		if len(res.Outcomes) != 2 {
			t.Fatalf("%s: want 2 outcomes, got %+v", run.name, res.Outcomes)
		}
		bad, good := res.Outcomes[0], res.Outcomes[1]
		if bad.Action != "error" || bad.ID != "" || bad.Kind != core.KindValidation || bad.Code != int(core.CodeValidation) {
			t.Errorf("%s: the old keyword want an error outcome with no id, kind validation, exit 2, got %+v", run.name, bad)
		}
		for _, want := range []string{"SetStatus-task: " + bodyLink(old.ID) + " done", "`SetLane-task: <body URL or id> [<lane>]`"} {
			if !strings.Contains(bad.Error, want) {
				t.Errorf("%s: the message must quote the line and name the directive, missing %q in %q", run.name, want, bad.Error)
			}
		}
		if good.Action != "moved" || good.ID != tk.ID || good.To != "done" {
			t.Errorf("%s: the valid directive still applies, got %+v", run.name, good)
		}
		if res.WorstCode() == int(core.CodeOK) {
			t.Errorf("%s: an unreadable line must fail the run", run.name)
		}
	}
	if got, _, _ := a.Get(tk.ID); got.Lane != "done" {
		t.Errorf("the valid directive's task should be done, got %s", got.Lane)
	}
	if got, body, _ := a.Get(old.ID); got.Lane != "ready" || strings.Contains(body, "furrow#42") {
		t.Errorf("the old keyword must not be read: lane %s, body %q", got.Lane, body)
	}
}

func TestApplyOnMergeMovesToLaneAndAnnotates(t *testing.T) {
	a := newSeededApp()
	tk, _ := a.Add("ship", AddOpts{Lane: "ready"})

	res, err := a.ApplyDirectives("SetLane-task: "+bodyLink(tk.ID)+" done", "furrow#42", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Outcomes) != 1 || res.Outcomes[0].Action != "moved" || res.Outcomes[0].To != "done" {
		t.Fatalf("expected one moved->done outcome, got %+v", res.Outcomes)
	}
	got, body, _ := a.Get(tk.ID)
	if got.Lane != "done" || got.Closed == nil {
		t.Errorf("merge with done should set lane=done + Closed: %+v", got)
	}
	if !strings.Contains(body, "furrow#42") || !strings.Contains(body, "merged") {
		t.Errorf("body should record the merged PR, got %q", body)
	}
}

func TestApplyOnMergeNoLaneAnnotatesOnly(t *testing.T) {
	a := newSeededApp()
	tk, _ := a.Add("refd", AddOpts{Lane: "ready"})

	res, err := a.ApplyDirectives("SetLane-task: "+bodyLink(tk.ID), "furrow#7", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcomes[0].Action != "annotated" {
		t.Fatalf("no-lane merge should annotate only, got %+v", res.Outcomes[0])
	}
	got, _, _ := a.Get(tk.ID)
	if got.Lane != "ready" {
		t.Errorf("lane must be unchanged on a no-lane (referenced) merge, got %q", got.Lane)
	}
}

func TestApplyOnOpenNudgesToInProgressNotDone(t *testing.T) {
	a := newSeededApp()
	tk, _ := a.Add("wip", AddOpts{Lane: "ready"})

	res, err := a.ApplyDirectives("SetLane-task: "+bodyLink(tk.ID)+" done", "furrow#9", OnOpen, "")
	if err != nil {
		t.Fatal(err)
	}
	got, body, _ := a.Get(tk.ID)
	if got.Lane != "in-progress" {
		t.Errorf("open should nudge to in-progress, not the merge target; got %q", got.Lane)
	}
	if got.Closed != nil {
		t.Errorf("open must never stamp Closed: %v", got.Closed)
	}
	if res.Outcomes[0].To != "in-progress" {
		t.Errorf("outcome should report in-progress, got %+v", res.Outcomes[0])
	}
	if !strings.Contains(body, "opened") {
		t.Errorf("body should record the opened PR, got %q", body)
	}
}

func TestApplyOnOpenSkipsTerminalTask(t *testing.T) {
	a := newSeededApp()
	tk, _ := a.Add("already done", AddOpts{Lane: "ready"})
	a.Done(tk.ID)

	res, err := a.ApplyDirectives("SetLane-task: "+bodyLink(tk.ID)+" done", "furrow#11", OnOpen, "")
	if err != nil {
		t.Fatal(err)
	}
	got, _, _ := a.Get(tk.ID)
	if got.Lane != "done" {
		t.Errorf("opening a PR must not move a terminal task out of done, got %q", got.Lane)
	}
	// it still records the event (annotation), but does not move.
	if res.Outcomes[0].Action == "moved" {
		t.Errorf("terminal task should not be moved on open, got %+v", res.Outcomes[0])
	}
}

func TestApplyUnknownIDAndLaneAreNonFatal(t *testing.T) {
	a := newSeededApp()
	good, _ := a.Add("good", AddOpts{Lane: "ready"})

	text := "SetLane-task: " + bodyLink("t-99999") + " done\n" + // unknown id -> NotFound (1)
		"SetLane-task: " + bodyLink(good.ID) + " ghostlane\n" + // unknown lane -> Validation (2)
		"SetLane-task: " + bodyLink(good.ID) + " done\n" // valid -> applied

	res, err := a.ApplyDirectives(text, "furrow#1", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Outcomes) != 3 {
		t.Fatalf("want 3 outcomes, got %d", len(res.Outcomes))
	}
	if res.Outcomes[0].Code != 1 {
		t.Errorf("unknown id should be code 1 (not-found), got %+v", res.Outcomes[0])
	}
	if res.Outcomes[1].Code != 2 {
		t.Errorf("unknown lane should be code 2 (validation), got %+v", res.Outcomes[1])
	}
	// the unknown-lane directive carries the configured lanes as candidates, so a
	// batch consumer branches on the array not the prose (t-bec7).
	if !reflect.DeepEqual(res.Outcomes[1].Candidates, a.Cfg.Lanes) {
		t.Errorf("unknown-lane outcome should carry lane candidates, got %v", res.Outcomes[1].Candidates)
	}
	if res.Outcomes[2].Action != "moved" || res.Outcomes[2].To != "done" {
		t.Errorf("the valid directive should still apply, got %+v", res.Outcomes[2])
	}
	if res.WorstCode() != 2 {
		t.Errorf("WorstCode should be 2 (validation), got %d", res.WorstCode())
	}
	// the valid one really did move despite the earlier failures.
	if got, _, _ := a.Get(good.ID); got.Lane != "done" {
		t.Errorf("valid directive should have closed the task, got %q", got.Lane)
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	a := newSeededApp()
	tk, _ := a.Add("idem", AddOpts{Lane: "ready"})
	directive := "SetLane-task: " + bodyLink(tk.ID) + " done"

	if _, err := a.ApplyDirectives(directive, "furrow#5", OnMerge, ""); err != nil {
		t.Fatal(err)
	}
	_, body1, _ := a.Get(tk.ID)

	res2, err := a.ApplyDirectives(directive, "furrow#5", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	_, body2, _ := a.Get(tk.ID)

	if body1 != body2 {
		t.Errorf("re-running the same merge must not duplicate the annotation:\n1: %q\n2: %q", body1, body2)
	}
	// Second run: already in the target lane → no move (no `updated` churn) and
	// the annotation already exists → a true no-op reported as "skipped".
	if res2.Outcomes[0].Action != "skipped" {
		t.Errorf("idempotent re-run should skip the move, got action=%q (%+v)", res2.Outcomes[0].Action, res2.Outcomes[0])
	}
	if res2.Outcomes[0].Note != "" {
		t.Errorf("idempotent re-run should add no new note, got %+v", res2.Outcomes[0])
	}
}

func TestApplyNoDirectivesIsCleanNoop(t *testing.T) {
	a := newSeededApp()
	res, err := a.ApplyDirectives("just a normal PR body, nothing to see", "furrow#3", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Outcomes) != 0 || res.WorstCode() != 0 {
		t.Errorf("no directives should yield an empty, ok result, got %+v", res)
	}
}

// TestPreviewDirectivesMatchesTheApplyWithoutWriting pins the dry-run contract: the
// preview's outcomes are the real apply's outcomes (id, lane, action, to, note,
// error, code, candidates — everything but dry_run), and the store is untouched
// by the preview. Both halves on one fixture: the preview only proves
// something because the same text then applies for real and matches.
func TestPreviewDirectivesMatchesTheApplyWithoutWriting(t *testing.T) {
	a := newSeededApp()
	good, _ := a.Add("ship", AddOpts{Lane: "ready"})
	same, _ := a.Add("already there", AddOpts{Lane: "done"})
	text := "SetLane-task: " + bodyLink(good.ID) + " done\n" +
		"SetLane-task: " + bodyLink(same.ID) + " done\n" + // already in lane: no change
		"SetLane-task: " + bodyLink("t-99999") + " done\n" + // unknown id
		"SetLane-task: " + bodyLink(good.ID) + " ghostlane\n" // unknown lane

	before, beforeBody, _ := a.Get(good.ID)
	preview, err := a.PreviewDirectives(text, "furrow#42", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	if !preview.DryRun {
		t.Errorf("preview must be marked dry_run, got %+v", preview)
	}
	after, afterBody, _ := a.Get(good.ID)
	if !reflect.DeepEqual(before, after) || beforeBody != afterBody {
		t.Errorf("preview wrote to the store:\nbefore %+v %q\nafter  %+v %q", before, beforeBody, after, afterBody)
	}
	if preview.WorstCode() == 0 {
		t.Errorf("preview must carry the validation exit code, got outcomes %+v", preview.Outcomes)
	}

	real, err := a.ApplyDirectives(text, "furrow#42", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	real.DryRun = true
	if !reflect.DeepEqual(preview, real) {
		t.Errorf("preview should equal the real apply's report:\npreview %+v\nreal    %+v", preview, real)
	}
	if got, _, _ := a.Get(good.ID); got.Lane != "done" {
		t.Errorf("the real apply after the preview should still move, got %q", got.Lane)
	}
}

// A second preview after the real apply reports "no change": the lane is
// already reached and the annotation line is already in the body.
func TestPreviewDirectivesIsIdempotentLikeApply(t *testing.T) {
	a := newSeededApp()
	tk, _ := a.Add("ship", AddOpts{Lane: "ready"})
	text := "SetLane-task: " + bodyLink(tk.ID) + " done"
	if _, err := a.ApplyDirectives(text, "furrow#42", OnMerge, ""); err != nil {
		t.Fatal(err)
	}
	preview, err := a.PreviewDirectives(text, "furrow#42", OnMerge, "")
	if err != nil {
		t.Fatal(err)
	}
	if o := preview.Outcomes[0]; o.Action != "skipped" || o.To != "done" || o.Note != "" {
		t.Errorf("re-preview should be a no-op projection, got %+v", o)
	}
}

// TestApplyLaneIsTheMergeTarget pins what a directive's lane means: the task's
// merge target. Open nudges only for a target that is the task's work (the done
// lane, or a non-terminal lane at or after the open lane), merge never reopens
// a terminal task (a terminal target still applies), and every deliberate
// non-move says why in Kept. Each row runs
// the preview first and then the real apply on the same store, so the dry-run
// is held to the identical decision. The two measured accidents (t-9vtf) are
// the "backlog footer" and "done task" rows.
func TestApplyLaneIsTheMergeTarget(t *testing.T) {
	cases := []struct {
		name     string
		from     string // the task's lane when the event fires
		lane     string // the footer's lane
		mode     ApplyMode
		want     string // the task's lane afterwards
		action   string
		kept     string
		annotate string // the body line the event records
	}{
		{"open with a backlog footer keeps a backlog task", "backlog", "backlog", OnOpen, "backlog", "annotated", KeptTargetBeforeOpenLane, "- 🚧 `x#1` opened"},
		{"open with an inbox footer keeps a ready task", "ready", "inbox", OnOpen, "ready", "annotated", KeptTargetBeforeOpenLane, "- 🚧 `x#1` opened"},
		{"open with an icebox footer keeps a ready task", "ready", "icebox", OnOpen, "ready", "annotated", KeptTargetParked, "- 🚧 `x#1` opened"},
		{"open with a waiting footer keeps a backlog task", "backlog", "waiting", OnOpen, "backlog", "annotated", KeptTargetParked, "- 🚧 `x#1` opened"},
		{"open with a done footer nudges", "ready", "done", OnOpen, "in-progress", "moved", "", "- 🚧 `x#1` opened"},
		{"open with an in-progress footer nudges", "backlog", "in-progress", OnOpen, "in-progress", "moved", "", "- 🚧 `x#1` opened"},
		{"open never nudges a done task", "done", "done", OnOpen, "done", "annotated", KeptTaskTerminal, "- 🚧 `x#1` opened"},
		{"merge with an in-progress footer keeps a done task", "done", "in-progress", OnMerge, "done", "annotated", KeptTaskTerminal, "- 🔗 `x#1` merged"},
		{"merge with a backlog footer keeps an icebox task", "icebox", "backlog", OnMerge, "icebox", "annotated", KeptTaskTerminal, "- 🔗 `x#1` merged"},
		{"merge with a done footer closes an icebox task", "icebox", "done", OnMerge, "done", "moved", "", "- ✅ `x#1` merged → `done`"},
		{"merge with a done footer closes a waiting task", "waiting", "done", OnMerge, "done", "moved", "", "- ✅ `x#1` merged → `done`"},
		{"merge with an icebox footer parks a done task", "done", "icebox", OnMerge, "icebox", "moved", "", "- ✅ `x#1` merged → `icebox`"},
		{"merge with a done footer closes an in-progress task", "in-progress", "done", OnMerge, "done", "moved", "", "- ✅ `x#1` merged → `done`"},
		{"merge with a backlog footer moves an in-progress task", "in-progress", "backlog", OnMerge, "backlog", "moved", "", "- ✅ `x#1` merged → `backlog`"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newSeededApp()
			tk, err := a.Add("task", AddOpts{Lane: c.from})
			if c.from == "done" {
				_, err = a.Done(tk.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			text := "SetLane-task: " + bodyLink(tk.ID) + " " + c.lane

			before, beforeBody, _ := a.Get(tk.ID)
			preview, err := a.PreviewDirectives(text, "x#1", c.mode, "")
			if err != nil {
				t.Fatal(err)
			}
			if after, afterBody, _ := a.Get(tk.ID); !reflect.DeepEqual(before, after) || beforeBody != afterBody {
				t.Fatalf("the preview wrote to the store")
			}
			res, err := a.ApplyDirectives(text, "x#1", c.mode, "")
			if err != nil {
				t.Fatal(err)
			}
			if res.DryRun = true; !reflect.DeepEqual(preview, res) {
				t.Errorf("the preview projected a different decision:\npreview %+v\nreal    %+v", preview.Outcomes, res.Outcomes)
			}

			o := res.Outcomes[0]
			if o.Action != c.action || o.Kept != c.kept || o.To != c.want || o.Code != 0 {
				t.Errorf("outcome = %+v; want action %q, kept %q, to %q, code 0", o, c.action, c.kept, c.want)
			}
			if res.WorstCode() != 0 {
				t.Errorf("a kept directive is not a failure: WorstCode = %d", res.WorstCode())
			}
			got, body, _ := a.Get(tk.ID)
			if got.Lane != c.want {
				t.Errorf("lane = %q, want %q", got.Lane, c.want)
			}
			if c.want == "done" && got.Closed == nil {
				t.Errorf("a task left in done must keep its closed stamp: %+v", got)
			}
			if !strings.Contains(body, c.annotate) {
				t.Errorf("body should record %q, got %q", c.annotate, body)
			}

			// The re-run of the same event writes nothing and still says why.
			again, err := a.ApplyDirectives(text, "x#1", c.mode, "")
			if err != nil {
				t.Fatal(err)
			}
			if o := again.Outcomes[0]; o.Action != "skipped" || o.Kept != c.kept || o.Note != "" {
				t.Errorf("re-run outcome = %+v; want skipped, kept %q, no note", o, c.kept)
			}
		})
	}
}

func footer(id, lane string) string {
	return "SetLane-task: " + bodyLink(id) + " " + lane + "\n"
}

// applyTwins builds two boards from one seed under one clock: the dry run
// goes on pre and the real apply on do, so an id the dry run drew cannot
// shift the draw of the apply it is compared with.
func applyTwins(t *testing.T, seed func(t *testing.T, a *App) string) (pre, do *App, text string) {
	t.Helper()
	pre, _ = newAppWith(seeded(), zone(jst))
	do, _ = newAppWith(seeded(), zone(jst))
	text = seed(t, pre)
	if again := seed(t, do); again != text {
		t.Fatalf("twins diverged: %q vs %q", text, again)
	}
	return pre, do, text
}

// asDryRun is the report a dry run of the same text must give: the real
// apply's, marked, with each close's repeat folded to the two flags.
func asDryRun(res ApplyResult) ApplyResult {
	res.DryRun = true
	res.Outcomes = slices.Clone(res.Outcomes)
	for i := range res.Outcomes {
		if o := &res.Outcomes[i]; o.Repeat != nil {
			o.WillRepeat, o.WillComplete = o.Repeat.Created != nil, o.Repeat.Completed
			o.Repeat = nil
		}
	}
	return res
}

// dryThenReal runs text as a dry run on pre, failing if pre's board changed,
// and for real on do.
func dryThenReal(t *testing.T, pre, do *App, text string) (dry, real ApplyResult) {
	t.Helper()
	before := storeBytes(t, pre)
	dry, err := pre.PreviewDirectives(text, "x#1", OnMerge, "")
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if storeBytes(t, pre) != before {
		t.Fatal("the dry run changed the board it previewed")
	}
	if real, err = do.ApplyDirectives(text, "x#1", OnMerge, ""); err != nil {
		t.Fatalf("apply: %v", err)
	}
	return dry, real
}

// A write-time refusal is the dry run's outcome too: the projection the dry
// run replaced reported each of these as "moved", exit 0, over an apply that
// records an error and exits 2.
func TestDryRunAgreesWithApplyOnWriteRefusals(t *testing.T) {
	cases := []struct {
		name string
		seed func(t *testing.T, a *App) string
	}{
		{"a refused close of a repeating task", func(t *testing.T, a *App) string {
			id := mustAdd(t, a, "water", AddOpts{Due: "2026-06-26", Repeat: "weekly"}).ID
			idx, err := a.Store.Load()
			if err != nil {
				t.Fatal(err)
			}
			bt, _ := idx.Find(id)
			bt.Due = nil // a shard furrow would not write
			if err := a.Store.Save(idx); err != nil {
				t.Fatal(err)
			}
			return footer(id, "done")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pre, do, text := applyTwins(t, c.seed)
			dry, real := dryThenReal(t, pre, do, text)
			if real.WorstCode() != int(core.CodeValidation) {
				t.Fatalf("the fixture's apply refused nothing: %+v", real.Outcomes)
			}
			if len(dry.Outcomes) != len(real.Outcomes) {
				t.Fatalf("dry run %d outcomes, apply %d", len(dry.Outcomes), len(real.Outcomes))
			}
			for i, r := range real.Outcomes {
				if d := dry.Outcomes[i]; d.Action != r.Action || d.Code != r.Code || d.Error != r.Error {
					t.Errorf("row %d: dry run %q code %d %q, apply %q code %d %q", i, d.Action, d.Code, d.Error, r.Action, r.Code, r.Error)
				}
			}
			if dry.WorstCode() != real.WorstCode() {
				t.Errorf("WorstCode: dry run %d, apply %d", dry.WorstCode(), real.WorstCode())
			}
			if want := asDryRun(real); !reflect.DeepEqual(dry, want) {
				t.Errorf("dry run %+v\nwant    %+v", dry.Outcomes, want.Outcomes)
			}
		})
	}
}

// A board one layout behind refuses the whole run, dry or not, before any
// directive is looked at: the snapshot the directives resolve against is a
// read, and an older board is not read. No row is recorded for it — a row
// would say the task was the problem.
func TestDryRunAndApplyBothRefuseABoardOneLayoutBehind(t *testing.T) {
	pre, do, text := applyTwins(t, func(t *testing.T, a *App) string {
		id := mustAdd(t, a, "ship", AddOpts{Lane: "ready"}).ID
		if err := a.Store.SetBoardVersion(core.SchemaVersion - 1); err != nil {
			t.Fatal(err)
		}
		return footer(id, "done")
	})
	_, dryErr := pre.PreviewDirectives(text, "x#1", OnMerge, "")
	_, realErr := do.ApplyDirectives(text, "x#1", OnMerge, "")
	for name, err := range map[string]error{"dry run": dryErr, "apply": realErr} {
		if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSchemaUpgradeRequired {
			t.Errorf("%s on an outdated board = %v, want schema-upgrade-required", name, err)
		}
	}
}

// One text naming one repeating task twice: the second directive of the dry
// run reads what its first staged, as the apply's reads what its first wrote,
// and neither the occurrence the first mints nor the line it appends lands.
func TestDryRunOfARepeatedFooterAgreesRowByRow(t *testing.T) {
	pre, do, text := applyTwins(t, func(t *testing.T, a *App) string {
		id := mustAdd(t, a, "water", AddOpts{Due: "2026-06-26", Repeat: "weekly"}).ID
		return footer(id, "done") + footer(id, "done")
	})
	dry, real := dryThenReal(t, pre, do, text)
	if len(real.Outcomes) != 2 || real.Outcomes[0].Repeat == nil || real.Outcomes[0].Repeat.Created == nil || real.Outcomes[0].Note == "" {
		t.Fatalf("the fixture's apply minted or appended nothing: %+v", real.Outcomes)
	}
	for i, o := range dry.Outcomes {
		if o.Repeat != nil {
			t.Errorf("row %d: a dry run carries repeat %+v", i, o.Repeat)
		}
	}
	if want := asDryRun(real); !reflect.DeepEqual(dry, want) {
		t.Errorf("dry run %+v\nwant    %+v", dry.Outcomes, want.Outcomes)
	}
	if !dry.Outcomes[0].WillRepeat {
		t.Errorf("the first close does not say it repeats: %+v", dry.Outcomes[0])
	}
}

// A directive in a closed code block or an HTML comment is the example of a PR
// that explains the footer, or of its template: it moves nothing and fails
// nothing, and the report says that it was not read.
func TestApplyDoesNotReadADirectiveInCodeOrAComment(t *testing.T) {
	cases := []struct {
		name, before, after string
		line                int
		inside              core.Region
	}{
		{"a ``` block", "The footer:\n\n```\n", "```\n", 4, core.RegionCode},
		{"a ~~~ block", "~~~text\n", "~~~\n", 2, core.RegionCode},
		{"a block in a list", "- like this:\n  ```\n  ", "  ```\n", 3, core.RegionCode},
		{"a comment over lines", "<!--\n", "-->\n", 2, core.RegionComment},
		{"a comment over a blank line", "<!-- an example:\n\n", "\n-->\n", 3, core.RegionComment},
		{"a one-line comment", "<!-- ", "", 1, core.RegionComment},
		{"a comment with CRLF ends", "<!--\r\n", "\r\n-->\r\n", 2, core.RegionComment},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var example string
			pre, do, text := applyTwins(t, func(t *testing.T, a *App) string {
				example = mustAdd(t, a, "example", AddOpts{Lane: "ready"}).ID
				real := mustAdd(t, a, "real", AddOpts{Lane: "ready"}).ID
				line := footer(example, "done")
				if c.name == "a one-line comment" {
					line = strings.TrimSpace(line) + " -->\n"
				}
				return c.before + line + c.after + footer(real, "done")
			})
			dry, res := dryThenReal(t, pre, do, text)
			if want := asDryRun(res); !reflect.DeepEqual(dry, want) {
				t.Errorf("dry run %+v\nwant    %+v", dry, want)
			}
			if len(res.Outcomes) != 1 || res.Outcomes[0].Action != "moved" || res.WorstCode() != 0 {
				t.Errorf("want the footer outside moved and nothing else, got %+v", res.Outcomes)
			}
			if len(res.Unread) != 1 || res.Unread[0].Line != c.line || res.Unread[0].Inside != c.inside || !strings.HasPrefix(res.Unread[0].Text, "SetLane-task: ") {
				t.Errorf("want one unread line, line %d in %s, got %+v", c.line, c.inside, res.Unread)
			}
			if got, body, _ := do.Get(example); got.Lane != "ready" || strings.Contains(body, "x#1") {
				t.Errorf("the example's task must stay as it was: lane %s, body %q", got.Lane, body)
			}
		})
	}
}

// Below a block or a comment that never ends, a directive can be the example or
// the real footer: neither is guessed. It fails, and names the line to close.
func TestApplyFailsADirectiveBelowAnUnclosedBlockOrComment(t *testing.T) {
	for _, c := range []struct{ name, before, want string }{
		{"a fence", "intro\n```sh\nmake\n\n", "inside the code block that starts on line 2 and never ends"},
		{"a comment", "intro\n<!-- a note\n\n\n", "inside the HTML comment that starts on line 2 and never ends"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var id string
			pre, do, text := applyTwins(t, func(t *testing.T, a *App) string {
				id = mustAdd(t, a, "ship", AddOpts{Lane: "ready"}).ID
				return c.before + footer(id, "done")
			})
			dry, res := dryThenReal(t, pre, do, text)
			if want := asDryRun(res); !reflect.DeepEqual(dry, want) {
				t.Errorf("dry run %+v\nwant    %+v", dry, want)
			}
			if len(res.Outcomes) != 1 || len(res.Unread) != 0 {
				t.Fatalf("want one outcome and no unread line, got %+v", res)
			}
			o := res.Outcomes[0]
			if o.Action != "error" || o.ID != "" || o.Kind != core.KindValidation || !strings.Contains(o.Error, c.want) || !strings.Contains(o.Error, "line 5, \"SetLane-task: ") {
				t.Errorf("want a validation error with no id that says %q and quotes line 5, got %+v", c.want, o)
			}
			if got, _, _ := do.Get(id); got.Lane != "ready" {
				t.Errorf("the task is in %s, want ready", got.Lane)
			}
		})
	}
}

// What a comment holds is not read on a directive's own line either.
func TestApplyReadsADirectiveWithoutTheCommentsOnItsLine(t *testing.T) {
	for line, want := range map[string]directive{
		"SetLane-task: t-1 done <!-- at the merge -->": {ID: "t-1", Lane: "done"},
		"SetLane-task: t-1 <!-- done -->":              {ID: "t-1"},
		"<!-- the footer --> SetLane-task: t-1 done":   {ID: "t-1", Lane: "done"},
		"--> SetLane-task: t-1 done":                   {ID: "t-1", Lane: "done"},
	} {
		if ds := parseDirectives(line); len(ds) != 1 || ds[0].ID != want.ID || ds[0].Lane != want.Lane || ds[0].In != core.RegionProse || ds[0].Unreadable {
			t.Errorf("%q: got %+v, want id %q lane %q", line, ds, want.ID, want.Lane)
		}
	}
}

// A second directive for one task decides from the lane the first one left the
// task in: it reports no second move, and does not reopen a task that the text
// closed one line above.
func TestApplySecondDirectiveForATaskSeesTheFirstOnesMove(t *testing.T) {
	cases := []struct {
		name          string
		mode          ApplyMode
		first, second string
		want          ApplyOutcome // of the second; ID is filled in
		lane          string
	}{
		{"open, both nudge", OnOpen, "in-progress", "done",
			ApplyOutcome{Lane: "done", Action: "skipped", To: "in-progress"}, "in-progress"},
		{"merge, the same lane twice", OnMerge, "done", "done",
			ApplyOutcome{Lane: "done", Action: "skipped", To: "done"}, "done"},
		{"merge, closed and then a lane before done", OnMerge, "done", "in-progress",
			ApplyOutcome{Lane: "in-progress", Action: "skipped", To: "done", Kept: KeptTaskTerminal}, "done"},
		{"merge, two moves", OnMerge, "in-progress", "done",
			ApplyOutcome{Lane: "done", Action: "moved", To: "done"}, "done"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pre, do, text := applyTwins(t, func(t *testing.T, a *App) string {
				id := mustAdd(t, a, "ship", AddOpts{Lane: "ready"}).ID
				return "SetLane-task: " + id + " " + c.first + "\n" + footer(id, c.second)
			})
			dry, err := pre.PreviewDirectives(text, "", c.mode, "")
			if err != nil {
				t.Fatal(err)
			}
			res, err := do.ApplyDirectives(text, "", c.mode, "")
			if err != nil {
				t.Fatal(err)
			}
			if want := asDryRun(res); !reflect.DeepEqual(dry, want) {
				t.Errorf("dry run %+v\nwant    %+v", dry.Outcomes, want.Outcomes)
			}
			if len(res.Outcomes) != 2 || res.Outcomes[0].Action != "moved" {
				t.Fatalf("want two outcomes, the first moved, got %+v", res.Outcomes)
			}
			c.want.ID = res.Outcomes[0].ID
			if !reflect.DeepEqual(res.Outcomes[1], c.want) {
				t.Errorf("second directive %+v\nwant             %+v", res.Outcomes[1], c.want)
			}
			if got, _, _ := do.Get(c.want.ID); got.Lane != c.lane {
				t.Errorf("the task is in %s, want %s", got.Lane, c.lane)
			}
		})
	}
}
