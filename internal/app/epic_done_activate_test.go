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
// named epic active in the slot it freed — which its own move would be refused
// while the closing epic holds it — and the note sits in both bodies at one
// stamp.
func TestEpicDoneActivateClosesThenOpensAndRecordsBoth(t *testing.T) {
	a := newApp()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, from)
	if _, _, _, err := epicActivate(a, to, ""); err == nil {
		t.Fatal("fixture: from must hold o/r's slot")
	}

	res, err := epicDoneActivate(a, from, to, "user: from is finished")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Moved[0].Before.IsActive(a.EpicLanes()) || res.Moved[0].After.IsActive(a.EpicLanes()) || res.Moved[0].After.IsOpen(a.EpicLanes()) {
		t.Errorf("closed epic: before active=%v, after active=%v open=%v", res.Moved[0].Before.IsActive(a.EpicLanes()), res.Moved[0].After.IsActive(a.EpicLanes()), res.Moved[0].After.IsOpen(a.EpicLanes()))
	}
	if res.Opened.Before.IsActive(a.EpicLanes()) || !res.Opened.After.IsActive(a.EpicLanes()) {
		t.Errorf("opened epic: before active=%v, after active=%v", res.Opened.Before.IsActive(a.EpicLanes()), res.Opened.After.IsActive(a.EpicLanes()))
	}
	if e := mustLoadEpic(t, a, from); e.IsActive(a.EpicLanes()) || e.IsOpen(a.EpicLanes()) {
		t.Errorf("stored %s: active=%v open=%v, want closed", from, e.IsActive(a.EpicLanes()), e.IsOpen(a.EpicLanes()))
	}
	if e := mustLoadEpic(t, a, to); !e.IsActive(a.EpicLanes()) {
		t.Errorf("stored %s is not active", to)
	}
	closedBody := mustBody(t, a, from)
	if !strings.HasSuffix(closedBody, "\n"+stamp+" active → achieved — user: from is finished\n") {
		t.Errorf("the closed epic's body must end with its move:\n%s", closedBody)
	}
	openedBody := mustBody(t, a, to)
	if !strings.HasSuffix(openedBody, "\n"+stamp+" someday → active — user: from is finished\n") {
		t.Errorf("the opened epic's body must end with its move:\n%s", openedBody)
	}
	// The opened epic's `activated` is the switch's instant. The closed epic
	// keeps its own, from when it was opened.
	if got := res.Opened.After.Activated; got == nil || !got.Equal(defaultNow) {
		t.Errorf("the opened epic's activated = %v, want the switch's instant %s", got, defaultNow)
	}
	if before, after := res.Moved[0].Before.Activated, res.Moved[0].After.Activated; before == nil || after == nil || !after.Equal(*before) {
		t.Errorf("the close moved the closed epic's activated: %v -> %v", before, after)
	}
}

func lastLine(body string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	return lines[len(lines)-1]
}

// minuteClock answers one minute later on every read, so two reads never
// share a body stamp (bodyStampLayout keeps the minute).
type minuteClock struct{ next time.Time }

func (c *minuteClock) Now() time.Time {
	now := c.next
	c.next = now.Add(time.Minute)
	return now
}

// The switch reads the clock once for its instant: both bodies' lines, the
// closed epic's Closed and the opened epic's Activated all
// carry that one instant, on a clock where any second read would land on
// another minute.
func TestEpicDoneActivateStampsOneInstant(t *testing.T) {
	cfg := config.Default()
	a := NewWithStore(newStore(cfg), cfg, &minuteClock{next: defaultNow})
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, from)

	res, err := epicDoneActivate(a, from, to, "why")
	if err != nil {
		t.Fatal(err)
	}
	closed := mustLoadEpic(t, a, from).Closed
	if closed == nil {
		t.Fatal("the closed epic has no Closed stamp")
	}
	at := closed.UTC().Format(bodyStampLayout)
	if l := lastLine(mustBody(t, a, from)); l != at+" active → achieved — why" {
		t.Errorf("closing line %q, want it stamped %s, the Closed instant", l, at)
	}
	if l := lastLine(mustBody(t, a, to)); l != at+" someday → active — why" {
		t.Errorf("opening line %q, want it stamped %s, the Closed instant", l, at)
	}
	if got := res.Opened.After.Activated; got == nil || !got.Equal(*closed) {
		t.Errorf("the opened epic's activated = %v, want the Closed instant %s", got, closed)
	}
	if res.Moved[0].After.Closed == nil || !res.Moved[0].After.Closed.Equal(*closed) {
		t.Errorf("the result's Closed %v is not the stored %v", res.Moved[0].After.Closed, closed)
	}
}

