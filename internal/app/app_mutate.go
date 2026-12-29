// The single-task mutation skeleton (mutate → mutateInPost) and the mutators
// built on it. Every task write that edits ONE task goes through the skeleton:
// find, guard both sides, snapshot, edit, stamp when the shard moved, save.

package app

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// moveOne moves one task and returns the series report a close produces when
// the task carries a repeat rule (nil for every other move) — `apply`'s
// per-directive close.
func (a *App) moveOne(id, lane string) (*core.Task, *RepeatReport, error) {
	if err := a.laneWritable(id, lane); err != nil {
		return nil, nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	var rep *RepeatReport
	var succ *pendingOccurrence
	now := a.Clock.Now()
	saved, err := a.mutateInPostAt(idx, id, now, func(t *core.Task) error {
		r, s, rerr := a.planRepeat(idx, t, t.Lane, lane, now, nil)
		if rerr != nil {
			return rerr
		}
		if r != nil {
			consumeRepeat(t)
		}
		rep, succ = r, s
		a.applyLane(idx, t, lane, now)
		return nil
	}, func(ix *core.Index) (map[string]string, error) {
		return a.stageOccurrences(ix, []*pendingOccurrence{succ}), nil
	})
	if err != nil {
		return nil, nil, err
	}
	return saved, rep, nil
}

// applyLane sets t.Lane to lane and keeps Closed consistent: it stamps Closed
// on entering the done lane (when unset — also backfilling a zombie), clears it
// on leaving done, and leaves it alone for other terminal lanes (parked ≠
// closed). Shared by Move and Set so the two can never diverge on the rule.
//
// Priority travels with the task across lanes (a task parked and brought back
// keeps its place), but priority is only meaningful WITHIN a lane and each
// lane respaces on its own, so the value a task carries may already be held
// in the destination (the real board's t-8jpv/t-rgky: a backlog respace handed
// out 280 while a ready task held 280, and `set --lane backlog` later put both at
// 280). A task landing on a tie is placed at the destination's tail instead,
// and the relocation is queued as a write note (noteWrite) — never a silent
// undefined order. Closing is the one move that says nothing: every close
// lands in the done lane, most on a number an earlier close left there, nobody
// positions a finished task, and a note on nearly every `done` reads as
// something to act on.
func (a *App) applyLane(idx *core.Index, t *core.Task, lane string, now time.Time) {
	was := t.Lane
	a.enterLane(t, lane, now)
	if was != lane && len(idx.PriorityPeers(lane, t.Priority, t.ID)) > 0 {
		from := t.Priority
		t.Priority = a.tailPriority(idx, lane, t.ID)
		if lane == a.Cfg.DoneLane {
			return
		}
		a.noteWrite(idx, "priority %d was already taken in lane %q — %s placed at the lane's tail (%d); `furrow set %s --before <ref>` positions it", from, lane, t.ID, t.Priority, t.ID)
	}
}

// tailPriority is the priority that places a task after every other task of
// lane: the one for an add, for a lane change that lands on a tie, and for a
// generated occurrence. id is the task when idx already holds it in the lane,
// "" otherwise. Where the lane has no number left past its last task, the rest
// of the lane is respaced in idx and a note says so: `renumbered` reports only
// what a `--before` or `--after` moved.
func (a *App) tailPriority(idx *core.Index, lane, id string) int {
	p, changes := idx.NextPriority(lane, id, a.Cfg.PriorityDefault, a.Cfg.PriorityStep)
	if len(changes) > 0 {
		applyRespace(idx, changes)
		a.noteWrite(idx, "lane %q had no priority left after its last task (the range is %d..%d) — respaced %d other task(s) in it, in the same order", lane, core.PriorityMin, core.PriorityMax, len(changes))
	}
	return p
}

// applyRespace writes a respace's moves into idx. The moved tasks keep their
// `updated`: a respace is bookkeeping, not progress.
func applyRespace(idx *core.Index, changes []core.PriorityChange) {
	for _, c := range changes {
		t, _ := idx.Find(c.ID)
		t.Priority = c.To
	}
}

// checkRanges refuses a priority, a value or an effort outside the range a
// shard is written in; nil is one the write does not name. A priority past it
// would wrap in the arithmetic of a later placement, and an estimate past it
// used to be stored as another number. noEstimate is how the calling command
// spells "no estimate", for the reader who typed 0 to mean that.
func checkRanges(id string, priority, value, effort *int, noEstimate string) error {
	if priority != nil && (*priority < core.PriorityMin || *priority > core.PriorityMax) {
		return core.Validationf(id, "priority %d is outside %d..%d", *priority, core.PriorityMin, core.PriorityMax)
	}
	for _, e := range []struct {
		name  string
		asked *int
	}{{"value", value}, {"effort", effort}} {
		if e.asked != nil && (*e.asked < core.EstimateMin || *e.asked > core.EstimateMax) {
			return core.Validationf(id, "%s %d is outside %d..%d; %s", e.name, *e.asked, core.EstimateMin, core.EstimateMax, fmt.Sprintf(noEstimate, e.name))
		}
	}
	return nil
}

// enterLane is applyLane without the priority: the lane and the closed stamp
// alone, for a write that positions the task itself (`set --lane` beside -p,
// --before or --after), where a tail placement would be overwritten and its
// note would describe a position the task never took.
func (a *App) enterLane(t *core.Task, lane string, now time.Time) {
	was := t.Lane
	t.Lane = lane
	switch {
	case lane == a.Cfg.DoneLane && t.Closed == nil:
		// The caller's instant, the same one the write's `updated` carries:
		// a close read the clock here and again for the stamp, so closed and
		// updated could differ by seconds on one write.
		closed := now
		t.Closed = &closed
	case lane != a.Cfg.DoneLane && lane != was: // `was` may be the done lane before a rename
		t.Closed = nil
	}
}

// noteSharedPriority queues the disclosure for an EXPLICIT priority that landed
// on a tie (add -p, set -p): the value is never rounded —
// an explicit arg is honoured as given — but the undefined order it created
// must not be silent until the next `lint`.
func (a *App) noteSharedPriority(idx *core.Index, t *core.Task) {
	if peers := idx.PriorityPeers(t.Lane, t.Priority, t.ID); len(peers) > 0 {
		a.noteWrite(idx, "priority %d in lane %q is now shared with %s, so their order is undefined — `furrow set %s --before <ref>` (or --after) places them", t.Priority, t.Lane, strings.Join(peers, ", "), t.ID)
	}
}

// CheckLane validates a lane name against the configured vocabulary — the
// exit-2 candidates error move/add raise, exposed for a caller that must vet
// the lane BEFORE other work (the CLI's selection preview: previewing a write
// against a lane the apply would refuse would be a lie).
func (a *App) CheckLane(lane string) error {
	return a.laneWritable("", lane)
}

// retitleHeading rewrites body's leading ATX H1 heading to `# <title>`, returning
// the new body and whether it changed. core.TitleLine says which line the
// heading is; only its text is replaced, and everything after is preserved
// byte-for-byte. An empty (or whitespace-only) body is seeded `# <title>`,
// matching add. Any other body with no title line is returned unchanged: the
// title then lives only in the shard, with nothing to keep in sync. Operates on
// LF-delimited markdown (furrow's on-disk form).
func retitleHeading(body, title string) (string, bool) {
	want := "# " + title
	if strings.TrimSpace(body) == "" {
		return want + "\n", true
	}
	i, ln := core.TitleLine(body)
	if i < 0 || ln == want {
		return body, false
	}
	lines := strings.Split(body, "\n")
	lines[i] = want
	return strings.Join(lines, "\n"), true
}

// labelDelta returns cur with every entry in remove dropped and every entry in
// add unioned on (idempotent — an add already present, or a remove already
// absent, is a no-op). Survivors keep their order, then the adds; the marshaller
// sorts+dedupes on write, so in-memory order is immaterial. Every list flag
// of `set` and `epic set` goes through it.
func labelDelta(cur, add, remove []string) []string {
	rm := make(map[string]bool, len(remove))
	for _, l := range remove {
		rm[l] = true
	}
	next := make([]string, 0, len(cur)+len(add))
	for _, l := range cur {
		if !rm[l] {
			next = append(next, l)
		}
	}
	for _, l := range add {
		if !slices.Contains(next, l) {
			next = append(next, l)
		}
	}
	return next
}

// namedLabels is the labels of cur that --rm-label names. The flag reads its
// value without the space around it, so a label stored with some (a batch
// line's, an older furrow's `--add-label 'a, b'`) is compared without it too:
// no command could take it off otherwise.
func namedLabels(cur, remove []string) []string {
	var named []string
	for _, l := range cur {
		if slices.ContainsFunc(remove, func(r string) bool { return strings.TrimSpace(r) == strings.TrimSpace(l) }) {
			named = append(named, l)
		}
	}
	return named
}

// mutate loads, finds, applies fn, stamps Updated when fn actually changed
// something, and saves — the common shape of every single-task edit. Returns the
// updated task.
func (a *App) mutate(id string, fn func(*core.Task)) (*core.Task, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	return a.mutateIn(idx, idx.ResolveID(id), fn)
}

// mutateIn is mutate minus the load: it applies fn to a task in an index the
// caller ALREADY holds, then stamps and saves on the same terms.
//
// It exists because a verb that must VALIDATE against the task before editing it
// (a checklist index in range, a repo arg resolved against the board's repo
// universe) used to check
// against one snapshot and then call mutate, which loaded a SECOND one. Two
// loads, two snapshots, and at the time no lock between them (the board lock,
// boardlock.go, now makes writers take turns) — so `check`/`check --rm` wrote
// `t.Checklist[item]` and sliced `t.Checklist[:item]` against a list that a
// concurrent writer may have shortened in between, which is an out-of-range
// panic rather than an error. Validating and applying against one snapshot is
// what closes that, and halving the read is the free part.
func (a *App) mutateIn(idx *core.Index, id string, fn func(*core.Task)) (*core.Task, error) {
	return a.mutateInErr(idx, id, func(t *core.Task) error { fn(t); return nil })
}

// mutateInErr is mutateIn for an edit that can REFUSE. The distinction matters
// for the one edit that reads the store while mutating — a close that has to
// mint the next occurrence of a repeating task — since its failure must leave
// the index untouched, and a func() with no error could only panic or lie.
func (a *App) mutateInErr(idx *core.Index, id string, fn func(*core.Task) error) (*core.Task, error) {
	return a.mutateInPost(idx, id, fn, nil)
}

// mutateInPost is mutateInErr with a hook that runs after the edit is stamped
// and BEFORE the write. It exists for the one edit that must also ADD a task —
// a close that mints the next occurrence — because core.Index holds tasks by
// value: appending can move the backing array, so the insert has to happen once
// every *core.Task pointer this function holds is done being used.
//
// post writes nothing. It returns the bodies the edit lands with (the
// occurrence's prose, a heading a rename moved), and the skeleton writes them
// and the index as one write (saveProseAndIndex).
func (a *App) mutateInPost(idx *core.Index, id string, fn func(*core.Task) error, post func(*core.Index) (map[string]string, error)) (*core.Task, error) {
	return a.mutateInPostAt(idx, id, a.Clock.Now(), fn, post)
}

// mutateInPostAt is mutateInPost with the write's instant chosen by the
// caller — so an edit that stamps another clock field inside fn (a close's
// `closed`) and the `updated` stamp here carry ONE instant.
func (a *App) mutateInPostAt(idx *core.Index, id string, now time.Time, fn func(*core.Task) error, post func(*core.Index) (map[string]string, error)) (*core.Task, error) {
	t, i := idx.Find(id)
	if i < 0 {
		return nil, a.notFoundTask(id)
	}
	before, err := core.MarshalTask(t)
	if err != nil {
		return nil, err
	}
	if err := fn(t); err != nil {
		return nil, err
	}
	if err := a.stampIfChangedAt(t, before, now); err != nil {
		return nil, err
	}
	var prose map[string]string
	if post != nil {
		if prose, err = post(idx); err != nil {
			return nil, err
		}
	}
	if err := a.saveProseAndIndex(idx, prose); err != nil {
		return nil, err
	}
	saved, _ := idx.Find(id)
	return saved, nil
}

// stampIfChanged advances t.Updated only when the edit actually changed what
// gets PERSISTED. before is the shard bytes as they stood before the edit — the
// very bytes Store.Save would have written — so the question asked is exactly
// "will this task's shard differ?", canonicalization included: adding a label
// the task already carries, re-setting a value to its current score, moving to
// the lane it is already in, or renaming to the same title all compare equal,
// and any unknown key the passthrough carries is compared along with the rest.
//
// Why the STAMP and not the Save: Store.Save already writes only the shards
// whose bytes changed, so a no-op mutation churned git for exactly one reason —
// the unconditional Updated stamp made the bytes differ. Skip the stamp and the
// Save becomes a genuine no-op by itself, which is why every caller keeps
// calling it unconditionally: a path that also moved a NEIGHBOR (a relative
// placement's respace) must still persist that even when the target itself did not move.
//
// This is what the idempotence the list-editing write paths already promise in
// prose ("re-runs don't churn the diff") actually costs.
// Updated is the clock `is:stale`, revisit's stale signal, lint's reconcile-gap
// and `-q updated:` all read, so an agent's idempotent retry must not reset it —
// and on a shared board each retry was one more commit for everyone to sync.
//
// The paths that write PROSE (note, done --note, a body replacement) stamp
// inside fn, deliberately: the body is the task's content but lives outside
// the shard, so its bytes can never show up in this comparison. A note always
// writes; a replacement equal to the stored body writes nothing and so stamps
// nothing.
func (a *App) stampIfChanged(t *core.Task, before []byte) error {
	return a.stampIfChangedAt(t, before, a.Clock.Now())
}

// stampIfChangedAt is stampIfChanged with the instant chosen by the caller.
func (a *App) stampIfChangedAt(t *core.Task, before []byte, now time.Time) error {
	changed, err := shardChanged(t, before)
	if err != nil {
		return err
	}
	if changed {
		t.Updated = now
	}
	return nil
}

// Unchanged reports whether this process's write left t, one of the tasks it
// returned, as it found it: shard and body. False for a task the board did not
// have before.
func (a *App) Unchanged(t *core.Task) bool {
	if a.preWrite == nil || a.bodiesTouched[t.ID] {
		return false
	}
	was, i := a.preWrite.Find(t.ID)
	if i < 0 {
		return false
	}
	same, err := sameShard(*was, *t)
	return err == nil && same
}

// Before is the task id as the board held it when this process first read it
// (load's preWrite): the `before` of what a write reports, asked after the
// write, so reporting one costs no second read of the board. nil for a task
// the board did not have then, and for a process that has read no board.
func (a *App) Before(id string) *core.Task {
	if a.preWrite == nil {
		return nil
	}
	was, i := a.preWrite.Find(id)
	if i < 0 {
		return nil
	}
	t := core.CloneTask(*was)
	return &t
}

// shardChanged is the comparison itself, for the batch paths: they stamp every
// task they touched with ONE instant, so they decide the stamp themselves rather
// than letting each task read the clock a second apart.
func shardChanged(t *core.Task, before []byte) (bool, error) {
	after, err := core.MarshalTask(t)
	if err != nil {
		return false, err
	}
	return !bytes.Equal(before, after), nil
}

// stampEpicIfChanged is stampIfChanged's epic twin, over an epic's shard bytes.
func (a *App) stampEpicIfChanged(e *core.Epic, before []byte) error {
	after, err := core.MarshalEpic(e)
	if err != nil {
		return err
	}
	if bytes.Equal(before, after) {
		return nil
	}
	e.Updated = a.Clock.Now()
	return nil
}
