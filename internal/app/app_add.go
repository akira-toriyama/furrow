// Task creation: AddOpts and the one Add path, including the scope repo's part,
// the inherited epic and the id draw.

package app

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// UncheckedItems is the `--check` spelling of a checklist seed: every text an
// unticked item. The batch path builds its items itself (a line may tick one).
func UncheckedItems(texts []string) []core.ChecklistItem {
	if len(texts) == 0 {
		return nil
	}
	out := make([]core.ChecklistItem, 0, len(texts))
	for _, text := range texts {
		out = append(out, core.ChecklistItem{Text: text})
	}
	return out
}

// seedChecklist copies the seed items into the shard. Add and AddMany BOTH
// call it: the bulk path used to omit Checklist from its task literal
// entirely, so a bulk add with `--check x` silently created an empty checklist
// while the identical single add stored the item — the same silent-drop
// divergence as t-ek9y (--type) and t-adx9 (--value/--effort). One function,
// one behavior. Blanks never reach here: requireNonBlank rejects them up
// front, the same way `check --add ""` is exit 2.
func seedChecklist(items []core.ChecklistItem) []core.ChecklistItem {
	if len(items) == 0 {
		return nil
	}
	return append([]core.ChecklistItem(nil), items...)
}

func checklistTexts(items []core.ChecklistItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Text)
	}
	return out
}

// AddOpts are the optional fields for Add. A nil Priority means "auto" (append
// after the lane's last task using the sparse step).
type AddOpts struct {
	Lane     string
	Priority *int
	Value    *int // optional coarse 1..5 estimate; nil = unset
	Effort   *int // optional coarse 1..5 estimate; nil = unset
	Labels   []string
	// Repos attaches the task to repositories. Each entry is resolved strictly
	// (full owner/repo, or a short name naming exactly one repo in the board's
	// universe — see resolveRepoIn).
	Repos []string
	// Epic is the epic to file this task under: an epic REFERENCE (id, unique id
	// prefix, or unique title substring), resolved by Add through ResolveEpic so a
	// typo is exit 2 with candidates rather than a task filed under nothing.
	// Resolution lives here, not in the CLI, so every front-end gets the same
	// spelling rules. "" INHERITS the board scope's single active epic when there
	// is exactly one (see inheritableEpic) — the epic mirror of placeAdd's
	// scope repo — and otherwise leaves the task unfiled (legal at add time, an error
	// in `furrow lint` while the task is open once the board has epics).
	Epic string
	// NoEpic suppresses the active-epic inheritance (the CLI's `--unfiled`):
	// the task is created unfiled even when the scope has exactly one
	// active epic.
	NoEpic bool
	Deps   []string
	Refs   []string
	Body   string // initial body markdown; "" seeds a heading from the title
	// Repeat is the raw `--repeat` spelling (see recur.Compile), anchored to
	// this task's own Due, or to its Start when it has no Due — one of the two
	// is therefore required alongside it (seriesDate).
	Repeat string
	// Follows is the raw `--follows` reference: the epic whose day this task's
	// start and due follow, resolved by resolveAnchorRef (the epic exists and
	// carries a day, the day judged after the spec's missing date and repeat
	// rule). It needs a Start or a Due and refuses Repeat, exactly as `set
	// --follows` does.
	Follows string
	// Checklist seeds checklist items at creation: `--check` texts arrive
	// unticked (UncheckedItems), and only a batch line may seed a ticked one
	// (its `{"text", "done"}` object — the shard's own item shape — so a board
	// exported with its ticks reads back with them). A plain `add --body '- [ ]
	// x'` does NOT populate the shard's checklist — the body is prose — so this
	// makes a seed-time checklist first-class. A blank text is exit 2 (never
	// dropped); text is taken verbatim (commas included), like `check --add`.
	Checklist []core.ChecklistItem
	// Draft marks the task as deliberately repo-less (repos == [], the
	// issue-draft analogue). It conflicts with explicit Repos, and it
	// suppresses exactly the board-scope repo (see placeAdd) — the
	// escape hatch for "note this on the board, attach it later".
	Draft bool
	// AssigneeRepo is the raw `--assignee-repo` reference: the one repo that
	// works the task, resolved as a repo argument is (a full owner/repo, or a
	// short name naming one repo — the board's, or one of this task's own).
	// "" names none, and placeAdd then decides (the scope repo, when the
	// task's repos leave it out). A named one replaces that derivation: it is
	// how a task filed here for another repo is handed straight to it.
	AssigneeRepo string
	// Due is the raw `--due` spelling (a date, a date+time, or a signed offset),
	// bound to an instant by parseDueAt at creation. A REFERENCE like Epic, not a
	// stored value: resolution lives here so every front-end reads "+1d" the same
	// way, against the app's clock. "" leaves the task dateless.
	Due string
	// Start is the raw `--start` spelling, Due's twin: the instant before which
	// the task is not to be started. "" leaves it free to begin at any time. A
	// start after the due is refused.
	Start string
	// Meta is the raw `--meta key=value` flags, key -> the text after the
	// first "=", read into values of the types the board defines
	// (metaFromFlags). MetaValues is a batch line's "meta" object, JSON
	// already, and wins over Meta key by key. A key the board does not define
	// is refused in either.
	Meta       map[string]string
	MetaValues core.MetaValues
}

