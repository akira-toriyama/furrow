package app

import (
	"fmt"
	"slices"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// AddSpec is one task to bulk-create via AddMany. Like Add, a nil Priority
// means "append in lane". Body follows Add's policy exactly — taken verbatim
// when set, a "# <title>" heading seeded when empty.
type AddSpec struct {
	Title string
	AddOpts
	// ID is a pre-minted id (AddBatch's, drawn through uniqueIDExcluding so the
	// batch can reference itself before the write); "" lets addMany mint one.
	// Internal: no front-end may choose an id.
	ID string
	// Line is the spec's 1-based physical line in its source input, blank
	// lines counted (for --batch, the coordinate its own parse errors print),
	// or 0 when the caller tracks no line; specAt then falls back to the
	// position.
	Line int
	// assigneeRepo is the assignee repo the task is created with: the spec's
	// own AssigneeRepo resolved, else what placeAdd derived (the scope repo,
	// when the spec's repos leave it out). Set by validation.
	assigneeRepo string
	// meta is the task's meta: the spec's Meta flags read into values of the
	// board's types, with its MetaValues over them. Set by validation.
	meta core.MetaValues
}

// AddMany creates several tasks in ONE write: every body, then the index.
// (Where nothing undoes a write that stops part-way — an unguarded store — an
// interrupted import leaves orphan body files, which `furrow lint` reports.)
// All lanes are validated up front so a bad spec fails before anything is
// written.
// source names the input a failing spec's error points into, as "--batch"
// names AddBatch's; see specAt.
func (a *App) AddMany(specs []AddSpec, source string) ([]core.Task, error) {
	return a.addMany(specs, source)
}

// addMany is the ONE implementation of the task-creation rule — single Add is a
// one-element call of this (t-dk6w), so the bulk-vs-single divergence class
// add_parity_test.go records (t-adx9: --value/--effort dropped; t-ek9y: --type
// dropped; --check dropped; an unfolded title) is structurally impossible: a
// rule added here exists on both paths by construction. source names the bulk
// input in the error prefix ("--batch") — a failing spec
// must be nameable in a batch; single Add passes "" and its errors keep the
// classic single-task wording.
func (a *App) addMany(specs []AddSpec, source string) ([]core.Task, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	b := a.newAddBatch(idx, specs)
	// Validate every spec (and resolve every ref) before writing anything, so a
	// bad spec fails before the first body hits disk.
	for i := range specs {
		if err := a.validateAddSpec(b, i, &specs[i], source); err != nil {
			return nil, err
		}
	}
	ids := make([]string, 0, len(specs))
	// Bodies are composed here and written AFTER the last spec passed, in one
	// staged write: a per-spec saveBody left the earlier specs' bodies on disk
	// when a later spec was refused (an `orphan-body` the next sync published —
	// t-t2fv), while the error said nothing was written.
	bodies := make(map[string]string, len(specs))
	for i := range specs {
		t, body, err := a.composeAddTask(b, i, &specs[i], source)
		if err != nil {
			return nil, err
		}
		bodies[t.ID] = body
		idx.Add(t)
		ids = append(ids, t.ID)
	}
	if b.unchosen > 0 {
		a.noteSeveralEpics(idx, b.inherited.several, b.unchosen)
	}
	if err := a.makeBoard(); err != nil {
		return nil, err
	}
	// One write for the whole call, a batch included: it is refused whole when
	// one spec is bad, so it lands whole too. A stop between the bodies and the
	// index left bodies no task owns, and the re-run made the tasks under new
	// ids beside them (t-h8wm).
	if err := a.saveProseAndIndex(idx, bodies); err != nil {
		if !a.landsWhole() {
			// Nothing undid the write, and the index refused (a duplicate id on
			// disk, a marshal failure): the bodies just staged belong to tasks
			// that do not exist, so take them back out — best effort, the
			// refusal is the error worth reporting.
			for id := range bodies {
				_ = a.deleteBody(id)
			}
		}
		return nil, err
	}
	// Return the tasks as a subsequent read emits them: Save normalized each of
	// them in place ([]-not-null slices, sorted+deduped sets, UTC whole-second
	// stamps — see Store.Save's contract), so bulk-add's JSON is deep-equal to a
	// following `ls` with no re-canonicalize and no redundant store reload. This
	// used to call core.Canonicalize explicitly because the memstore twin skipped
	// the normalization fsstore performs, i.e. the tasks were canonical in
	// production and `null`-slice-shaped in every test.
	created := make([]core.Task, 0, len(ids))
	for _, id := range ids {
		t, _ := idx.Find(id)
		if t == nil {
			return nil, core.Internalf(id, "bulk-added task missing after save")
		}
		created = append(created, *t)
	}
	return created, nil
}

// specAt names spec i of source in the coordinate the caller can find it by:
// "<source> line N" when the spec carries its physical line, else
// "<source> task N" with N its 1-based position.
func specAt(source string, i, line int) string {
	return source + " " + specCoord(i, line)
}

// specCoord is specAt without the source, for a cross-reference inside the
// same input.
func specCoord(i, line int) string {
	if line > 0 {
		return fmt.Sprintf("line %d", line)
	}
	return fmt.Sprintf("task %d", i+1)
}

// specErr prefixes a bulk spec's error with WHICH spec failed (a non-empty
// source only). A closed-vocabulary gate must reuse the SAME constructor
// single Add uses and only prefix its message: rebuilding it with Validationf
// would drop Candidates (the bulk-vs-single divergence class of t-adx9/t-ek9y,
// in the error shape instead of the write).
func specErr(source string, i int, s *AddSpec, err error) error {
	if source == "" {
		return err
	}
	if fe := core.AsError(err); fe != nil {
		return fe.WithPrefixf("%s (%q): ", specAt(source, i, s.Line), s.Title)
	}
	return err
}

// namingIn is how a refusal of a spec from source names its fields: a bulk line
// typed no flag.
func namingIn(source string) naming {
	if source == "" {
		return byFlag
	}
	return byKey
}

// addBatch is the state one addMany call shares across its specs: the index
// being written, what every spec resolves against, and the per-spec results
// the validation pass hands the construction pass.
type addBatch struct {
	idx      *core.Index
	universe []string // the repo universe every -r resolves against
	// now is the batch's one instant — it stamps created/updated AND binds
	// every `--start` and `--due` offset, so a bulk `--due +1d` is the same
	// instant for every task in the write.
	now time.Time
	// preminted is the ids AddBatch drew before the write (drawn through
	// uniqueIDExcluding), which a dep may name before the task exists.
	preminted map[string]bool
	dates     []setDates // per spec, the bound --start and --due (nil = none)
	// inherited is the scope's single active epic, computed once for the
	// batch on the first spec that needs it (nil = not yet computed). Whether
	// a spec is filed there is asked per spec, of its own repos.
	inherited *inheritedEpic
	// unchosen counts the specs that would have inherited an epic, had the
	// scope one and not several (noteSeveralEpics).
	unchosen int
	// epics is the epic set read once for the batch, on the first --anchor
	// (nil = not yet read).
	epics []core.Epic
}

func (a *App) newAddBatch(idx *core.Index, specs []AddSpec) *addBatch {
	b := &addBatch{idx: idx, universe: repoUniverse(idx, a.BoardRepos), now: a.Clock.Now(),
		preminted: map[string]bool{}, dates: make([]setDates, len(specs))}
	for _, s := range specs {
		if s.ID != "" {
			b.preminted[s.ID] = true
		}
	}
	return b
}

// validateAddSpec is addMany's pre-flight on spec i, writing the resolved
// forms (folded title, default label, resolved repos/epic/anchor) back into s
// and the bound dates into b.dates[i]. Every rule here mirrors single Add's, in
// single Add's error precedence — the bulk-vs-single divergence class
// add_parity_test.go records (t-adx9: --value/--effort dropped; t-ek9y:
// --type dropped) is structurally impossible because Add IS a one-spec call.
func (a *App) validateAddSpec(b *addBatch, i int, s *AddSpec, source string) error {
	// Fold the title exactly as single Add does. A bulk title is ordinary user
	// input (`furrow add --batch`), not a hand-edited shard,
	// so it must not be the one door that lets a control character through: the
	// title is spliced into the body's "# " heading and printed by ls, which is
	// the body-injection/escape-sequence vector NormalizeTitle closes. Written
	// back into the spec so the construction pass stores the folded form and
	// every error message below quotes it.
	s.Title = core.NormalizeTitle(s.Title)
	// specf prefixes an error with WHICH spec failed. A closed-vocabulary gate
	// must reuse the SAME constructor single Add uses (unknownLaneErr /
	// resolveRepoArgs) and only prefix its message: rebuilding
	// it with Validationf would drop Candidates, so a bulk add with `--lane ghots`
	// used to exit 2 with no did-you-mean list while `add --lane ghots` had one — the
	// bulk-vs-single divergence class of t-adx9/t-ek9y, in the error shape
	// instead of the write.
	specf := func(err error) error { return specErr(source, i, s, err) }
	say := namingIn(source)
	if s.Title == "" {
		if source != "" {
			return core.Validationf("", "%s has an empty title", specAt(source, i, s.Line))
		}
		return core.Validationf("", "title must not be empty")
	}
	if why := core.TitleTooLong(s.Title); why != "" {
		return specf(core.Validationf("", "%s", why))
	}
	lane := s.Lane
	if lane == "" {
		lane = a.Cfg.DefaultLane
	}
	if err := a.laneWritable("", lane); err != nil {
		return specf(err)
	}
	if err := checkRanges("", s.Priority, s.Value, s.Effort, "leave %s out to record no estimate"); err != nil {
		return specf(err)
	}
	if s.Draft && len(s.Repos) > 0 {
		return specf(core.Validationf("", "--draft cannot be combined with an explicit repo (-r): a draft is attached to no repo"))
	}
	if err := s.requireNonBlankValues(""); err != nil {
		return specf(err)
	}
	meta, err := a.metaFromFlags("", s.Meta)
	if err != nil {
		return specf(err)
	}
	if err := a.checkMetaValues("", s.MetaValues); err != nil {
		return specf(err)
	}
	s.meta = applyMeta(meta, s.MetaValues, nil)
	repos, err := resolveRepoArgs(s.Repos, "", b.universe)
	if err != nil {
		return specf(err)
	}
	s.Repos, s.assigneeRepo = a.placeAdd(joinRepos(nil, repos), s.Draft)
	if s.AssigneeRepo != "" {
		// A short name may name one of the task's own repos even when this add
		// is that repo's first mention on the board (`-r o/new --assignee-repo
		// new`), so they join the universe it is resolved in.
		universe := slices.Concat(b.universe, s.Repos)
		slices.Sort(universe)
		named, err := resolveRepoIn(s.AssigneeRepo, "", slices.Compact(universe))
		if err != nil {
			return specf(err)
		}
		s.assigneeRepo = named
	}
	// A dep must pre-exist (validated against the pre-batch index) or name an
	// id this batch pre-minted (AddBatch, which resolves keys to ids before
	// calling here) — a dangling one would silently drop the task out of
	// `next`. Checked after repo resolution so the error precedence matches
	// single Add.
	// An existing task's id in any letter case is stored as the task's own
	// (core.Index.ResolveID); a new slice, as the spec's lists are the caller's.
	deps := make([]string, 0, len(s.Deps))
	for _, dep := range s.Deps {
		if !b.preminted[dep] {
			dep = b.idx.ResolveID(dep)
		}
		if !b.idx.Has(dep) && !b.preminted[dep] {
			return specf(a.depMissErr("", dep, "does not exist"))
		}
		deps = append(deps, dep)
	}
	if s.Deps != nil {
		s.Deps = deps
	}
	// Mirror single Add's epic resolution. Without this the bulk path would
	// store the raw REFERENCE (a title substring, an id prefix) as if it were an
	// epic id — a task filed under an epic that does not exist, reported only by
	// lint. This is the exact bulk-vs-single divergence add_parity_test.go
	// exists to catch, and --type had it before this field did.
	switch {
	case s.Epic != "":
		resolved, err := a.ResolveEpic(s.Epic)
		if err != nil {
			return specf(err)
		}
		s.Epic = resolved
	case !s.NoEpic:
		// Mirror single Add's active-epic inheritance (computed once — the
		// scope's single active epic is the same for the whole batch).
		if b.inherited == nil {
			inherited := a.inheritableEpic(b.idx)
			b.inherited = &inherited
		}
		s.Epic = b.inherited.of(s.Repos)
		if len(b.inherited.several) > 0 {
			b.unchosen++
		}
	}
	// Mirror single Add's date binding, for the same reason the epic ref is
	// resolved here: the bulk path must not be the one door a raw spelling —
	// or a malformed one — reaches a shard through.
	if s.Due != "" {
		d, err := dueField.parseAs(say, s.Due, b.now, a.loc())
		if err != nil {
			return specf(err)
		}
		b.dates[i].due = &d
	}
	if s.Start != "" {
		d, err := startField.parseAs(say, s.Start, b.now, a.loc())
		if err != nil {
			return specf(err)
		}
		b.dates[i].start = &d
	}
	if dated := (core.Task{Start: b.dates[i].start, Due: b.dates[i].due}); dated.StartAfterDue() {
		return specf(a.startAfterDueErr(say, &dated))
	}
	// The anchor pointer resolves against the epic set read once for the
	// batch, and its two invariants (a date to follow with, no repeat rule)
	// are judged here so a bad spec fails before the first body hits disk —
	// both before the epic's missing day, which this write cannot cure
	// (resolveAnchorRef).
	if s.Follows != "" {
		if b.epics == nil {
			if b.epics, err = a.Store.LoadEpics(); err != nil {
				return err
			}
		}
		resolved, dated, err := a.resolveAnchorRef(s.Follows, b.epics)
		if err != nil {
			return specf(a.epicRefMiss(s.Follows, err))
		}
		if b.dates[i].start == nil && b.dates[i].due == nil {
			return specf(core.Validationf("", "%s needs a %s or a %s: the pointer says what the task's dates follow, and there are none", say.of("follows"), say.of("due"), say.of("start")))
		}
		if s.Repeat != "" {
			return specf(core.Validationf("", "a repeating task follows its own repeat_anchor, not an epic's day; %s and %s cannot ride together", say.of("follows"), say.of("repeat")))
		}
		if !dated {
			return specf(undatedBoxErr(resolved))
		}
		s.Follows = resolved
	}
	return nil
}

// composeAddTask is addMany's construction pass on a VALIDATED spec: the task
// as it will be written (id minted here unless pre-minted) and its body (the
// spec's verbatim, or the seeded "# <title>" heading). Nothing is saved.
func (a *App) composeAddTask(b *addBatch, i int, s *AddSpec, source string) (core.Task, string, error) {
	specf := func(err error) error { return specErr(source, i, s, err) }
	say := namingIn(source)
	lane := s.Lane
	if lane == "" {
		lane = a.Cfg.DefaultLane
	}
	id := s.ID
	if id == "" {
		var err error
		if id, err = a.uniqueIDExcluding(b.idx, b.preminted); err != nil {
			return core.Task{}, "", err
		}
	}
	var prio int
	if s.Priority != nil {
		prio = *s.Priority
	} else {
		prio = a.tailPriority(b.idx, lane, "")
	}
	t := core.Task{
		ID: id, Title: s.Title, Lane: lane, Priority: prio,
		Value: cloneIntp(s.Value), Effort: cloneIntp(s.Effort),
		Labels: s.Labels, Repos: s.Repos, Deps: s.Deps, Refs: s.Refs,
		Checklist: seedChecklist(s.Checklist),
		Created:   b.now, Updated: b.now,
		Epic: s.Epic, Start: b.dates[i].start, Due: b.dates[i].due, Follows: s.Follows,
		AssigneeRepo: s.assigneeRepo, Meta: s.meta,
	}
	if s.Priority != nil {
		a.noteSharedPriority(b.idx, &t)
	}
	// Mirror Add: a task born in the done lane is closed at birth, so bulk
	// add into the done lane doesn't leak the same closed:null zombie. A
	// per-task copy keeps each Closed pointer distinct.
	if lane == a.Cfg.DoneLane {
		c := b.now
		t.Closed = &c
	}
	if s.Repeat != "" {
		// A task born in the done lane is closed at birth, and only a CLOSE
		// advances a series — so the rule would sit on a task that can never
		// fire it, a series with no live occurrence and nothing to say so.
		if lane == a.Cfg.DoneLane {
			return core.Task{}, "", specf(core.Validationf("", "a task created in the %[1]q lane is closed at birth, so a %[2]s rule on it could never fire — create it open, or drop %[2]s", lane, say.of("repeat")))
		}
		if err := a.bindRepeatAs(say, "", &t, s.Repeat); err != nil { // no task exists yet to name
			return core.Task{}, "", specf(err)
		}
	}
	body := s.Body
	if body == "" {
		body = "# " + t.Title + "\n"
	}
	return t, body, nil
}
