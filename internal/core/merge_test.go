package core

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// mergeFixture is the t-v1fg shape: a task both sides last saw open, then the
// bot closed it while a session ticked its checklist, each stamping `updated`
// in its own second.
func mergeFixture(t *testing.T) (base, bot, session []byte, t0 time.Time) {
	t.Helper()
	t0 = time.Date(2026, 10, 5, 4, 47, 0, 0, time.UTC)
	task := func(mut func(*Task)) []byte {
		tk := &Task{ID: "t-kbjr", Title: "shared", Lane: "in-progress", Priority: 10,
			Checklist: []ChecklistItem{{Text: "step", Done: false}},
			Created:   t0, Updated: t0}
		mut(tk)
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	base = task(func(*Task) {})
	bot = task(func(tk *Task) {
		closed := t0.Add(41 * time.Second)
		tk.Lane, tk.Closed, tk.Updated = "done", &closed, closed
	})
	session = task(func(tk *Task) {
		tk.Checklist[0].Done = true
		tk.Updated = t0.Add(42 * time.Second)
	})
	return base, bot, session, t0
}

func mustTask(t *testing.T, data []byte) *Task {
	t.Helper()
	tk, err := UnmarshalTask(data)
	if err != nil {
		t.Fatalf("merged shard does not decode: %v\n%s", err, data)
	}
	return tk
}

// Disjoint fields merge: the bot's close and the session's tick both land,
// `updated` is the later stamp, and the bytes are exactly what MarshalTask
// writes (so the next save is zero-churn).
func TestMergeShardDisjointFieldsBothLand(t *testing.T) {
	base, bot, session, t0 := mergeFixture(t)
	for name, sides := range map[string][2][]byte{"ours=bot": {bot, session}, "ours=session": {session, bot}} {
		t.Run(name, func(t *testing.T) {
			merged, conflicts, err := MergeShard(ShardTask, base, sides[0], sides[1])
			if err != nil || len(conflicts) > 0 {
				t.Fatalf("err=%v conflicts=%v", err, conflicts)
			}
			tk := mustTask(t, merged)
			if tk.Lane != "done" || tk.Closed == nil || !tk.Closed.Equal(t0.Add(41*time.Second)) {
				t.Errorf("bot's close lost: lane=%q closed=%v", tk.Lane, tk.Closed)
			}
			if len(tk.Checklist) != 1 || !tk.Checklist[0].Done {
				t.Errorf("session's tick lost: %+v", tk.Checklist)
			}
			if !tk.Updated.Equal(t0.Add(42 * time.Second)) {
				t.Errorf("updated = %v; want the later stamp", tk.Updated)
			}
			again, err := MarshalTask(tk)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(again, merged) {
				t.Errorf("merge result is not canonical:\n%s\nvs\n%s", merged, again)
			}
		})
	}
}

// The symmetric case must not depend on which side git calls ours.
func TestMergeShardIsSymmetric(t *testing.T) {
	base, bot, session, _ := mergeFixture(t)
	a, _, err := MergeShard(ShardTask, base, bot, session)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := MergeShard(ShardTask, base, session, bot)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("merge depends on side order:\n%s\nvs\n%s", a, b)
	}
}

