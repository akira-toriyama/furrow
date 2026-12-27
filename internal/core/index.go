package core

// Index operations. All pure: they mutate or query an in-memory *Index and never
// touch the filesystem. The store loads/saves; these shape what is in memory.

import (
	"cmp"
	"slices"
	"sort"
	"strings"
)

// Find returns a pointer to the task with the given id and its slice position,
// or (nil, -1). The pointer is into idx.Tasks, so mutating it mutates the index
// (callers re-Save afterward). Where two tasks hold the id, it is the one read
// from the shard named for it, else the later (Shards.Misfiled).
func (idx *Index) Find(id string) (*Task, int) {
	at := -1
	for i := len(idx.Tasks) - 1; i >= 0; i-- {
		if idx.Tasks[i].ID != id {
			continue
		}
		if named := !TaskShards.Misfiled(&idx.Tasks[i]); at < 0 || named {
			if at = i; named {
				break
			}
		}
	}
	if at < 0 {
		return nil, -1
	}
	return &idx.Tasks[at], at
}

// ResolveID is the id of the task ref names: ref itself when a task holds it
// as written, else the one task whose id is ref in another letter case — an
// id is the same id in any letter case (CheckSave refuses a second spelling
// of one, which a case-folding disk files as one shard), so `show T-ABC`
// reads t-abc, as an epic's id typed in upper case names that epic (t-ywmf).
// ref comes back as written when no task holds it, or when two spellings of
// it are held (a hand edit lint reports as duplicate-id), so that a miss
// names what was typed.
//
// A command resolves what it was given here, once, before the id keys
// anything — a body, a dep edge, an envelope — so the board only ever holds
// the id as the task does.
func (idx *Index) ResolveID(ref string) string {
	if _, i := idx.Find(ref); i >= 0 {
		return ref
	}
	found := ""
	for i := range idx.Tasks {
		if id := idx.Tasks[i].ID; strings.EqualFold(id, ref) {
			if found != "" && found != id {
				return ref
			}
			found = id
		}
	}
	if found == "" {
		return ref
	}
	return found
}

// ResolveIDs is ResolveID over each of refs, in a new slice (nil for nil).
func (idx *Index) ResolveIDs(refs []string) []string {
	if refs == nil {
		return nil
	}
	out := make([]string, len(refs))
	for i, ref := range refs {
		out[i] = idx.ResolveID(ref)
	}
	return out
}

// Has reports whether an id is present.
func (idx *Index) Has(id string) bool {
	_, i := idx.Find(id)
	return i >= 0
}

// TasksByID maps each id to its task. The pointers are into idx.Tasks, so the
// map is valid only until the slice is next grown or reordered; on a duplicate
// id it holds the task Find hands out (Shards.Misfiled).
func (idx *Index) TasksByID() map[string]*Task {
	byID := make(map[string]*Task, len(idx.Tasks))
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if held, ok := byID[t.ID]; !ok || !TaskShards.Misfiled(t) || TaskShards.Misfiled(held) {
			byID[t.ID] = t
		}
	}
	return byID
}

// Add appends a task. The caller is responsible for a unique id (NextID only
// draws one; the app's mint checks it against the board and archive/); Add
// does not check.
func (idx *Index) Add(t Task) {
	idx.Tasks = append(idx.Tasks, t)
}

// Remove deletes the task with id, returning whether it was present.
func (idx *Index) Remove(id string) bool {
	_, i := idx.Find(id)
	if i < 0 {
		return false
	}
	idx.Tasks = append(idx.Tasks[:i], idx.Tasks[i+1:]...)
	return true
}

// MarkSeen records that this index and the store agree on the shard at stem:
// Load calls it with the bytes it read, Save with the bytes it wrote. stem is
// the shard's filename stem, which is its id except for a misnamed hand-edit
// (Save repairs that by writing the id's own path and forgetting the stem).
func (idx *Index) MarkSeen(stem string, data []byte) {
	if idx.seen == nil {
		idx.seen = map[string][]byte{}
	}
	idx.seen[stem] = data
}

// Seen returns the bytes this index last agreed with the store on for stem,
// and whether it has met that stem at all. A stem never met is one Save must
// not delete and a task never met is one Save must write.
func (idx *Index) Seen(stem string) ([]byte, bool) {
	data, ok := idx.seen[stem]
	return data, ok
}