// requireNonBlankValues applies the blank rule to every list-valued creation
// flag, so `add -l "a,"` cannot be the door a blank label comes in through
// after `set --add-label` closed it. Deps and Repos are covered too: both are
// resolved against existing ids/repos, and a blank there produced a confusing
// "does not exist" instead of naming the real fault.
func (o AddOpts) requireNonBlankValues(id string) error {
	for _, f := range []struct {
		flag string
		vals []string
	}{
		{"-l/--label", o.Labels},
		{"-r/--repo", o.Repos},
		{"--ref", o.Refs},
		{"--dep", o.Deps},
		{"--check", checklistTexts(o.Checklist)},
	} {
		if err := requireNonBlank(id, f.flag, f.vals); err != nil {
			return err
		}
	}
	return nil
}

// Add creates a task, writes its body file, and saves the index — a
// one-element addMany, so the task-creation rule has exactly ONE
// implementation (t-dk6w: Add and AddMany used to duplicate every step of it,
// and every recorded divergence — t-adx9, t-ek9y, the dropped --check,
// the unfolded title — was one path forgetting a step the other had). Errors
// keep the classic single-task wording (no source prefix: source ""). Returns
// the created task.
func (a *App) Add(title string, o AddOpts) (*core.Task, error) {
	created, err := a.addMany([]AddSpec{{Title: title, AddOpts: o}}, "")
	if err != nil {
		return nil, err
	}
	return &created[0], nil
}

// uniqueIDExcluding draws random ids from the store until one is present
// neither in idx, nor in reserved — the ids a caller has already handed out in
// this same write but not yet inserted (AddBatch's pre-pass, where the index
// cannot yet answer for its own batch; addMany appends each created task to
// idx before the next draw, so a plain batch stays unique through idx alone) —
// nor in archive/. A retired id is still taken: the board's first collision
// was a new task drawing one, which lint did not see and whose next archive
// would have written over the archived task's body (t-erd6). Ids are random,
// so the first draw almost always wins; the cap turns a pathological store
// into a loud error rather than an infinite loop.
func (a *App) uniqueIDExcluding(idx *core.Index, reserved map[string]bool) (string, error) {
	for i := 0; i < 100; i++ {
		id, err := a.Store.NextID()
		if err != nil {
			return "", err
		}
		if idx.Has(idx.ResolveID(id)) || reserved[id] {
			continue // held in any letter case: one shard on a case-folding disk
		}
		retired, err := a.isRetiredID(id)
		if err != nil {
			return "", err
		}
		if !retired {
			return id, nil
		}
	}
	return "", core.Internalf("", "could not generate a unique id after 100 attempts")
}