// The same key set to different values on both sides is a real conflict: no
// merged bytes, the key named, no error.
func TestMergeShardSameFieldDifferentValuesConflicts(t *testing.T) {
	base, _, _, t0 := mergeFixture(t)
	retitle := func(title string, at time.Time) []byte {
		tk := mustTask(t, base)
		tk.Title, tk.Updated = title, at
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	merged, conflicts, err := MergeShard(ShardTask, base, retitle("A wins", t0.Add(time.Second)), retitle("B wins", t0.Add(2*time.Second)))
	if err != nil {
		t.Fatal(err)
	}
	if merged != nil {
		t.Errorf("a conflicted merge must return no bytes, got:\n%s", merged)
	}
	if len(conflicts) != 1 || conflicts[0] != "title" {
		t.Errorf("conflicts = %v; want [title] (updated resolves by clock, title does not)", conflicts)
	}
}

// Both sides closed the task (a PR footer's apply and a session's `done`):
// lane agrees, the first close is the close, and the later `updated` wins.
func TestMergeShardDoubleCloseKeepsFirstClose(t *testing.T) {
	base, _, _, t0 := mergeFixture(t)
	closeAt := func(at time.Time) []byte {
		tk := mustTask(t, base)
		tk.Lane, tk.Closed, tk.Updated = "done", &at, at
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	first, second := t0.Add(41*time.Second), t0.Add(42*time.Second)
	merged, conflicts, err := MergeShard(ShardTask, base, closeAt(second), closeAt(first))
	if err != nil || len(conflicts) > 0 {
		t.Fatalf("err=%v conflicts=%v", err, conflicts)
	}
	tk := mustTask(t, merged)
	if tk.Closed == nil || !tk.Closed.Equal(first) {
		t.Errorf("closed = %v; want the first close %v", tk.Closed, first)
	}
	if !tk.Updated.Equal(second) {
		t.Errorf("updated = %v; want the later stamp %v", tk.Updated, second)
	}
}

// A reopen on one side against a re-close on the other is a disagreement about
// the task, not about clocks: `closed` null vs a stamp conflicts.
func TestMergeShardReopenVersusCloseConflicts(t *testing.T) {
	base, bot, _, t0 := mergeFixture(t)
	reopened := func() []byte {
		tk := mustTask(t, bot)
		tk.Lane, tk.Closed, tk.Updated = "ready", nil, t0.Add(50*time.Second)
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}()
	reclosed := func() []byte {
		tk := mustTask(t, bot)
		at := t0.Add(60 * time.Second)
		tk.Closed, tk.Updated = &at, at
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}()
	_, conflicts, err := MergeShard(ShardTask, bot, reopened, reclosed)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(conflicts, ",") != "closed" {
		t.Errorf("conflicts = %v; want [closed] (lane changed on one side only, so it merges)", conflicts)
	}
	_ = base
}

// A key one side REMOVED (omitempty: `due` cleared) and the other left alone
// stays removed; a key one side ADDED lands — presence is a value like any other.
func TestMergeShardAddedAndRemovedKeys(t *testing.T) {
	base, _, _, t0 := mergeFixture(t)
	due := t0.Add(24 * time.Hour)
	withDue := func() []byte {
		tk := mustTask(t, base)
		tk.Due = &due
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}()
	cleared := func() []byte { // from withDue: due removed, updated advanced
		tk := mustTask(t, withDue)
		tk.Due, tk.Updated = nil, t0.Add(time.Second)
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}()
	labelled := func() []byte { // from withDue: a label added, updated advanced
		tk := mustTask(t, withDue)
		tk.Labels, tk.Updated = []string{"bug"}, t0.Add(2*time.Second)
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}()
	merged, conflicts, err := MergeShard(ShardTask, withDue, cleared, labelled)
	if err != nil || len(conflicts) > 0 {
		t.Fatalf("err=%v conflicts=%v", err, conflicts)
	}
	tk := mustTask(t, merged)
	if tk.Due != nil {
		t.Errorf("the cleared due came back: %v", tk.Due)
	}
	if len(tk.Labels) != 1 || tk.Labels[0] != "bug" {
		t.Errorf("the added label was lost: %v", tk.Labels)
	}
}

// Unknown keys (a newer binary's field) survive the merge exactly as the
// passthrough would carry them, and a side that adds one is honoured as a
// change like any other.
func TestMergeShardPreservesUnknownKeys(t *testing.T) {
	base, bot, session, _ := mergeFixture(t)
	withFuture := []byte(strings.TrimSuffix(string(session), "}\n") + `,"blocked":true}` + "\n")
	merged, conflicts, err := MergeShard(ShardTask, base, bot, withFuture)
	if err != nil || len(conflicts) > 0 {
		t.Fatalf("err=%v conflicts=%v", err, conflicts)
	}
	tk := mustTask(t, merged)
	if keys := tk.ExtraKeys(); len(keys) != 1 || keys[0] != "blocked" {
		t.Errorf("unknown key dropped by the merge: extras=%v\n%s", keys, merged)
	}
	if tk.Lane != "done" {
		t.Errorf("the known-field merge must still happen beside the unknown key: lane=%q", tk.Lane)
	}
}

// A hand-edit's whitespace is not a change: the same value pretty-printed
// differently compares equal.
func TestMergeShardIgnoresWhitespaceDifferences(t *testing.T) {
	base, bot, session, _ := mergeFixture(t)
	var loose bytes.Buffer
	if err := json.Indent(&loose, session, "", "\t"); err != nil {
		t.Fatal(err)
	}
	_, conflicts, err := MergeShard(ShardTask, base, bot, loose.Bytes())
	if err != nil || len(conflicts) > 0 {
		t.Fatalf("err=%v conflicts=%v", err, conflicts)
	}
}

// No common ancestor (both sides created the shard): equal content merges,
// divergent content conflicts on the differing keys.
func TestMergeShardWithoutBase(t *testing.T) {
	_, bot, session, _ := mergeFixture(t)
	if _, conflicts, err := MergeShard(ShardTask, nil, bot, bot); err != nil || len(conflicts) > 0 {
		t.Errorf("identical both-added shards must merge: err=%v conflicts=%v", err, conflicts)
	}
	_, conflicts, err := MergeShard(ShardTask, nil, bot, session)
	if err != nil {
		t.Fatal(err)
	}
	// updated resolves by clock, and `closed` — null on the session's side, a
	// stamp on the bot's — is set on one side only; every other differing key
	// is a conflict.
	if strings.Join(conflicts, ",") != "checklist,lane" {
		t.Errorf("conflicts = %v; want [checklist lane]", conflicts)
	}
}

// Two clones that each wrote the same new shard — no common ancestor — and
// each set a field the other left unset: one closed the epic (`closed` is an
// explicit null on the other side), one gave it an anchor day (an omitted key
// on the other side). Null and absent are "not set here", not a change, so
// the merge carries both; against a literally empty base every such pair read
// as two different changes and the two clones could never sync again.
func TestMergeShardWithoutBaseTreatsNullAsUnset(t *testing.T) {
	t0 := time.Date(2026, 10, 5, 4, 47, 0, 0, time.UTC)
	box := func(mut func(*Epic)) []byte {
		e := &Epic{ID: "e-k3m9", Title: "epic", Created: t0, Updated: t0}
		mut(e)
		data, err := MarshalEpic(e)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	closedAt := t0.Add(time.Second)
	closed := box(func(e *Epic) { e.Closed = &closedAt })
	anchored := box(func(e *Epic) { e.Anchor = "2026-11-01" })
	for name, sides := range map[string][2][]byte{"closed then anchored": {closed, anchored}, "anchored then closed": {anchored, closed}} {
		merged, conflicts, err := MergeShard(ShardEpic, nil, sides[0], sides[1])
		if err != nil || len(conflicts) > 0 {
			t.Fatalf("%s: err=%v conflicts=%v; want a clean merge", name, err, conflicts)
		}
		e, err := UnmarshalEpic(merged)
		if err != nil {
			t.Fatal(err)
		}
		if e.Closed == nil || !e.Closed.Equal(closedAt) || e.Anchor != "2026-11-01" {
			t.Errorf("%s: merged epic = %s; want both fields", name, merged)
		}
	}
}

// An epic two clones each activated merges to one active epic whose `activated`
// is the later of the two instants: the field says when the epic was LAST
// activated, so the later activation is the truth, as with `updated`. Without
// the rule every such pair stopped the sync on `activated` — the same
// command, typed twice. An activation on one side and an unrelated edit on
// the other land together.
func TestMergeShardActivatedIsTheLaterActivation(t *testing.T) {
	t0 := time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC)
	t1, t2 := t0.Add(time.Minute), t0.Add(2*time.Minute)
	epic := func(mut func(*Epic)) []byte {
		e := &Epic{ID: "e-act", Title: "epic", Created: t0, Updated: t0}
		if mut != nil {
			mut(e)
		}
		data, err := MarshalEpic(e)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	activated := func(at time.Time) func(*Epic) {
		return func(e *Epic) { e.Lane, e.Activated, e.Updated = "active", &at, at }
	}
	for name, c := range map[string]struct {
		base, ours, theirs []byte
		want               time.Time
		title              string
	}{
		"both activate an epic never opened": {epic(nil), epic(activated(t1)), epic(activated(t2)), t2, "epic"},
		"the later one is ours":              {epic(nil), epic(activated(t2)), epic(activated(t1)), t2, "epic"},
		"both re-activate":                   {epic(func(e *Epic) { e.Activated = &t0 }), epic(activated(t2)), epic(activated(t1)), t2, "epic"},
		"an activation and a retitle": {epic(nil), epic(activated(t1)),
			epic(func(e *Epic) { e.Title, e.Updated = "renamed", t2 }), t1, "renamed"},
	} {
		merged, conflicts, err := MergeShard(ShardEpic, c.base, c.ours, c.theirs)
		if err != nil || len(conflicts) > 0 {
			t.Fatalf("%s: err=%v conflicts=%v; want a clean merge", name, err, conflicts)
		}
		e, err := UnmarshalEpic(merged)
		if err != nil {
			t.Fatal(err)
		}
		if e.Lane != "active" || e.Activated == nil || !e.Activated.Equal(c.want) || e.Title != c.title || !e.Updated.Equal(t2) {
			t.Errorf("%s: merged = %s; want active, activated %s, title %q, updated %s", name, merged, c.want, c.title, t2)
		}
	}
}

// An epic's lane is a decision, like a task's: moved to two different lanes, it
// is a conflict on `lane` and on nothing else — the stamps the two moves carry
// are clocks, or one side's alone. The same move typed twice merges, and one
// side's move lands beside the other's edit.
func TestMergeShardEpicLane(t *testing.T) {
	l := recLanes
	t0 := time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC)
	t1, t2 := t0.Add(time.Minute), t0.Add(2*time.Minute)
	epic := func(lane string, muts ...func(*Epic)) []byte {
		t.Helper()
		e := &Epic{ID: "e-lane", Title: "epic", Created: t0, Updated: t0}
		e.EnterLane(l, lane, t0)
		for _, mut := range muts {
			mut(e)
		}
		data, err := MarshalEpic(e)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	move := func(lane string, at time.Time) func(*Epic) {
		return func(e *Epic) { e.EnterLane(l, lane, at); e.Updated = at }
	}
	retitle := func(e *Epic) { e.Title, e.Updated = "renamed", t2 }
	for name, c := range map[string]struct {
		from         string
		ours, theirs func(*Epic)
		lane         string // "" is a conflict on lane alone
		closed       *time.Time
	}{
		"activated here, closed there":       {l.Default, move(l.Active, t1), move(l.Done, t2), "", nil},
		"to two open lanes":                  {l.Default, move(l.Active, t1), move(l.Standing, t2), "", nil},
		"to two closed lanes":                {l.Active, move(l.Done, t1), move("dropped", t2), "", nil},
		"reopened here, dropped there":       {l.Done, move(l.Default, t1), move("dropped", t2), "", nil},
		"closed twice into one lane":         {l.Active, move(l.Done, t2), move(l.Done, t1), l.Done, &t1},
		"closed here, retitled there":        {l.Active, move(l.Done, t1), retitle, l.Done, &t1},
		"retitled here, made standing there": {l.Default, retitle, move(l.Standing, t1), l.Standing, nil},
	} {
		merged, conflicts, err := MergeShard(ShardEpic, epic(c.from), epic(c.from, c.ours), epic(c.from, c.theirs))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.lane == "" {
			if !slices.Equal(conflicts, []string{"lane"}) {
				t.Errorf("%s: conflicts = %v, want [lane]", name, conflicts)
			}
			continue
		}
		if len(conflicts) > 0 {
			t.Errorf("%s: conflicts = %v, want a clean merge", name, conflicts)
			continue
		}
		e, err := UnmarshalEpic(merged)
		if err != nil {
			t.Fatal(err)
		}
		if e.Lane != c.lane || (e.Closed == nil) != (c.closed == nil) || (c.closed != nil && !e.Closed.Equal(*c.closed)) {
			t.Errorf("%s: merged = %s; want lane %q, closed %v", name, merged, c.lane, c.closed)
		}
	}
}

// A side that is not a shard at all is a validation error, never a merge.
func TestMergeShardRejectsNonObjects(t *testing.T) {
	base, bot, _, _ := mergeFixture(t)
	for _, bad := range [][]byte{[]byte(`[]`), []byte(`null`), []byte(`{"id":`), []byte(`"x"`)} {
		if _, _, err := MergeShard(ShardTask, base, bot, bad); err == nil {
			t.Errorf("MergeShard(..., %s) must fail", bad)
		}
	}
	// A valid object the task decoder refuses (a type mismatch) is an error too.
	broken := []byte(strings.TrimSuffix(string(bot), "}\n") + `,"nothing":1}` + "\n")
	broken = bytes.Replace(broken, []byte(`"priority": 10`), []byte(`"priority": "ten"`), 1)
	if _, _, err := MergeShard(ShardTask, base, bot, broken); err == nil {
		t.Error("a merge the task decoder refuses must surface as an error")
	}
}

// The epic kind canonicalises through its own marshaller.
func TestMergeShardEpicKind(t *testing.T) {
	t0 := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
	epic := func(mut func(*Epic)) []byte {
		e := &Epic{ID: "e-k3m9", Title: "epic", Created: t0, Updated: t0}
		mut(e)
		data, err := MarshalEpic(e)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	base := epic(func(*Epic) {})
	retitled := epic(func(e *Epic) { e.Title, e.Updated = "epic!", t0.Add(time.Second) })
	closedAt := t0.Add(2 * time.Second)
	closed := epic(func(e *Epic) { e.Closed, e.Updated = &closedAt, closedAt })
	merged, conflicts, err := MergeShard(ShardEpic, base, retitled, closed)
	if err != nil || len(conflicts) > 0 {
		t.Fatalf("err=%v conflicts=%v", err, conflicts)
	}
	e, err := UnmarshalEpic(merged)
	if err != nil {
		t.Fatal(err)
	}
	if e.Title != "epic!" || e.Closed == nil || !e.Updated.Equal(closedAt) {
		t.Errorf("epic merge lost a side: %+v", e)
	}
}

// A close of a REPEATING task is never merged: closing mints the occurrence
// from the closer's base, so a double close is two series and an edit racing a
// close is lost on the predecessor. Both must stay a conflict (review of #451).
func TestMergeShardNeverMergesACloseOfARepeatingTask(t *testing.T) {
	t0 := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
	task := func(mut func(*Task)) []byte {
		due := t0.Add(24 * time.Hour)
		tk := &Task{ID: "t-rep", Title: "weekly", Lane: "inbox", Priority: 10, Created: t0, Updated: t0, Due: &due, Repeat: "FREQ=WEEKLY", RepeatAnchor: &due}
		mut(tk)
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	base := task(func(*Task) {})
	closeAt := func(at time.Time) []byte {
		return task(func(tk *Task) {
			tk.Lane, tk.Closed, tk.Updated, tk.Repeat, tk.RepeatAnchor = "done", &at, at, "", nil
		})
	}
	snoozed := task(func(tk *Task) { d := t0.Add(48 * time.Hour); tk.Due, tk.Updated = &d, t0.Add(time.Second) })

	// The base never repeated: one side bound a rule, the other closed. Key by
	// key that is a done task carrying a rule — no occurrence, a dead series —
	// so the rule on EITHER side makes the close a conflict.
	plain := task(func(tk *Task) { tk.Repeat, tk.RepeatAnchor = "", nil })
	madeRepeating := task(func(tk *Task) { tk.Updated = t0.Add(time.Second) })
	closedPlain := task(func(tk *Task) {
		at := t0.Add(41 * time.Second)
		tk.Lane, tk.Closed, tk.Updated, tk.Repeat, tk.RepeatAnchor = "done", &at, at, "", nil
	})
	for name, c := range map[string]struct{ base, ours, theirs []byte }{
		"double close":            {base, closeAt(t0.Add(41 * time.Second)), closeAt(t0.Add(42 * time.Second))},
		"close vs snooze":         {base, closeAt(t0.Add(41 * time.Second)), snoozed},
		"snooze vs close":         {base, snoozed, closeAt(t0.Add(41 * time.Second))},
		"made repeating vs close": {plain, madeRepeating, closedPlain},
		"close vs made repeating": {plain, closedPlain, madeRepeating},
	} {
		merged, conflicts, err := MergeShard(ShardTask, c.base, c.ours, c.theirs)
		if err != nil {
			t.Fatal(err)
		}
		if merged != nil || !slices.Contains(conflicts, "closed") {
			t.Errorf("%s: merged=%v conflicts=%v; want no bytes and a closed conflict", name, merged != nil, conflicts)
		}
	}
	// Two snoozes of the same series do not involve the close and still conflict
	// on due, as any same-field disagreement does; a snooze against a label is fine.
	labelled := task(func(tk *Task) { tk.Labels, tk.Updated = []string{"chore"}, t0.Add(2*time.Second) })
	if _, conflicts, err := MergeShard(ShardTask, base, snoozed, labelled); err != nil || len(conflicts) > 0 {
		t.Errorf("a snooze beside a label on a repeating task must merge: err=%v conflicts=%v", err, conflicts)
	}
}

// A shard both sides ADDED is where the steps printed for two closes of a
// repeating task end, so the rule of the shard the two diverged from makes no
// conflict of the stamps there: the first close stays, as on any other task.
// A rule a side still carries does.
func TestMergeAddedShardMergesTwoClosesOfATaskThatRepeatedWhereTheyDiverged(t *testing.T) {
	t0 := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
	due := t0.Add(24 * time.Hour)
	task := func(mut func(*Task)) []byte {
		tk := &Task{ID: "t-rep", Title: "weekly", Lane: "inbox", Priority: 10, Created: t0, Updated: t0, Due: &due, Repeat: "FREQ=WEEKLY", RepeatAnchor: &due}
		mut(tk)
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	closeAt := func(at time.Time) []byte {
		return task(func(tk *Task) {
			tk.Lane, tk.Closed, tk.Updated, tk.Repeat, tk.RepeatAnchor = "done", &at, at, "", nil
		})
	}
	base, first := task(func(*Task) {}), t0.Add(41*time.Second)

	merged, conflicts, err := MergeAddedShard(ShardTask, base, closeAt(first.Add(time.Second)), closeAt(first))
	if err != nil || len(conflicts) > 0 {
		t.Fatalf("two closes: err=%v conflicts=%v; want them merged", err, conflicts)
	}
	if tk := mustTask(t, merged); tk.Closed == nil || !tk.Closed.Equal(first) || tk.Repeat != "" {
		t.Errorf("merged closed=%v repeat=%q; want the first close and no rule", tk.Closed, tk.Repeat)
	}
	labelled := task(func(tk *Task) { tk.Labels, tk.Updated = []string{"chore"}, t0.Add(time.Second) })
	if _, conflicts, err := MergeAddedShard(ShardTask, base, closeAt(first), labelled); err != nil || !slices.Contains(conflicts, "closed") {
		t.Errorf("a close against a side that still repeats: err=%v conflicts=%v; want a closed conflict", err, conflicts)
	}
}

// An empty or identity-less side cannot merge into a nameless shard.
func TestMergeShardRejectsEmptyAndIdentitylessSides(t *testing.T) {
	base, bot, _, _ := mergeFixture(t)
	// Against a changed side, an emptied side is refused as conflicts (every
	// changed key disagrees); against an unchanged side it would merge into a
	// nameless shard, which the canonicaliser refuses as an error.
	for _, bad := range [][]byte{nil, []byte(``), []byte(`{}`), []byte(`{"title":"x"}`)} {
		if merged, conflicts, err := MergeShard(ShardTask, base, bot, bad); err == nil && len(conflicts) == 0 {
			t.Errorf("MergeShard(bot, %q) must refuse, got:\n%s", bad, merged)
		}
		if merged, _, err := MergeShard(ShardTask, base, base, bad); err == nil {
			t.Errorf("MergeShard(base, %q) must fail, got:\n%s", bad, merged)
		}
	}
	if _, _, err := MergeShard(ShardEpic, nil, []byte(`{"id":""}`), []byte(`{"id":""}`)); err == nil {
		t.Error("an epic merge naming no id must fail")
	}
}

// The remedy for a field conflict is to take the other side's value: a local
// tip that did so settles the pick's dispute in ours' favour; a tip that still
// holds the pick's value (or a third one) leaves it standing.
func TestSettleFromTip(t *testing.T) {
	ours := []byte(`{"id":"t-1","title":"Alpha","value":3}`)
	theirs := []byte(`{"id":"t-1","title":"Beta","value":3}`)
	settled, ok, err := SettleFromTip(ours, theirs, []byte(`{"id":"t-1","title":"Alpha","value":5}`), []string{"title"})
	if err != nil || !ok {
		t.Fatalf("a tip agreeing with ours must settle: ok=%v err=%v", ok, err)
	}
	if !bytes.Contains(settled, []byte(`"title":"Alpha"`)) || !bytes.Contains(settled, []byte(`"value":3`)) {
		t.Fatalf("settled theirs = %s; want ours' title and theirs' other fields", settled)
	}
	if _, ok, _ := SettleFromTip(ours, theirs, theirs, []string{"title"}); ok {
		t.Fatal("a tip still holding the pick's value must not settle")
	}
	if _, ok, _ := SettleFromTip(ours, theirs, []byte(`{"id":"t-1","title":"Gamma"}`), []string{"title"}); ok {
		t.Fatal("a tip holding a third value must not settle")
	}
}

// claimShards is one task as three writers left it: base, then each side's
// own word about the claim (nil: that side holds none), each stamped in its
// own second.
func claimShards(t *testing.T, base, ours, theirs *Claim) (b, o, th []byte) {
	t.Helper()
	t0 := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	shard := func(c *Claim, after time.Duration) []byte {
		tk := &Task{ID: "t-clm1", Title: "claimed", Lane: "in-progress", Priority: 10,
			Created: t0, Updated: t0.Add(after), Claim: c}
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	return shard(base, 0), shard(ours, time.Minute), shard(theirs, 2*time.Minute)
}

// Two claims that meet in a merge never conflict — a claim conflict has no
// remedy, since neither machine can write the other's claim — and the answer
// is the same whichever side is "ours".
func TestMergeShardSettlesTwoClaims(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 16, h, 0, 0, 0, time.UTC) }
	x9, x11 := &Claim{By: "X", Until: at(9)}, &Claim{By: "X", Until: at(11)}
	y10, y9 := &Claim{By: "Y", Until: at(10)}, &Claim{By: "Y", Until: at(9)}
	stale := &Claim{By: "Z", Until: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	for name, tc := range map[string]struct {
		base, a, b, want *Claim
	}{
		"two names: the claim taken first":        {nil, x9, y10, x9},
		"two names over a lapsed one":             {stale, y10, x9, x9},
		"two names, one instant: the lesser name": {nil, x9, y9, x9},
		"one name twice: the later deadline":      {x9, x11, &Claim{By: "X", Until: at(10)}, x11},
		"a release meets a claim: the claim":      {x9, nil, y10, y10},
		"a release meets a renewal: the claim":    {x9, nil, x11, x11},
	} {
		t.Run(name, func(t *testing.T) {
			base, a, b := claimShards(t, tc.base, tc.a, tc.b)
			for dir, sides := range map[string][2][]byte{"a is ours": {a, b}, "b is ours": {b, a}} {
				merged, conflicts, err := MergeShard(ShardTask, base, sides[0], sides[1])
				if err != nil || len(conflicts) > 0 {
					t.Fatalf("%s: err=%v conflicts=%v", dir, err, conflicts)
				}
				got := mustTask(t, merged).Claim
				if got == nil || got.By != tc.want.By || !got.Until.Equal(tc.want.Until) {
					t.Errorf("%s: merged claim = %+v, want %+v", dir, got, tc.want)
				}
			}
		})
	}
}

// The claim is one value: a merge never pairs one side's holder with the
// other side's deadline.
func TestMergeShardNeverSplitsAClaim(t *testing.T) {
	x := &Claim{By: "X", Until: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}
	y := &Claim{By: "Y", Until: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
	base, ours, theirs := claimShards(t, nil, x, y)
	merged, _, err := MergeShard(ShardTask, base, ours, theirs)
	if err != nil {
		t.Fatal(err)
	}
	got := mustTask(t, merged).Claim
	if got == nil || (*got != *x && *got != *y) {
		t.Errorf("merged claim = %+v, want all of one side's", got)
	}
}

// A `claim` that is not a claim (a hand edit) is a conflict like any other
// field: there is no rule that could pick between it and a real one.
func TestMergeShardConflictsOnAMalformedClaim(t *testing.T) {
	x := &Claim{By: "X", Until: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}
	y := &Claim{By: "Y", Until: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
	base, ours, theirs := claimShards(t, nil, x, y)
	for name, bad := range map[string]string{
		"a string":    `"claim": "Y"`,
		"no deadline": `"claim": {"by": "Y"}`,
		"no holder":   `"claim": {"by": "", "until": "2026-12-16T10:00:00Z"}`,
	} {
		t.Run(name, func(t *testing.T) {
			obj, err := rawObject(theirs)
			if err != nil {
				t.Fatal(err)
			}
			var patch map[string]json.RawMessage
			if err := json.Unmarshal([]byte("{"+bad+"}"), &patch); err != nil {
				t.Fatal(err)
			}
			obj["claim"] = patch["claim"]
			edited, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			for dir, sides := range map[string][2][]byte{"ours": {edited, ours}, "theirs": {ours, edited}} {
				_, conflicts, err := MergeShard(ShardTask, base, sides[0], sides[1])
				if err != nil || !slices.Equal(conflicts, []string{"claim"}) {
					t.Errorf("malformed on %s: err=%v conflicts=%v, want a claim conflict", dir, err, conflicts)
				}
			}
		})
	}
}

// The scene the field was shaped for: the holder claims again on one machine
// while a CI job closes the task on another. Closing does not rewrite the
// claim, so the two meet in no field — the task is done and the shard still
// carries the renewed claim.
func TestMergeShardReclaimAndCloseDoNotMeet(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	shard := func(mut func(*Task)) []byte {
		tk := &Task{ID: "t-clm1", Title: "claimed", Lane: "in-progress", Priority: 10,
			Created: t0, Updated: t0, Claim: &Claim{By: "X", Until: t0.Add(ClaimTTL)}}
		mut(tk)
		data, err := MarshalTask(tk)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	base := shard(func(*Task) {})
	closedAt, again := t0.Add(time.Hour), t0.Add(2*time.Hour)
	closed := shard(func(tk *Task) { tk.Lane, tk.Closed, tk.Updated = "done", &closedAt, closedAt })
	reclaimed := shard(func(tk *Task) { tk.Claim.Until, tk.Updated = again.Add(ClaimTTL), again })
	for dir, sides := range map[string][2][]byte{"ours=close": {closed, reclaimed}, "ours=claim": {reclaimed, closed}} {
		merged, conflicts, err := MergeShard(ShardTask, base, sides[0], sides[1])
		if err != nil || len(conflicts) > 0 {
			t.Fatalf("%s: err=%v conflicts=%v", dir, err, conflicts)
		}
		got := mustTask(t, merged)
		if got.Lane != "done" || got.Claim == nil || !got.Claim.Until.Equal(again.Add(ClaimTTL)) {
			t.Errorf("%s: lane=%s claim=%+v, want done with the renewed claim", dir, got.Lane, got.Claim)
		}
	}
}

// MergedClaim is what tells a sync its claim (or release) lost: silent when
// the local side did not touch the claim or kept its own holder, and naming
// the kept and the lost claim otherwise.
func TestMergedClaimReportsOnlyALocalLoss(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 16, h, 0, 0, 0, time.UTC) }
	x9, x11, y10 := &Claim{By: "X", Until: at(9)}, &Claim{By: "X", Until: at(11)}, &Claim{By: "Y", Until: at(10)}
	for name, tc := range map[string]struct {
		base, upstream, local *Claim
		kept                  string // "" when nothing is reported
		lost                  *Claim
	}{
		"local claim came second":          {nil, x9, y10, "X", y10},
		"local claim came first":           {nil, y10, x9, "", nil},
		"local renewal, upstream renewal":  {x9, x11, &Claim{By: "X", Until: at(10)}, "", nil},
		"local release met a claim":        {x9, y10, nil, "Y", nil},
		"local did not touch the claim":    {x9, y10, x9, "", nil},
		"local claim, upstream untouched":  {nil, nil, y10, "", nil},
		"local release, upstream the same": {x9, nil, nil, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			base, upstream, local := claimShards(t, tc.base, tc.upstream, tc.local)
			merged, conflicts, err := MergeShard(ShardTask, base, upstream, local)
			if err != nil || len(conflicts) > 0 {
				t.Fatalf("err=%v conflicts=%v", err, conflicts)
			}
			got := MergedClaim(base, local, merged)
			if tc.kept == "" {
				if got != nil {
					t.Fatalf("reported %+v, want nothing", got)
				}
				return
			}
			if got == nil || got.Kept.By != tc.kept {
				t.Fatalf("reported %+v, want %s's claim kept", got, tc.kept)
			}
			if (got.Lost == nil) != (tc.lost == nil) || (got.Lost != nil && *got.Lost != *tc.lost) {
				t.Errorf("lost = %+v, want %+v", got.Lost, tc.lost)
			}
		})
	}
	if got := MergedClaim([]byte("not json"), []byte("{}"), []byte("{}")); got != nil {
		t.Errorf("an unparsable shard reported %+v", got)
	}
}
