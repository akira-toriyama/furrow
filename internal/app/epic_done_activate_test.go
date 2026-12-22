package app

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// stamp is how the default test clock renders in a body record.
const stamp = "2026-06-25 12:00"

// epicBoardBytes is every epic's shard and body as the store holds them — what a
// refused switch must leave byte-for-byte as it found it.
func epicBoardBytes(t *testing.T, a *App) string {
	t.Helper()
	epics, err := a.Store.LoadEpics()
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(epics, func(i, j int) bool { return epics[i].ID < epics[j].ID })
	var b strings.Builder
	for i := range epics {
		shard, err := core.MarshalEpic(&epics[i])
		if err != nil {
			t.Fatal(err)
		}
		body, err := a.Store.LoadBody(epics[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(shard)
		b.WriteString(body)
	}
	return b.String()
}

func mustBody(t *testing.T, a *App, id string) string {
	t.Helper()
	body, err := a.Store.LoadBody(id)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func mustLoadEpic(t *testing.T, a *App, id string) *core.Epic {
	t.Helper()
	e, ok, err := a.Store.LoadEpic(id)
	if err != nil || !ok {
		t.Fatalf("load %s: ok=%v err=%v", id, ok, err)
	}
	return e
}

// One decision, one command: the closing epic ends closed and inactive, the
// named epic active in the slot it freed — which `epic activate` alone would
// refuse while the closing epic holds it — and the reason sits in both bodies
// at one stamp, the opened epic's line in activate's own shape.
func TestEpicDoneActivateClosesThenOpensAndRecordsBoth(t *testing.T) {
	a := newApp()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, from)
	if _, _, _, err := a.EpicActivate(to, ""); err == nil {
		t.Fatal("fixture: from must hold o/r's slot")
	}

	res, err := a.EpicDoneActivate(from, to, "user: from is finished")
	if err != nil {
		t.Fatal(err)
	}
	if !res.ClosedBefore.IsActive(a.EpicLanes()) || res.Closed.IsActive(a.EpicLanes()) || res.Closed.IsOpen(a.EpicLanes()) {
		t.Errorf("closed epic: before active=%v, after active=%v open=%v", res.ClosedBefore.IsActive(a.EpicLanes()), res.Closed.IsActive(a.EpicLanes()), res.Closed.IsOpen(a.EpicLanes()))
	}
	if res.OpenedBefore.IsActive(a.EpicLanes()) || !res.Opened.IsActive(a.EpicLanes()) {
		t.Errorf("opened epic: before active=%v, after active=%v", res.OpenedBefore.IsActive(a.EpicLanes()), res.Opened.IsActive(a.EpicLanes()))
	}
	if e := mustLoadEpic(t, a, from); e.IsActive(a.EpicLanes()) || e.IsOpen(a.EpicLanes()) {
		t.Errorf("stored %s: active=%v open=%v, want closed", from, e.IsActive(a.EpicLanes()), e.IsOpen(a.EpicLanes()))
	}
	if e := mustLoadEpic(t, a, to); !e.IsActive(a.EpicLanes()) {
		t.Errorf("stored %s is not active", to)
	}
	closedBody := mustBody(t, a, from)
	if !strings.HasSuffix(closedBody, "\n"+stamp+" closed — user: from is finished\n") {
		t.Errorf("the closed epic's body must end with the closed line:\n%s", closedBody)
	}
	openedBody := mustBody(t, a, to)
	if !strings.HasSuffix(openedBody, "\n"+stamp+" activated — user: from is finished\n") {
		t.Errorf("the opened epic's body must end with activate's line:\n%s", openedBody)
	}
	// The opened epic's `activated` is the switch's instant. The closed epic
	// keeps its own, from when it was opened.
	if got := res.Opened.Activated; got == nil || !got.Equal(defaultNow) {
		t.Errorf("the opened epic's activated = %v, want the switch's instant %s", got, defaultNow)
	}
	if before, after := res.ClosedBefore.Activated, res.Closed.Activated; before == nil || after == nil || !after.Equal(*before) {
		t.Errorf("the close moved the closed epic's activated: %v -> %v", before, after)
	}
}

func lastLine(body string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	return lines[len(lines)-1]
}

// No reason, no closed line: the close half writes the body only to carry a
// reason, as `epic done` alone writes none. The opened epic still gets its
// bare activated line, as `epic activate` writes one with or without a reason.
func TestEpicDoneActivateWithoutReasonLeavesTheClosedBodyAlone(t *testing.T) {
	a := newApp()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, from)
	before := mustBody(t, a, from)

	if _, err := a.EpicDoneActivate(from, to, "  "); err != nil {
		t.Fatal(err)
	}
	if got := mustBody(t, a, from); got != before {
		t.Errorf("a reason-less switch wrote the closed epic's body:\n%q\nwant\n%q", got, before)
	}
	if body := mustBody(t, a, to); !strings.HasSuffix(body, "\n"+stamp+" activated\n") {
		t.Errorf("the opened epic needs its bare activated line:\n%s", body)
	}
}

// minuteClock answers one minute later on every read, so two reads never
// share a body stamp (bodyStampLayout keeps the minute).
type minuteClock struct{ next time.Time }

func (c *minuteClock) Now() time.Time {
	now := c.next
	c.next = now.Add(time.Minute)
	return now
}

// The switch reads the clock once for its instant: the closed line, the
// activated line, the closed epic's Closed and the opened epic's Activated all
// carry that one instant, on a clock where any second read would land on
// another minute.
func TestEpicDoneActivateStampsOneInstant(t *testing.T) {
	cfg := config.Default()
	a := NewWithStore(newStore(cfg), cfg, &minuteClock{next: defaultNow})
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, from)

	res, err := a.EpicDoneActivate(from, to, "why")
	if err != nil {
		t.Fatal(err)
	}
	closed := mustLoadEpic(t, a, from).Closed
	if closed == nil {
		t.Fatal("the closed epic has no Closed stamp")
	}
	at := closed.UTC().Format(bodyStampLayout)
	if l := lastLine(mustBody(t, a, from)); l != at+" closed — why" {
		t.Errorf("closed line %q, want it stamped %s, the Closed instant", l, at)
	}
	if l := lastLine(mustBody(t, a, to)); l != at+" activated — why" {
		t.Errorf("activated line %q, want it stamped %s, the Closed instant", l, at)
	}
	if got := res.Opened.Activated; got == nil || !got.Equal(*closed) {
		t.Errorf("the opened epic's activated = %v, want the Closed instant %s", got, closed)
	}
	if res.Closed.Closed == nil || !res.Closed.Closed.Equal(*closed) {
		t.Errorf("the result's Closed %v is not the stored %v", res.Closed.Closed, closed)
	}
}