// Forget drops stem from the seen set once its shard is gone.
func (idx *Index) Forget(stem string) {
	delete(idx.seen, stem)
}

// SeenStems returns every stem this index has met, sorted — the whole of what a
// Save may delete.
func (idx *Index) SeenStems() []string {
	stems := make([]string, 0, len(idx.seen))
	for stem := range idx.seen {
		stems = append(stems, stem)
	}
	sort.Strings(stems)
	return stems
}

// NextPriority returns the priority that places a task after every other task
// of a lane: the largest there + step, or `base` when the lane is empty (or
// holds only negative ones). id is the task being placed, left out of the count
// when it is already in the lane; "" for one the index does not hold yet.
//
// It moves no other task until the sum would pass PriorityMax. Then it respaces
// the lane and returns the other tasks' moves, which the caller applies in the
// same write, as it does PlanRelativePriority's.
func (idx *Index) NextPriority(lane, id string, base, step int) (int, []PriorityChange) {
	last := -1
	for i := range idx.Tasks {
		if t := &idx.Tasks[i]; t.Lane == lane && t.ID != id && t.Priority > last {
			last = t.Priority
		}
	}
	switch {
	case last < 0:
		return base, nil
	case PriorityMax-last >= step:
		return last + step, nil
	}
	order := idx.laneSlots(lane, id)
	return respace(order, len(order), base, step)
}

// PriorityPeers returns the ids of the OTHER tasks in lane that hold priority
// (sorted), the tie `lint` reports as priority-duplicate: a lane change or an
// explicit priority that lands on one has made the lane's order undefined.
func (idx *Index) PriorityPeers(lane string, priority int, except string) []string {
	var peers []string
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Lane == lane && t.Priority == priority && t.ID != except {
			peers = append(peers, t.ID)
		}
	}
	sort.Strings(peers)
	return peers
}

// PriorityChange records one neighbor's priority move inside a respace plan —
// the machine-readable receipt for "inserting here had to renumber the lane".
type PriorityChange struct {
	ID   string `json:"id"`
	From int    `json:"from_priority"`
	To   int    `json:"to_priority"`
}

// PlanRelativePriority computes the priority that places task id immediately
// before (or after) task ref in ref's lane — the lane's display order is
// (priority, then id), the same tie-break the marshaller sorts by. Both tasks
// must exist and share a lane (relative position across lanes is meaningless);
// planning against a ref in another lane is a validation error, and id == ref
// is too.
//
// When a priority inside PriorityMin..PriorityMax fits there — an integer
// strictly between the two neighbors, or a step past the lane's first or last
// task — the plan is just that number and no other task moves. When none does
// (adjacent or duplicate priorities, or an end of the lane at or past an end of
// the range), the plan respaces the WHOLE lane (see respace). The returned
// changes list the OTHER tasks' moves (id's own target is the first return);
// the caller applies target + changes in one write, all-or-nothing, so the
// renumber can never half-land.
func (idx *Index) PlanRelativePriority(id, ref string, before bool, base, step int) (int, []PriorityChange, error) {
	if id == ref {
		return 0, nil, Validationf(id, "--before/--after must name a different task")
	}
	t, i := idx.Find(id)
	if i < 0 {
		return 0, nil, NotFound(id)
	}
	rt, ri := idx.Find(ref)
	if ri < 0 {
		return 0, nil, NotFound(ref)
	}
	if rt.Lane != t.Lane {
		return 0, nil, Validationf(id, "relative target %s is in lane %q, not %s's lane %q — relative order only exists within one lane", ref, rt.Lane, id, t.Lane)
	}

	lane := idx.laneSlots(t.Lane, id)
	ins := slices.IndexFunc(lane, func(s laneSlot) bool { return s.id == ref })
	if !before {
		ins++
	}

	// Cheap path: a free number between the two neighbors. A side with no
	// neighbor is bounded by the range, and so is one whose neighbor lies
	// outside it: the difference of two bounded numbers cannot overflow.
	lo, hi := PriorityMin-1, PriorityMax+1
	if ins > 0 {
		lo = max(lo, lane[ins-1].pri)
	}
	if ins < len(lane) {
		hi = min(hi, lane[ins].pri)
	}
	switch {
	case ins == 0: // ref is the lane's first task
		if hi-PriorityMin >= step {
			return hi - step, nil, nil
		}
	case ins == len(lane): // ref is the lane's last task
		if PriorityMax-lo >= step {
			return lo + step, nil, nil
		}
	default:
		if gap := hi - lo; gap >= 2 {
			return lo + gap/2, nil, nil
		}
	}
	target, changes := respace(lane, ins, base, step)
	return target, changes, nil
}

