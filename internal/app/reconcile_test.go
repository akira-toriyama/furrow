package app

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// A reconcile writes one paragraph naming the deps that closed since the
// task's last write — in Deps order (by id: a shard keeps its deps sorted),
// the days in the BOARD's calendar — stamps
// Updated, and with that the warning it answers is gone. An open dep, and a
// dep that closed before the last write, are not in the paragraph.
func TestReconcileRecordsTheClosedDepsAndClosesTheGap(t *testing.T) {
	// 16:00 UTC on the 26th is the 27th in JST; the closes below are a day
	// later there too, which is what tells the board's calendar from UTC.
	a, clk := newAppWith(at(time.Date(2026, 6, 26, 16, 0, 0, 0, time.UTC)), zone(jst))
	early := time.Date(2026, 6, 10, 20, 0, 0, 0, time.UTC)
	first := time.Date(2026, 6, 24, 20, 0, 0, 0, time.UTC)
	second := time.Date(2026, 6, 25, 20, 0, 0, 0, time.UTC)
	seedTask(t, a, core.Task{ID: "t-wait", Lane: "backlog", Deps: []string{"t-b", "t-old", "t-open", "t-a"}, Updated: day(20)}, "# wait\n")
	seedTask(t, a, core.Task{ID: "t-a", Lane: "done", Closed: &first, Updated: first}, "# a\n")
	seedTask(t, a, core.Task{ID: "t-b", Lane: "done", Closed: &second, Updated: second}, "# b\n")
	seedTask(t, a, core.Task{ID: "t-old", Lane: "done", Closed: &early, Updated: early}, "# old\n")
	seedTask(t, a, core.Task{ID: "t-open", Lane: "backlog", Updated: day(26)}, "# open\n")

	got, recs, err := a.Reconcile([]string{"t-wait"})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	line := "2026-06-27 reconcile: [[t-a]] closed 2026-06-25, [[t-b]] closed 2026-06-26 — this task is unchanged."
	if body, _ := a.Store.LoadBody("t-wait"); body != "# wait\n\n"+line+"\n" {
		t.Errorf("body = %q, want the title and %q", body, line)
	}
	if len(got) != 1 || got[0].ID != "t-wait" || !got[0].Updated.Equal(clk.Now()) {
		t.Errorf("result = %+v, want t-wait with Updated = %s", got, clk.Now())
	}
	want := Reconciliation{Appended: line, Deps: []ReconciledDep{{ID: "t-a", Closed: first}, {ID: "t-b", Closed: second}}}
	if !reflect.DeepEqual(recs["t-wait"], want) {
		t.Errorf("record = %+v\nwant   %+v", recs["t-wait"], want)
	}
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	if hasProblem(ps, "reconcile-gap", "t-wait", "") {
		t.Errorf("the gap must be closed by the write: %+v", ps)
	}

	// The gap is gone, so a second run has nothing to record: it is the
	// refusal, never a second paragraph.
	if _, _, err := a.Reconcile([]string{"t-wait"}); core.ExitCode(err) != int(core.CodeValidation) {
		t.Errorf("a second reconcile = %v, want the no-gap refusal", err)
	}
	if body, _ := a.Store.LoadBody("t-wait"); body != "# wait\n\n"+line+"\n" {
		t.Errorf("a refused reconcile wrote to the body: %q", body)
	}

	// A dep that closes AFTER the reconcile opens a new gap, and the next
	// paragraph names that dep alone.
	clk.t = clk.t.Add(24 * time.Hour)
	if _, _, err := a.DoneMany([]string{"t-open"}, nil); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(24 * time.Hour)
	if _, recs, err = a.Reconcile([]string{"t-wait"}); err != nil {
		t.Fatalf("Reconcile after a later close: %v", err)
	}
	if want := "2026-06-29 reconcile: [[t-open]] closed 2026-06-28 — this task is unchanged."; recs["t-wait"].Appended != want {
		t.Errorf("the second paragraph = %q, want %q", recs["t-wait"].Appended, want)
	}
}