// Every refusal either half can meet is judged before the first write, so
// each leaves every shard and body as it was — above all the closing epic,
// which a half-applied switch would leave closed with nothing open. An epic
// already closed is refused with a hint to run `epic activate` alone only
// when the next epic passes that command's own checks; otherwise the hint
// would send the reader to a second refusal.
func TestEpicDoneActivateRefusalsWriteNothing(t *testing.T) {
	a := newApp()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	shut := mustEpic(t, a, "shut", EpicAddOpts{Repos: []string{"o/r"}})
	bare := mustEpic(t, a, "bare", EpicAddOpts{})
	wide := mustEpic(t, a, "wide", EpicAddOpts{Repos: []string{"o/r", "o/x"}})
	third := mustEpic(t, a, "third", EpicAddOpts{Repos: []string{"o/x"}})
	free := mustEpic(t, a, "free", EpicAddOpts{Repos: []string{"o/z"}})
	mustActivate(t, a, from)
	mustActivate(t, a, third)
	if _, _, err := a.EpicDone(shut, ""); err != nil {
		t.Fatal(err)
	}

	noHint := []string{"furrow epic activate", "already active"}
	for _, c := range []struct {
		name, ref, next, want, kind string
		not                         []string
	}{
		{"closing epic already closed, next can open", shut, free, "epic " + shut + " is already closed — `furrow epic activate " + free + "` opens " + free + " on its own", core.KindValidation, nil},
		{"closing epic already closed, next already active", shut, from, "epic " + shut + " is already closed, and " + from + " is already active — there is no switch to make", core.KindValidation, []string{"furrow epic activate"}},
		{"closing epic already closed, next names no repo", shut, bare, "epic " + shut + " is already closed", core.KindValidation, noHint},
		{"closing epic already closed, next's slot is held", shut, wide, "epic " + shut + " is already closed", core.KindValidation, noHint},
		{"a closed epic names itself", shut, shut, "the epic being closed", core.KindValidation, []string{"already closed"}},
		{"next is the closing epic", from, from, "the epic being closed", core.KindValidation, nil},
		{"next is blank", from, " ", "needs the epic to open next", core.KindValidation, nil},
		{"next is closed", from, shut, "is closed", core.KindValidation, nil},
		{"next names no repo", from, bare, "names no repo", core.KindValidation, nil},
		{"a third epic holds a slot the close does not free", from, wide, "o/x (held by " + third + ")", core.KindEpicActiveClash, nil},
		{"unknown next", from, "e-nothere", "unknown epic", core.KindEpicNotFound, nil},
		{"unknown closing epic", "e-nothere", from, "unknown epic", core.KindEpicNotFound, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			snap := epicBoardBytes(t, a)
			_, err := a.EpicDoneActivate(c.ref, c.next, "why")
			fe := core.AsError(err)
			if fe == nil || fe.Code != core.CodeValidation || fe.Kind != c.kind {
				t.Fatalf("want a %s refusal, got %v", c.kind, err)
			}
			if !strings.Contains(fe.Msg, c.want) {
				t.Errorf("message %q does not say %q", fe.Msg, c.want)
			}
			for _, n := range c.not {
				if strings.Contains(fe.Msg, n) {
					t.Errorf("message %q must not say %q", fe.Msg, n)
				}
			}
			if got := epicBoardBytes(t, a); got != snap {
				t.Errorf("a refused switch wrote to the board:\n%s\nwant\n%s", got, snap)
			}
		})
	}

	// The slot refusal is judged after the close: o/r, which the closing epic
	// frees, is not held — only the third epic's o/x is.
	_, err := a.EpicDoneActivate(from, wide, "")
	d, _ := core.AsError(err).Details.(map[string]any)
	if held, _ := d["held"].(map[string]any); len(held) != 1 || held["o/x"] != third {
		t.Errorf("held = %v, want only o/x by %s", d["held"], third)
	}
}