// laneSlot is one task's place in its lane's order.
type laneSlot struct {
	id  string
	pri int
}

// laneSlots is the lane's display order, (priority, then id), without task
// except: that one is being placed, so its old position must not count.
func (idx *Index) laneSlots(lane, except string) []laneSlot {
	var slots []laneSlot
	for i := range idx.Tasks {
		if t := &idx.Tasks[i]; t.Lane == lane && t.ID != except {
			slots = append(slots, laneSlot{t.ID, t.Priority})
		}
	}
	slices.SortFunc(slots, func(a, b laneSlot) int {
		return cmp.Or(cmp.Compare(a.pri, b.pri), strings.Compare(a.id, b.id))
	})
	return slots
}

// respace renumbers a whole lane to base, base+step, … with one more task put
// in at ins, so that one respace restores the sparse spacing for every later
// insert. It returns that task's priority and the moves of the tasks whose
// number changes. A lane too long for those numbers to stay inside the range
// is spread evenly over all of it instead.
func respace(lane []laneSlot, ins, base, step int) (int, []PriorityChange) {
	if n := len(lane) + 1; (PriorityMax-base)/step < n-1 {
		base, step = PriorityMin, (PriorityMax-PriorityMin)/n
	}
	var changes []PriorityChange
	for j, s := range lane {
		at := j
		if j >= ins {
			at++
		}
		if to := base + at*step; s.pri != to {
			changes = append(changes, PriorityChange{ID: s.id, From: s.pri, To: to})
		}
	}
	return base + ins*step, changes
}

// Actionable reports the DEPENDENCY half of readiness: the task is not in a
// terminal/parked lane and every dependency it names is itself done. The
// terminal lane set and the set of done ids are supplied by the caller (lane
// semantics live in config, not core).
//
// It is NOT the full `furrow next` test. next-eligibility also requires a NEXT
// lane, which lives in app because the lane vocabulary is config. A task can be
// Actionable here and still, correctly, never appear in `next`.
func (idx *Index) Actionable(t *Task, terminal map[string]bool, doneIDs map[string]bool) bool {
	return !terminal[t.Lane] && DepsDone(t, doneIDs)
}

// DepsDone reports whether every dep t names is in doneIDs, the tasks in the
// done lane; a task with no dep has them all. An unknown dep is not done: lint
// reports it on its own, and `next` never hands out a task that names one.
// Actionable and revisit's dep-done both ask here, and FindReadyBlocked lists
// the deps that make it false, so a task revisit calls free is one a write may
// put in a [next].lanes lane.
func DepsDone(t *Task, doneIDs map[string]bool) bool {
	return !slices.ContainsFunc(t.Deps, func(dep string) bool { return !doneIDs[dep] })
}

// Dependents returns the tasks that depend on id — those naming id in their
// Deps — in index (canonical) order. It is the reverse of the Deps edge: id
// "blocks" each returned task. It is what `show`'s blocks reads. An unknown id simply has no dependents (never panics).
func (idx *Index) Dependents(id string) []Task {
	var out []Task
	for i := range idx.Tasks {
		for _, dep := range idx.Tasks[i].Deps {
			if dep == id {
				out = append(out, idx.Tasks[i])
				break
			}
		}
	}
	return out
}

// DependsOn reports whether task `a` reaches task `b` by following dependency
// edges transitively (a depends on b, directly or indirectly). It underpins
// acyclic dep edits: adding a->b is safe only when b does not already depend on
// a. Unknown ids contribute no out-edges; a visited set keeps the walk finite
// even if the index already contains a cycle.
func (idx *Index) DependsOn(a, b string) bool {
	visited := map[string]bool{}
	var stack []string
	if t, i := idx.Find(a); i >= 0 {
		stack = append(stack, t.Deps...)
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == b {
			return true
		}
		if visited[cur] {
			continue
		}
		visited[cur] = true
		if t, i := idx.Find(cur); i >= 0 {
			stack = append(stack, t.Deps...)
		}
	}
	return false
}