// Every refusal either half can meet is judged before the first write, so
// each leaves every shard and body as it was — above all the closing epic,
// which a half-applied switch would leave closed with nothing open. Parking an
// epic with --activate is judged by the same rules.
func TestActivateBesideAMoveRefusesWithoutWriting(t *testing.T) {
	a := newApp()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	shut := mustEpic(t, a, "shut", EpicAddOpts{Repos: []string{"o/r"}})
	bare := mustEpic(t, a, "bare", EpicAddOpts{})
	wide := mustEpic(t, a, "wide", EpicAddOpts{Repos: []string{"o/r", "o/x"}})
	third := mustEpic(t, a, "third", EpicAddOpts{Repos: []string{"o/x"}})
	mustActivate(t, a, from)
	mustActivate(t, a, third)
	mustEpicDone(t, a, shut)

	for _, lane := range []string{"achieved", "someday"} {
		for _, c := range []struct{ name, ref, next, want, kind string }{
			{"an epic already closed, next names no repo", shut, bare, "names no repo", core.KindValidation},
			{"an epic already closed, next's slot is held", shut, wide, "o/r (held by " + from + ")", core.KindEpicActiveClash},
			{"next is the epic being moved", from, from, "the epic being moved to " + lane, core.KindValidation},
			{"next is blank", from, " ", "needs the epic to open next", core.KindValidation},
			{"next names no repo", from, bare, "names no repo", core.KindValidation},
			{"a third epic holds a slot the move does not free", from, wide, "o/x (held by " + third + ")", core.KindEpicActiveClash},
			{"unknown next", from, "e-nothere", "unknown epic", core.KindEpicNotFound},
			{"unknown epic", "e-nothere", from, "unknown epic", core.KindEpicNotFound},
		} {
			t.Run(lane+": "+c.name, func(t *testing.T) {
				snap := epicBoardBytes(t, a)
				_, err := a.EpicMove([]string{c.ref}, lane, EpicMoveOpts{Note: "why", Activate: &c.next})
				fe := core.AsError(err)
				if fe == nil || fe.Code != core.CodeValidation || fe.Kind != c.kind {
					t.Fatalf("want a %s refusal, got %v", c.kind, err)
				}
				if !strings.Contains(fe.Msg, c.want) {
					t.Errorf("message %q does not say %q", fe.Msg, c.want)
				}
				if got := epicBoardBytes(t, a); got != snap {
					t.Errorf("a refused switch wrote to the board:\n%s\nwant\n%s", got, snap)
				}
			})
		}
	}

	// The slot refusal is judged after the close: o/r, which the closing epic
	// frees, is not held — only the third epic's o/x is.
	_, err := epicDoneActivate(a, from, wide, "")
	d, _ := core.AsError(err).Details.(map[string]any)
	if held, _ := d["held"].(map[string]any); len(held) != 1 || held["o/x"] != third {
		t.Errorf("held = %v, want only o/x by %s", d["held"], third)
	}
}

// The activation is judged on the board as it stands after the close: a dep
// on the closing epic is satisfied by it, while a dep on any other open epic is
// the active lane's warning — returned, never a refusal.
func TestEpicDoneActivateJudgesDepsAfterTheClose(t *testing.T) {
	a := newApp()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/r"}})
	other := mustEpic(t, a, "other", EpicAddOpts{Repos: []string{"o/y"}})
	mustActivate(t, a, from)
	if _, _, err := a.EpicAddDeps(to, []string{from}); err != nil {
		t.Fatal(err)
	}
	res, err := epicDoneActivate(a, from, to, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Opened.OpenDeps) != 0 {
		t.Errorf("a dep on the epic just closed is satisfied, got open deps %v", res.Opened.OpenDeps)
	}

	next := mustEpic(t, a, "next", EpicAddOpts{Repos: []string{"o/r"}})
	if _, _, err := a.EpicAddDeps(next, []string{to, other}); err != nil {
		t.Fatal(err)
	}
	res, err = epicDoneActivate(a, to, next, "")
	if err != nil {
		t.Fatalf("an open dep warns, it does not refuse: %v", err)
	}
	if len(res.Opened.OpenDeps) != 1 || res.Opened.OpenDeps[0] != other {
		t.Errorf("open deps = %v, want [%s] (the dep on the closed epic no longer waits)", res.Opened.OpenDeps, other)
	}
	if !res.Opened.After.IsActive(a.EpicLanes()) {
		t.Error("the warned epic must still open")
	}
}