// The write is all-or-nothing and only ever answers a gap lint reports: one
// task without a gap, or one unknown id, and no task in the batch is written.
func TestReconcileRefusesWithoutAGapAndWritesNothing(t *testing.T) {
	seed := func(a *App) {
		closed := day(24)
		seedTask(t, a, core.Task{ID: "t-wait", Lane: "backlog", Deps: []string{"t-slice"}, Updated: day(20)}, "# wait\n")
		seedTask(t, a, core.Task{ID: "t-plain", Lane: "backlog", Updated: day(20)}, "# plain\n")
		seedTask(t, a, core.Task{ID: "t-read", Lane: "backlog", Deps: []string{"t-slice"}, Updated: day(25)}, "# read\n")
		seedTask(t, a, core.Task{ID: "t-parked", Lane: "waiting", Deps: []string{"t-slice"}, Updated: day(20)}, "# parked\n")
		seedTask(t, a, core.Task{ID: "t-slice", Lane: "done", Closed: &closed, Updated: day(24)}, "# slice\n")
	}
	untouched := func(a *App, why string) {
		t.Helper()
		for id, title := range map[string]string{"t-wait": "# wait\n", "t-plain": "# plain\n", "t-read": "# read\n", "t-parked": "# parked\n"} {
			if body, _ := a.Store.LoadBody(id); body != title {
				t.Errorf("%s: %s's body = %q, want it untouched", why, id, body)
			}
		}
		if cur, _, _ := a.Get("t-wait"); !cur.Updated.Equal(day(20)) {
			t.Errorf("%s: t-wait's Updated moved to %s", why, cur.Updated)
		}
	}
	noGap := func(err error) any {
		t.Helper()
		var fe *core.Error
		if !errors.As(err, &fe) || fe.Code != core.CodeValidation {
			t.Fatalf("err = %v, want a validation refusal", err)
		}
		return detail(fe, "no_gap")
	}

	a := newApp()
	seed(a)
	// No dep at all; a dep that closed BEFORE the last write; a task parked in
	// a lane lint does not read. Each is named, and t-wait beside them is not
	// written although it has a gap.
	_, _, err := a.Reconcile([]string{"t-wait", "t-plain", "t-read", "t-parked"})
	if got := noGap(err); !reflect.DeepEqual(got, []string{"t-plain", "t-read", "t-parked"}) {
		t.Errorf("details.no_gap = %v, want the three without a gap", got)
	}
	untouched(a, "a batch with tasks that have no gap")

	_, _, err = a.Reconcile([]string{"t-wait", "t-nope0"})
	var fe *core.Error
	if !errors.As(err, &fe) || fe.Code != core.CodeNotFound || !reflect.DeepEqual(detail(fe, "missing"), []string{"t-nope0"}) {
		t.Errorf("an unknown id = %v, want not-found naming it", err)
	}
	untouched(a, "a batch with an unknown id")

	// The lane rule is lint's: once the board has revisit watch the parked
	// lane, the task there has a gap and the same command records it.
	a, _ = newAppWith(watchWaiting())
	seed(a)
	if _, _, err := a.Reconcile([]string{"t-wait", "t-parked", "t-wait"}); err != nil {
		t.Fatalf("Reconcile on a watched lane: %v", err)
	}
	for _, id := range []string{"t-wait", "t-parked"} {
		body, _ := a.Store.LoadBody(id)
		if n := countLines(body, " reconcile: [[t-slice]] closed 2026-06-24 — this task is unchanged."); n != 1 {
			t.Errorf("%s got the paragraph %d time(s), want once (an id given twice is one task): %q", id, n, body)
		}
	}
}

// countLines is how many of body's lines end in suffix.
func countLines(body, suffix string) int {
	n := 0
	for _, line := range strings.Split(body, "\n") {
		if strings.HasSuffix(line, suffix) {
			n++
		}
	}
	return n
}

// detail is one key of a refusal's details object.
func detail(fe *core.Error, key string) any {
	m, _ := fe.Details.(map[string]any)
	return m[key]
}
