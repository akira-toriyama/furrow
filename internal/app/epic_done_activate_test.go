package app

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/config"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// stamp is how the default test clock renders in a body record.
const stamp = "2026-06-25 12:00"

// epicBoardBytes is every box's shard and body as the store holds them — what a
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

// One decision, one command: the closing box ends closed and inactive, the
// named box active in the slot it freed — which `epic activate` alone would
// refuse while the closing box holds it — and the reason sits in both bodies
// at one stamp, the opened box's line in activate's own shape.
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
	if !res.ClosedBefore.Active || res.Closed.Active || res.Closed.IsOpen() {
		t.Errorf("closed box: before active=%v, after active=%v open=%v", res.ClosedBefore.Active, res.Closed.Active, res.Closed.IsOpen())
	}
	if res.OpenedBefore.Active || !res.Opened.Active {
		t.Errorf("opened box: before active=%v, after active=%v", res.OpenedBefore.Active, res.Opened.Active)
	}
	if e := mustLoadEpic(t, a, from); e.Active || e.IsOpen() {
		t.Errorf("stored %s: active=%v open=%v, want closed", from, e.Active, e.IsOpen())
	}
	if e := mustLoadEpic(t, a, to); !e.Active {
		t.Errorf("stored %s is not active", to)
	}
	closedBody := mustBody(t, a, from)
	if !strings.HasSuffix(closedBody, "\n"+stamp+" closed — user: from is finished\n") {
		t.Errorf("the closed box's body must end with the closed line:\n%s", closedBody)
	}
	openedBody := mustBody(t, a, to)
	if !strings.HasSuffix(openedBody, "\n"+stamp+" activated — user: from is finished\n") {
		t.Errorf("the opened box's body must end with activate's line:\n%s", openedBody)
	}
	// The activation log reads the opened box's line and never the closed one.
	if m := switchLineRe.FindStringSubmatch(lastLine(openedBody)); m == nil || m[2] != "user: from is finished" {
		t.Errorf("the activation log must read the opened box's line, got %v", m)
	}
	if switchLineRe.MatchString(lastLine(closedBody)) {
		t.Errorf("the closed line must not read as an activation: %q", lastLine(closedBody))
	}
}

func lastLine(body string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	return lines[len(lines)-1]
}

// No reason, no closed line: the close half writes the body only to carry a
// reason, as `epic done` alone writes none. The opened box still gets its
// activation record, which the activation log needs either way.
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
		t.Errorf("a reason-less switch wrote the closed box's body:\n%q\nwant\n%q", got, before)
	}
	if body := mustBody(t, a, to); !strings.HasSuffix(body, "\n"+stamp+" activated\n") {
		t.Errorf("the opened box needs its bare activation record:\n%s", body)
	}
}

// minuteClock answers one minute later on every read, so two reads never
// share a body stamp (switchStampLayout keeps the minute).
type minuteClock struct{ next time.Time }

func (c *minuteClock) Now() time.Time {
	now := c.next
	c.next = now.Add(time.Minute)
	return now
}

// The switch reads the clock once for its instant: the closed line, the
// activation record and the closed box's Closed all carry that one minute,
// on a clock where any second read would land on another.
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
		t.Fatal("the closed box has no Closed stamp")
	}
	at := closed.UTC().Format(switchStampLayout)
	if l := lastLine(mustBody(t, a, from)); l != at+" closed — why" {
		t.Errorf("closed line %q, want it stamped %s, the Closed instant", l, at)
	}
	if l := lastLine(mustBody(t, a, to)); l != at+" activated — why" {
		t.Errorf("activation record %q, want it stamped %s, the Closed instant", l, at)
	}
	if res.Closed.Closed == nil || !res.Closed.Closed.Equal(*closed) {
		t.Errorf("the result's Closed %v is not the stored %v", res.Closed.Closed, closed)
	}
}

// Every refusal either half can meet is judged before the first write, so
// each leaves every shard and body as it was — above all the closing box,
// which a half-applied switch would leave closed with nothing open. A box
// already closed is refused with a hint to run `epic activate` alone only
// when the next box passes that command's own checks; otherwise the hint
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
		{"closing box already closed, next can open", shut, free, "epic " + shut + " is already closed — `furrow epic activate " + free + "` opens " + free + " on its own", core.KindValidation, nil},
		{"closing box already closed, next already active", shut, from, "epic " + shut + " is already closed, and " + from + " is already active — there is no switch to make", core.KindValidation, []string{"furrow epic activate"}},
		{"closing box already closed, next names no repo", shut, bare, "epic " + shut + " is already closed", core.KindValidation, noHint},
		{"closing box already closed, next's slot is held", shut, wide, "epic " + shut + " is already closed", core.KindValidation, noHint},
		{"a closed box names itself", shut, shut, "the box being closed", core.KindValidation, []string{"already closed"}},
		{"next is the closing box", from, from, "the box being closed", core.KindValidation, nil},
		{"next is blank", from, " ", "needs the box to open next", core.KindValidation, nil},
		{"next is closed", from, shut, "is closed", core.KindValidation, nil},
		{"next names no repo", from, bare, "names no repo", core.KindValidation, nil},
		{"a third box holds a slot the close does not free", from, wide, "o/x (held by " + third + ")", core.KindEpicActiveClash, nil},
		{"unknown next", from, "e-nothere", "unknown epic", core.KindEpicNotFound, nil},
		{"unknown closing box", "e-nothere", from, "unknown epic", core.KindEpicNotFound, nil},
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

	// The slot refusal is judged after the close: o/r, which the closing box
	// frees, is not held — only the third box's o/x is.
	_, err := a.EpicDoneActivate(from, wide, "")
	d, _ := core.AsError(err).Details.(map[string]any)
	if held, _ := d["held"].(map[string]any); len(held) != 1 || held["o/x"] != third {
		t.Errorf("held = %v, want only o/x by %s", d["held"], third)
	}
}