// The activation is judged on the board as it stands after the close: a dep
// on the closing epic is satisfied by it, while a dep on any other open epic is
// activate's warning — returned, never a refusal.
func TestEpicDoneActivateJudgesDepsAfterTheClose(t *testing.T) {
	a := newApp()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/r"}})
	other := mustEpic(t, a, "other", EpicAddOpts{Repos: []string{"o/y"}})
	mustActivate(t, a, from)
	if _, _, err := a.EpicAddDeps(to, []string{from}); err != nil {
		t.Fatal(err)
	}
	res, err := a.EpicDoneActivate(from, to, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.OpenDeps) != 0 {
		t.Errorf("a dep on the epic just closed is satisfied, got open deps %v", res.OpenDeps)
	}

	next := mustEpic(t, a, "next", EpicAddOpts{Repos: []string{"o/r"}})
	if _, _, err := a.EpicAddDeps(next, []string{to, other}); err != nil {
		t.Fatal(err)
	}
	res, err = a.EpicDoneActivate(to, next, "")
	if err != nil {
		t.Fatalf("an open dep warns, it does not refuse: %v", err)
	}
	if len(res.OpenDeps) != 1 || res.OpenDeps[0] != other {
		t.Errorf("open deps = %v, want [%s] (the dep on the closed epic no longer waits)", res.OpenDeps, other)
	}
	if !res.Opened.IsActive(a.EpicLanes()) {
		t.Error("the warned epic must still open")
	}
}

// A next epic that is already active is activate's idempotent no-op: the
// close lands, the active epic is not written at all — no shard stamp, no
// second activation record.
func TestEpicDoneActivateAlreadyActiveNextIsANoOp(t *testing.T) {
	a, clk := newAppWith()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/a"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/b"}})
	mustActivate(t, a, from)
	mustActivate(t, a, to)
	clk.t = clk.t.Add(time.Hour)
	shard := mustLoadEpic(t, a, to)
	body := mustBody(t, a, to)

	res, err := a.EpicDoneActivate(from, to, "user: done with a")
	if err != nil {
		t.Fatal(err)
	}
	if !res.OpenedBefore.IsActive(a.EpicLanes()) || !res.Opened.IsActive(a.EpicLanes()) {
		t.Errorf("the next epic was active before and after: %v / %v", res.OpenedBefore.IsActive(a.EpicLanes()), res.Opened.IsActive(a.EpicLanes()))
	}
	if got := mustLoadEpic(t, a, to); !got.Updated.Equal(shard.Updated) {
		t.Errorf("an already-active epic was written: updated %v -> %v", shard.Updated, got.Updated)
	}
	if got := mustBody(t, a, to); got != body {
		t.Errorf("an already-active epic got a second record:\n%s", got)
	}
	if e := mustLoadEpic(t, a, from); e.IsOpen(a.EpicLanes()) {
		t.Error("the close must still land")
	}
	if b := mustBody(t, a, from); !strings.Contains(b, " closed — user: done with a") {
		t.Errorf("the close still carries its reason:\n%s", b)
	}
}

// Only a failed write can split the switch once the judgments passed. The
// error then says what landed and which command finishes it, and that command
// does: the close stands, the next epic is untouched until the retry.
func TestEpicDoneActivateFailedOpenNamesTheFinishingCommand(t *testing.T) {
	a, st := newProseFailApp()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, from)
	st.bodyBudget, st.bodyCalls = 1, 0 // the closed line lands, the activation record fails

	_, err := a.EpicDoneActivate(from, to, "why")
	if err == nil {
		t.Fatal("a failed activation record must fail the switch")
	}
	for _, want := range []string{from + " closed, but opening " + to + " failed", "`furrow epic activate " + to + "` finishes the switch", "disk full"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	st.bodyBudget = 0
	if e := mustLoadEpic(t, a, from); e.IsOpen(a.EpicLanes()) || e.IsActive(a.EpicLanes()) {
		t.Errorf("the close landed before the failure: open=%v active=%v", e.IsOpen(a.EpicLanes()), e.IsActive(a.EpicLanes()))
	}
	if e := mustLoadEpic(t, a, to); e.IsActive(a.EpicLanes()) {
		t.Error("the next epic opened although its record failed")
	}
	if _, _, _, err := a.EpicActivate(to, "why"); err != nil {
		t.Fatalf("the named command must finish the switch: %v", err)
	}
}
