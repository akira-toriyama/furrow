package app

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/akira-toriyama/furrow/v10/internal/gittest"
)

// writer is another process on a's board, under the same clock: its own
// first read of the board, its own notes, and name as its FURROW_AS ("" for a
// writer that never said who it is).
func writer(a *App, name string) *App {
	b := NewWithStore(a.Store, a.Cfg, a.Clock)
	b.As = name
	return b
}

// storedShard is task id as the store holds it — what a claim that no longer
// holds must still be read from.
func storedShard(t *testing.T, a *App, id string) string {
	t.Helper()
	idx, err := a.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	tk, i := idx.Find(id)
	if i < 0 {
		t.Fatalf("%s is not in the store", id)
	}
	data, err := core.MarshalTask(tk)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func claimNotes(a *App) []string {
	var out []string
	for _, n := range a.TakeNotes() {
		if strings.Contains(n, "is claimed by") {
			out = append(out, n)
		}
	}
	return out
}

// A claim is signed: without a name in FURROW_AS — or with one that is not
// one word — `claim` and `release` are refused before they read the board,
// under a kind of their own that names the variable.
func TestClaimAndReleaseNeedAName(t *testing.T) {
	a := newApp()
	task := mustAdd(t, a, "work", AddOpts{})
	before := storedShard(t, a, task.ID)
	for _, name := range []string{"", "two words", "tab\there", "line\nbreak"} {
		w := writer(a, name)
		_, cerr := w.Claim(task.ID)
		_, _, rerr := w.Release(task.ID)
		for verb, err := range map[string]error{"claim": cerr, "release": rerr} {
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindClaimUnnamed || fe.Code != core.CodeValidation {
				t.Fatalf("%s as %q: err = %v, want %s", verb, name, err, core.KindClaimUnnamed)
			}
			if details, _ := fe.Details.(map[string]any); details["env"] != EnvAs {
				t.Errorf("%s as %q: details = %v, want env=%s", verb, name, fe.Details, EnvAs)
			}
			if !strings.Contains(fe.Msg, EnvAs) {
				t.Errorf("%s as %q: message %q does not name %s", verb, name, fe.Msg, EnvAs)
			}
		}
	}
	if got := storedShard(t, a, task.ID); got != before {
		t.Errorf("a refused claim wrote the shard:\n%s", got)
	}
}

// `claim` makes the caller the holder for ClaimTTL from now and stamps the
// task; the holder claiming again moves the deadline and nothing else.
func TestClaimHoldsForTheTTLAndRenews(t *testing.T) {
	a, clk := newAppWith()
	task := mustAdd(t, a, "work", AddOpts{})
	clk.t = clk.t.Add(time.Minute)
	t1 := clk.Now()

	got, err := writer(a, "X").Claim(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Claim == nil || got.Claim.By != "X" || !got.Claim.Until.Equal(t1.Add(core.ClaimTTL)) {
		t.Fatalf("claim = %+v, want X until %v", got.Claim, t1.Add(core.ClaimTTL))
	}
	if !got.Updated.Equal(t1) {
		t.Errorf("updated = %v, want the claim's instant %v", got.Updated, t1)
	}

	clk.t = clk.t.Add(3 * time.Hour)
	again, err := writer(a, "X").Claim(task.ID)
	if err != nil {
		t.Fatalf("the holder claiming again must renew: %v", err)
	}
	if !again.Claim.Until.Equal(clk.Now().Add(core.ClaimTTL)) || again.Claim.By != "X" {
		t.Errorf("renewed claim = %+v, want X until %v", again.Claim, clk.Now().Add(core.ClaimTTL))
	}
	if again.Lane != got.Lane || again.Priority != got.Priority {
		t.Errorf("a claim moved the task: %s/%d, was %s/%d", again.Lane, again.Priority, got.Lane, got.Priority)
	}
}

// The one refusal a claim makes: a second NAME, while the first claim holds.
// The refusal carries the claim that holds; once that claim runs out, or is
// released, the second name takes the task.
func TestClaimIsRefusedOnlyWhileAnotherNameHolds(t *testing.T) {
	a, clk := newAppWith()
	task := mustAdd(t, a, "work", AddOpts{})
	held, err := writer(a, "X").Claim(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := storedShard(t, a, task.ID)

	clk.t = clk.t.Add(time.Hour)
	_, err = writer(a, "Y").Claim(task.ID)
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindClaimHeld || fe.Code != core.CodeValidation {
		t.Fatalf("err = %v, want %s", err, core.KindClaimHeld)
	}
	details, _ := fe.Details.(map[string]any)
	if c, ok := details["claim"].(core.Claim); !ok || c.By != "X" || !c.Until.Equal(held.Claim.Until) {
		t.Errorf("details = %v, want X's claim", fe.Details)
	}
	if !strings.Contains(fe.Msg, "claimed by X") || !strings.Contains(fe.Msg, "furrow release "+task.ID) {
		t.Errorf("message %q must name the holder and the way out", fe.Msg)
	}
	if got := storedShard(t, a, task.ID); got != before {
		t.Errorf("a refused claim wrote the shard:\n%s", got)
	}

	// The last instant the claim holds is the one before its deadline.
	clk.t = held.Claim.Until.Add(-time.Second)
	if _, err := writer(a, "Y").Claim(task.ID); core.AsError(err) == nil {
		t.Fatal("Y took the task one second before X's deadline")
	}
	clk.t = held.Claim.Until
	got, err := writer(a, "Y").Claim(task.ID)
	if err != nil {
		t.Fatalf("X's claim ran out; Y must take the task: %v", err)
	}
	if got.Claim.By != "Y" || !got.Claim.Until.Equal(clk.Now().Add(core.ClaimTTL)) {
		t.Errorf("claim = %+v, want Y's", got.Claim)
	}
}

// A closed task takes no claim: nothing on it would hold.
func TestClaimRefusesAClosedTask(t *testing.T) {
	a := newApp()
	task := mustAdd(t, a, "work", AddOpts{})
	if _, err := a.Done(task.ID); err != nil {
		t.Fatal(err)
	}
	_, err := writer(a, "X").Claim(task.ID)
	fe := core.AsError(err)
	if fe == nil || fe.Code != core.CodeValidation || fe.Kind == core.KindClaimHeld {
		t.Fatalf("err = %v, want a plain validation refusal", err)
	}
	if strings.Contains(storedShard(t, a, task.ID), `"claim"`) {
		t.Error("the refused claim was written")
	}
}

// `release` ends the claim that holds, whoever holds it, and reports whose
// it was; with nobody holding the task it writes nothing.
func TestReleaseEndsAnyClaimAndReportsTheHolder(t *testing.T) {
	a, clk := newAppWith()
	task := mustAdd(t, a, "work", AddOpts{})
	if _, err := writer(a, "X").Claim(task.ID); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(time.Minute)

	y := writer(a, "Y")
	got, was, err := y.Release(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if was == nil || was.By != "X" || got.Claim != nil {
		t.Fatalf("release = (claim %+v, was %+v), want X's claim ended", got.Claim, was)
	}
	if !got.Updated.Equal(clk.Now()) {
		t.Errorf("updated = %v, want the release's instant", got.Updated)
	}
	if strings.Contains(storedShard(t, a, task.ID), `"claim"`) {
		t.Error("the released claim is still in the shard")
	}
	if notes := claimNotes(y); len(notes) != 0 {
		t.Errorf("a release says whose claim it ended in its own result, not in a note: %v", notes)
	}

	clk.t = clk.t.Add(time.Minute)
	again, was, err := writer(a, "Y").Release(task.ID)
	if err != nil || was != nil {
		t.Fatalf("second release = (was %+v, err %v), want nothing to release", was, err)
	}
	if !again.Updated.Equal(got.Updated) {
		t.Error("a release with nothing to release stamped the task")
	}
}

// A claim that ran out is out of every reader's sight and stays in the
// shard: no write but `claim` and `release` touches the field, so a write on
// one machine can never meet the holder's renewal on another in a merge.
func TestALapsedClaimIsUnseenAndNeverRewritten(t *testing.T) {
	a, clk := newAppWith()
	task := mustAdd(t, a, "work", AddOpts{})
	held, err := writer(a, "X").Claim(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := `"by": "X"`

	clk.t = held.Claim.Until.Add(time.Hour)
	seen, _, err := writer(a, "").Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if seen.Claim != nil {
		t.Errorf("a claim past its deadline is still shown: %+v", seen.Claim)
	}
	z := writer(a, "Z")
	moved, err := z.Move(task.ID, "ready")
	if err != nil {
		t.Fatal(err)
	}
	if moved.Claim != nil {
		t.Errorf("the write's result shows the lapsed claim: %+v", moved.Claim)
	}
	if notes := claimNotes(z); len(notes) != 0 {
		t.Errorf("nobody holds the task, yet the write was told: %v", notes)
	}
	if got := storedShard(t, a, task.ID); !strings.Contains(got, stored) {
		t.Errorf("a write that is no claim rewrote the lapsed claim:\n%s", got)
	}
	// Nothing to release: the lapsed claim is left where it is.
	if _, was, err := writer(a, "Z").Release(task.ID); err != nil || was != nil {
		t.Fatalf("release of a lapsed claim = (was %+v, err %v)", was, err)
	}
	if got := storedShard(t, a, task.ID); !strings.Contains(got, stored) {
		t.Errorf("a release with nothing to release rewrote the shard:\n%s", got)
	}
}

// Closing a task ends its claim without rewriting it — whoever closes — and
// reopening it inside the deadline brings the claim back.
func TestClosingEndsAClaimAndReopeningRestoresIt(t *testing.T) {
	a, clk := newAppWith()
	task := mustAdd(t, a, "work", AddOpts{})
	held, err := writer(a, "X").Claim(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(time.Hour)

	done, err := writer(a, "").Done(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.Claim != nil {
		t.Errorf("the close's result still shows a holder: %+v", done.Claim)
	}
	if seen, _, _ := writer(a, "").Get(task.ID); seen.Claim != nil {
		t.Errorf("a closed task shows a holder: %+v", seen.Claim)
	}
	if got := storedShard(t, a, task.ID); !strings.Contains(got, `"by": "X"`) {
		t.Errorf("the close rewrote the claim:\n%s", got)
	}

	clk.t = clk.t.Add(time.Hour)
	back, err := writer(a, "").Move(task.ID, "ready")
	if err != nil {
		t.Fatal(err)
	}
	if back.Claim == nil || back.Claim.By != "X" || !back.Claim.Until.Equal(held.Claim.Until) {
		t.Errorf("reopened inside the deadline: claim = %+v, want X's back", back.Claim)
	}
}

// Reopening a task inside its claim's deadline makes it someone's again, so
// the writer that reopened it is told whose — it read a task nobody held. The
// holder reopening its own task is told nothing.
func TestReopeningIntoAnotherNamesClaimIsTold(t *testing.T) {
	setup := func(t *testing.T) (*App, string, string) {
		t.Helper()
		a, clk := newAppWith()
		task := mustAdd(t, a, "work", AddOpts{})
		held, err := writer(a, "X").Claim(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		clk.t = clk.t.Add(time.Hour)
		if _, err := writer(a, "X").Done(task.ID); err != nil {
			t.Fatal(err)
		}
		clk.t = clk.t.Add(time.Hour)
		want := task.ID + " is claimed by X until " + held.Claim.Until.Format(time.RFC3339) + " again — the claim was still running when the task reopened"
		return a, task.ID, want
	}
	for _, who := range []string{"Y", ""} {
		a, id, want := setup(t)
		w := writer(a, who)
		if _, err := w.Move(id, "ready"); err != nil {
			t.Fatal(err)
		}
		if got := claimNotes(w); !slices.Equal(got, []string{want}) {
			t.Errorf("as %q: notes = %q, want one: %q", who, got, want)
		}
	}
	a, id, _ := setup(t)
	x := writer(a, "X")
	if _, err := x.Move(id, "ready"); err != nil {
		t.Fatal(err)
	}
	if got := claimNotes(x); len(got) != 0 {
		t.Errorf("the holder reopened its own task and was told: %q", got)
	}
}

// A write can change a held task's body after the index is saved: removing a
// task with --force de-links the bodies that named it. The holder of one of
// those is owed the same line.
func TestSeveringALinkInAHeldTasksBodyIsTold(t *testing.T) {
	a, clk := newAppWith()
	gone := mustAdd(t, a, "to remove", AddOpts{})
	held := mustAdd(t, a, "held", AddOpts{Body: "see [[" + gone.ID + "]]"})
	if _, err := writer(a, "X").Claim(held.ID); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(time.Minute)
	w := writer(a, "Y")
	if _, err := w.RemoveTasks([]string{gone.ID}, RemoveOpts{Force: true, Apply: true}); err != nil {
		t.Fatal(err)
	}
	if body, _ := a.Store.LoadBody(held.ID); strings.Contains(body, "[["+gone.ID+"]]") {
		t.Fatalf("the link was not severed:\n%s", body)
	}
	if got := claimNotes(w); len(got) != 1 || !strings.HasPrefix(got[0], held.ID+" is claimed by X until ") {
		t.Errorf("notes = %q, want one line for %s", got, held.ID)
	}
}

// Every other write to a task another name holds goes through, and is told
// who holds it — once per task, whatever the write was.
func TestAWriteToAHeldTaskIsToldTheHolder(t *testing.T) {
	setup := func(t *testing.T) (*App, *fixedClock, string, string) {
		t.Helper()
		a, clk := newAppWith()
		task := mustAdd(t, a, "work", AddOpts{})
		held, err := writer(a, "X").Claim(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := task.ID + " is claimed by X until " + held.Claim.Until.Format(time.RFC3339) + " — the write went through"
		return a, clk, task.ID, want
	}
	for name, write := range map[string]func(w *App, id string) error{
		"a lane move": func(w *App, id string) error { _, err := w.Move(id, "ready"); return err },
		"a close":     func(w *App, id string) error { _, err := w.Done(id); return err },
		// Under the fixed clock this lands in the second the shard was last
		// stamped, so the shard's bytes do not change: the body counts alone.
		"a note in the same second": func(w *App, id string) error { _, err := w.AddNote(id, "seen"); return err },
		"a checklist row":           func(w *App, id string) error { _, err := w.AddCheck(id, "step"); return err },
		"a field edit over several ids": func(w *App, id string) error {
			other, err := w.Add("beside it", AddOpts{})
			if err != nil {
				return err
			}
			_, _, err = w.SetMany([]string{other.ID, id}, SetOpts{Value: ptr(3)})
			return err
		},
		"a body replacement": func(w *App, id string) error { _, _, err := w.SetBody(id, "# work\n\nrewritten\n", nil); return err },
		"a removal": func(w *App, id string) error {
			_, err := w.RemoveTasks([]string{id}, RemoveOpts{Apply: true})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, who := range []string{"Y", ""} {
				a, clk, id, want := setup(t)
				if name != "a note in the same second" {
					clk.t = clk.t.Add(time.Minute)
				}
				w := writer(a, who)
				if err := write(w, id); err != nil {
					t.Fatalf("as %q: the write must go through: %v", who, err)
				}
				if got := claimNotes(w); !slices.Equal(got, []string{want}) {
					t.Errorf("as %q: notes = %q, want one: %q", who, got, want)
				}
			}
			// The holder's own write is nobody else's business.
			a, clk, id, _ := setup(t)
			clk.t = clk.t.Add(time.Minute)
			x := writer(a, "X")
			if err := write(x, id); err != nil {
				t.Fatal(err)
			}
			if got := claimNotes(x); len(got) != 0 {
				t.Errorf("the holder was told about its own claim: %q", got)
			}
		})
	}

	t.Run("once per task and only for the task written", func(t *testing.T) {
		a, clk, id, want := setup(t)
		other := mustAdd(t, a, "someone else's", AddOpts{})
		if _, err := writer(a, "X").Claim(other.ID); err != nil {
			t.Fatal(err)
		}
		clk.t = clk.t.Add(time.Minute)
		w := writer(a, "Y")
		if _, err := w.AddNote(id, "one"); err != nil {
			t.Fatal(err)
		}
		clk.t = clk.t.Add(time.Minute)
		if _, err := w.Move(id, "ready"); err != nil {
			t.Fatal(err)
		}
		if got := claimNotes(w); !slices.Equal(got, []string{want}) {
			t.Errorf("notes = %q, want one line for %s and none for the task not written", got, id)
		}
	})

	t.Run("a read is told nothing", func(t *testing.T) {
		a, _, id, _ := setup(t)
		w := writer(a, "Y")
		if _, _, err := w.Get(id); err != nil {
			t.Fatal(err)
		}
		if got := claimNotes(w); len(got) != 0 {
			t.Errorf("a read was told: %q", got)
		}
	})

	t.Run("a refused claim is an error, not a note", func(t *testing.T) {
		a, _, id, _ := setup(t)
		w := writer(a, "Y")
		if _, err := w.Claim(id); err == nil {
			t.Fatal("Y's claim must be refused")
		}
		if got := claimNotes(w); len(got) != 0 {
			t.Errorf("the refusal also left a note: %q", got)
		}
	})
}

// A claim rides the archive like any other key: the task is closed, so
// nobody holds it, and the shard that comes back carries the claim as written.
func TestArchiveKeepsAClaimAsWritten(t *testing.T) {
	a := newFSApp(t)
	clk := &fixedClock{t: defaultNow}
	a.Clock = clk
	task := mustAdd(t, a, "work", AddOpts{})
	a.As = "X"
	if _, err := a.Claim(task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Done(task.ID); err != nil {
		t.Fatal(err)
	}
	want := shardBytes(t, a.Dir[:len(a.Dir)-len(DirName)-1], task.ID)
	clk.t = clk.t.Add(2 * 24 * time.Hour)
	if _, err := a.Archive(1, false); err != nil {
		t.Fatal(err)
	}
	items, _, err := a.GetBatchArchived([]string{task.ID}, false)
	if err != nil || len(items) != 1 {
		t.Fatalf("archived read = (%d items, %v)", len(items), err)
	}
	if items[0].Task.Claim != nil {
		t.Errorf("an archived task shows a holder: %+v", items[0].Task.Claim)
	}
	if _, err := a.Unarchive([]string{task.ID}); err != nil {
		t.Fatal(err)
	}
	got := shardBytes(t, a.Dir[:len(a.Dir)-len(DirName)-1], task.ID)
	if !bytes.Contains(got, []byte(`"by": "X"`)) || !bytes.Equal(got, want) {
		t.Errorf("the claim did not survive the archive round trip:\nbefore: %s\nafter:  %s", want, got)
	}
}

// Two machines claim one task and sync. The merge keeps the claim taken
// first, the second machine's sync still pushes — a claim conflict would have
// no remedy — and that sync is what tells the loser.
func TestSyncKeepsTheFirstClaimAndTellsTheLoser(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	claimAs := func(dir, name string, at time.Time) {
		t.Helper()
		b := boardAt(t, dir, at)
		b.As = name
		if _, err := b.Claim(id); err != nil {
			t.Fatal(err)
		}
	}
	claimAs(cloneA, "X", t1)
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	claimAs(cloneB, "Y", t2)

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatalf("two claims must merge, not stop the sync: %v", err)
	}
	if !p.Pushed || p.Conflict {
		t.Errorf("progress = %+v; want pushed and no conflict", p)
	}
	if len(p.ClaimsLost) != 1 {
		t.Fatalf("claims_lost = %+v, want the one claim Y lost", p.ClaimsLost)
	}
	lost := p.ClaimsLost[0]
	if lost.ID != id || lost.Claim.By != "X" || !lost.Claim.Until.Equal(t1.Add(core.ClaimTTL)) ||
		lost.Lost == nil || lost.Lost.By != "Y" || !lost.Lost.Until.Equal(t2.Add(core.ClaimTTL)) {
		t.Errorf("claims_lost[0] = %+v (lost %+v), want X's kept over Y's", lost, lost.Lost)
	}
	for _, dir := range []string{cloneA, cloneB} {
		if dir == cloneA {
			if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
				t.Fatal(err)
			}
		}
		tk, _, err := boardAt(t, dir, t2).Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if tk.Claim == nil || tk.Claim.By != "X" {
			t.Errorf("%s: claim = %+v, want X's on both machines", dir, tk.Claim)
		}
	}
}

// The other meetings of a claim in a sync lose nothing worth a line — the
// holder renewing on two machines — or lose a release, which is told too.
func TestSyncReportsALostReleaseAndNotARenewal(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	as := func(dir, name string, at time.Time) *App {
		t.Helper()
		b := boardAt(t, dir, at)
		b.As = name
		return b
	}
	sync := func(dir string) *SyncProgress {
		t.Helper()
		p, err := openBoard(t, dir).Sync(context.Background(), SyncOpts{})
		if err != nil {
			t.Fatalf("sync %s: %v", dir, err)
		}
		return p
	}
	// X holds the task on both machines.
	if _, err := as(cloneA, "X", t1).Claim(id); err != nil {
		t.Fatal(err)
	}
	sync(cloneA)
	sync(cloneB)

	// X renews on A; the same X renews later on B: one holder, nothing lost.
	if _, err := as(cloneA, "X", t1.Add(time.Hour)).Claim(id); err != nil {
		t.Fatal(err)
	}
	sync(cloneA)
	if _, err := as(cloneB, "X", t2.Add(2*time.Hour)).Claim(id); err != nil {
		t.Fatal(err)
	}
	if p := sync(cloneB); len(p.ClaimsLost) != 0 {
		t.Errorf("a renewal on two machines reported a loss: %+v", p.ClaimsLost)
	}
	sync(cloneA)

	// Y releases on B a claim X has renewed again on A: the release never saw
	// that claim, so the claim stays and B is told.
	if _, err := as(cloneA, "X", t1.Add(3*time.Hour)).Claim(id); err != nil {
		t.Fatal(err)
	}
	sync(cloneA)
	if _, _, err := as(cloneB, "Y", t2.Add(4*time.Hour)).Release(id); err != nil {
		t.Fatal(err)
	}
	p := sync(cloneB)
	if len(p.ClaimsLost) != 1 || p.ClaimsLost[0].Lost != nil || p.ClaimsLost[0].Claim.By != "X" ||
		!p.ClaimsLost[0].Claim.Until.Equal(t1.Add(3*time.Hour).Add(core.ClaimTTL)) {
		t.Errorf("claims_lost = %+v, want X's renewed claim kept over the release", p.ClaimsLost)
	}
}

// Local commits replay one at a time, so one task can meet the merge twice:
// Y claims, then gives the claim up again, all before syncing into X's. The
// sync reports the claim Y lost — the write that mattered — once, and not the
// release that followed it.
func TestSyncReportsTheLostClaimOverALaterRelease(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB, id, t1, t2 := mergeClones(t)
	x := boardAt(t, cloneA, t1)
	x.As = "X"
	if _, err := x.Claim(id); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoard(t, cloneA).Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	y := boardAt(t, cloneB, t2)
	y.As = "Y"
	if _, err := y.Claim(id); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "claim")
	y = boardAt(t, cloneB, t2.Add(time.Minute))
	y.As = "Y"
	if _, _, err := y.Release(id); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "release")

	p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.ClaimsLost) != 1 || p.ClaimsLost[0].Claim.By != "X" || p.ClaimsLost[0].Lost == nil || p.ClaimsLost[0].Lost.By != "Y" {
		t.Errorf("claims_lost = %+v, want one entry: Y's claim lost to X's", p.ClaimsLost)
	}
	tk, _, err := boardAt(t, cloneB, t2).Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Claim == nil || tk.Claim.By != "X" {
		t.Errorf("claim = %+v, want X's kept", tk.Claim)
	}
}

// The sync commit says who synced, when the process has a name.
func TestSyncTrailerCarriesTheWriterName(t *testing.T) {
	ctx := context.Background()
	tr := syncTrailer(ctx, "thread-7", "/tmp/some board")
	if !strings.Contains(tr, " as=thread-7 dir=/tmp/some board") {
		t.Errorf("trailer %q must carry as= just before dir", tr)
	}
	for _, name := range []string{"", "two words", "line\nbreak"} {
		if tr := syncTrailer(ctx, name, "/tmp/b"); strings.Contains(tr, "as=") || strings.Contains(tr, "\n") {
			t.Errorf("trailer for the name %q = %q: a name that is not one word must be left out", name, tr)
		}
	}
}