// The activation is judged on the board as it stands after the close: a dep
// on the closing box is satisfied by it, while a dep on any other open box is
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
		t.Errorf("a dep on the box just closed is satisfied, got open deps %v", res.OpenDeps)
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
		t.Errorf("open deps = %v, want [%s] (the dep on the closed box no longer waits)", res.OpenDeps, other)
	}
	if !res.Opened.Active {
		t.Error("the warned box must still open")
	}
}

// A next box that is already active is activate's idempotent no-op: the
// close lands, the active box is not written at all — no shard stamp, no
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
	if !res.OpenedBefore.Active || !res.Opened.Active {
		t.Errorf("the next box was active before and after: %v / %v", res.OpenedBefore.Active, res.Opened.Active)
	}
	if got := mustLoadEpic(t, a, to); !got.Updated.Equal(shard.Updated) {
		t.Errorf("an already-active box was written: updated %v -> %v", shard.Updated, got.Updated)
	}
	if got := mustBody(t, a, to); got != body {
		t.Errorf("an already-active box got a second record:\n%s", got)
	}
	if e := mustLoadEpic(t, a, from); e.IsOpen() {
		t.Error("the close must still land")
	}
	if b := mustBody(t, a, from); !strings.Contains(b, " closed — user: done with a") {
		t.Errorf("the close still carries its reason:\n%s", b)
	}
}

// The session guard is judged on each box the switch writes, before either
// write: a busy occupant in the NEXT box's repo refuses the whole switch, so
// the closing box (in a free repo) stays open and active. A next box already
// active is never written, so its repo is not guarded.
func TestEpicDoneActivateGuardsBothBoxesBeforeWriting(t *testing.T) {
	a, _ := guardedApp(t, time.Second, false)
	var free, busy, freeToo, held *core.Epic
	offGuard(a, func() {
		free, _ = a.EpicAdd("free", EpicAddOpts{Repos: []string{"o/furrow"}})
		busy, _ = a.EpicAdd("busy", EpicAddOpts{Repos: []string{"o/glyph"}})
		freeToo, _ = a.EpicAdd("free too", EpicAddOpts{Repos: []string{"o/ridge"}})
		held, _ = a.EpicAdd("held", EpicAddOpts{Repos: []string{"o/glyph"}})
		mustActivate(t, a, free.ID)
	})

	snap := epicBoardBytes(t, a)
	_, err := a.EpicDoneActivate(free.ID, busy.ID, "why")
	wantSessionBusy(t, err, busy.ID)
	if got := epicBoardBytes(t, a); got != snap {
		t.Fatalf("a guard refusal on the next box closed the first anyway:\n%s", got)
	}

	offGuard(a, func() { mustActivate(t, a, held.ID) })
	if _, err := a.EpicDoneActivate(free.ID, held.ID, "why"); err != nil {
		t.Fatalf("an already-active next box is not written, so not guarded: %v", err)
	}

	snap = epicBoardBytes(t, a)
	_, err = a.EpicDoneActivate(held.ID, freeToo.ID, "why")
	wantSessionBusy(t, err, held.ID)
	if got := epicBoardBytes(t, a); got != snap {
		t.Fatalf("a guard refusal on the closing box wrote anyway:\n%s", got)
	}
}

// Only a failed write can split the switch once the judgments passed. The
// error then says what landed and which command finishes it, and that command
// does: the close stands, the next box is untouched until the retry.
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
	if e := mustLoadEpic(t, a, from); e.IsOpen() || e.Active {
		t.Errorf("the close landed before the failure: open=%v active=%v", e.IsOpen(), e.Active)
	}
	if e := mustLoadEpic(t, a, to); e.Active {
		t.Error("the next box opened although its record failed")
	}
	if _, _, _, err := a.EpicActivate(to, "why"); err != nil {
		t.Fatalf("the named command must finish the switch: %v", err)
	}
}