// inheritableEpic returns the ONE active epic of the board scope, or none —
// the epic a plain `add` files new work under (the epic mirror of
// placeAdd's scope repo: a capture during a declared focus defaults to that
// focus, disclosed by the CLI and reversed with `set --clear-epic`).
// Exactly-one is the rule: zero actives means no focus to inherit, and two or
// more would make furrow GUESS which focus the capture belongs to, which it
// never does (noteSeveralEpics says so). Errors resolve to none (capture must
// not fail on a broken epic shard; the task just lands unfiled).
//
// With a scope repo the epic is the one USING it — the slot
// (core.EpicRepos.Slot), next's own scope, so a task filed by this rule is in
// the next read of the same checkout. One case has no such epic and still has
// an answer: the board's ONLY active epic, while it uses no repo at all. An
// epic's repos come from its tasks, so the first task of a new epic could
// never match one, and would land unfiled with next left empty: the first
// thing a new board does. A board with a second active epic is back to
// guessing, and gets none.
//
// An epic that uses no repo but belongs to some (every task of it that names
// one is finished) takes only a task of a repo it belongs to
// (inheritedEpic.of): its next task there is more of the same work, and
// another repo's is not.
func (a *App) inheritableEpic(idx *core.Index) inheritedEpic {
	scope := ""
	if a.AutoFilter {
		scope = a.DefaultRepo
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return inheritedEpic{}
	}
	repos := a.membersIn(idx, epics, a.Clock.Now()).repos
	lanes := a.EpicLanes()
	var active, using []string
	for i := range epics {
		e := &epics[i]
		if !e.IsActive(lanes) {
			continue
		}
		active = append(active, e.ID)
		if scope == "" || anyRepoMatch(repos[e.ID].Slot, []string{scope}) {
			using = append(using, e.ID)
		}
	}
	in := inheritedEpic{}
	switch {
	case len(using) == 1:
		in.id = using[0]
	case len(using) == 0 && len(active) == 1 && len(repos[active[0]].Slot) == 0:
		in.id = active[0]
	default:
		in.several = using
		return in // none, or several — never guess between focuses
	}
	if r := repos[in.id]; len(r.Slot) == 0 {
		in.only = r.Member
	}
	return in
}

// inheritedEpic is the epic a plain add files under ("" = none), and the repos
// a task must name one of to be filed there (empty = any task is). several is the
// epics that kept it from being one: more than one is active and uses the scope.
type inheritedEpic struct {
	id      string
	only    []string
	several []string
}

// of is the epic a task of repos inherits, "" when it inherits none.
func (in inheritedEpic) of(repos []string) string {
	if len(in.only) > 0 && !anyRepoMatch(in.only, repos) {
		return ""
	}
	return in.id
}

// noteSeveralEpics says, once for a write, that n of its tasks are in no epic
// because several active ones use the scope repo. With one such epic the add
// files there and says so, so a missing note was the only sign that this one had
// not, and the board's default limit lets two epics use one repo.
func (a *App) noteSeveralEpics(idx *core.Index, several []string, n int) {
	which := fmt.Sprintf("%d epics are active", len(several))
	if a.AutoFilter && a.DefaultRepo != "" {
		which = fmt.Sprintf("%d active epics use %s", len(several), a.DefaultRepo)
	}
	a.noteWrite(idx, "%d task(s) in no epic: %s (%s), and furrow does not choose — name one with -e <epic>, or none with --unfiled; `furrow set <id> -e <epic>` files a task now",
		n, which, strings.Join(several, ", "))
}

// placeAdd decides where a new task belongs and who works it, from the repos
// an add named (-r, resolved) and the board-scope repo (a pointer's / central
// board's DefaultRepo — the checkout the add runs in). What the first two arms
// keep: a task filed here is in a next scoped to this checkout's repo.
//
//   - No -r: the task belongs HERE (repos = [scope repo]), as ever.
//   - An explicit -r is the whole answer to "where does this land": the scope
//     repo is not added to it. Until v11 it was, so a task filed from one
//     checkout for another repo listed both and said nowhere which was which.
//     When the named repos leave the scope repo out, the task is DELEGATED to
//     it — assignee repo = the scope repo — which is what keeps it in this
//     checkout's next; the CLI discloses that, and `set --clear-assignee-repo`
//     hands it to the checkouts of the repos it belongs to. An add that names
//     its own assignee repo (AddOpts.AssigneeRepo) replaces this one.
//   - --draft, or no scope repo: nothing is derived.
func (a *App) placeAdd(repos []string, draft bool) (placed []string, assigneeRepo string) {
	switch {
	case draft || a.DefaultRepo == "":
		return repos, ""
	case len(repos) == 0:
		return []string{a.DefaultRepo}, ""
	case core.HasRepo(repos, a.DefaultRepo):
		return repos, ""
	}
	return repos, a.DefaultRepo
}