// Each half that is already done is passed over, so a command that failed
// half-way finishes when it is run again: an epic already in the done lane is
// not written, and the next one opens; a next epic already active is not
// written, and the close lands; with both done, nothing is written at all.
func TestEpicDoneActivatePassesOverTheHalfThatIsDone(t *testing.T) {
	a, clk := newAppWith()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/a"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/a"}})
	other := mustEpic(t, a, "other", EpicAddOpts{Repos: []string{"o/b"}})
	mustEpicDone(t, a, from)
	mustActivate(t, a, other)
	clk.t = clk.t.Add(time.Hour)
	entity := func(id string) string {
		shard, err := core.MarshalEpic(mustLoadEpic(t, a, id))
		if err != nil {
			t.Fatal(err)
		}
		return string(shard) + mustBody(t, a, id)
	}

	was := entity(from)
	res, err := epicDoneActivate(a, from, to, "")
	if err != nil {
		t.Fatalf("an epic already in the done lane must not stop the switch: %v", err)
	}
	if entity(from) != was {
		t.Errorf("the closed epic was written:\n%s\nwant\n%s", entity(from), was)
	}
	if e := mustLoadEpic(t, a, to); !e.IsActive(a.EpicLanes()) || res.Opened.Before.IsActive(a.EpicLanes()) {
		t.Errorf("the next epic must open now: %+v", e)
	}

	all := epicBoardBytes(t, a)
	if _, err := epicDoneActivate(a, from, to, ""); err != nil {
		t.Fatalf("both halves done is exit 0: %v", err)
	}
	if got := epicBoardBytes(t, a); got != all {
		t.Errorf("with both halves done nothing is written:\n%s\nwant\n%s", got, all)
	}

	was = entity(other)
	if _, err := epicDoneActivate(a, to, other, ""); err != nil {
		t.Fatal(err)
	}
	if entity(other) != was {
		t.Errorf("the active epic was written:\n%s\nwant\n%s", entity(other), was)
	}
	if e := mustLoadEpic(t, a, to); e.IsOpen(a.EpicLanes()) {
		t.Error("the close must still land")
	}
}

// Only a failed write can split a command once the rules passed. The error
// then says what landed and what did not, and the same command finishes it.
func TestAFailedWriteIsFinishedByTheSameCommand(t *testing.T) {
	a, st := newProseFailApp()
	from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
	to := mustEpic(t, a, "to", EpicAddOpts{Repos: []string{"o/r"}})
	mustActivate(t, a, from)
	st.bodyBudget, st.bodyCalls = 1, 0 // the first line lands, the second fails

	_, err := epicDoneActivate(a, from, to, "")
	if err == nil {
		t.Fatal("a failed body line must fail the command")
	}
	for _, want := range []string{from + " written, but writing " + to + " failed", "run the same command again", "disk full"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	st.bodyBudget = 0
	if e := mustLoadEpic(t, a, from); e.IsOpen(a.EpicLanes()) {
		t.Error("the close landed before the failure")
	}
	if e := mustLoadEpic(t, a, to); e.IsActive(a.EpicLanes()) {
		t.Error("the next epic opened although its line failed")
	}
	if _, err := epicDoneActivate(a, from, to, ""); err != nil {
		t.Fatalf("the same command must finish it: %v", err)
	}
	if e := mustLoadEpic(t, a, to); !e.IsActive(a.EpicLanes()) {
		t.Error("the retry did not open the next epic")
	}
}
