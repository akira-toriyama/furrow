package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// NextFocus is what the epics say about one `next` read: the scope it ran under
// and, where the rows cannot show it, why the focus hands out nothing.
type NextFocus struct {
	Scope EpicScope
	// Repo is the repo the read is scoped to, "" for the whole board.
	Repo string
	// Halted is the scope's epics that hand out nothing, each with what
	// `epic ls` and `revisit --epics` say of it, in EpicList's order.
	Halted []HaltedEpic
	// Subject and Advice are the note on an empty scope: that no active epic is
	// at work, and what changes it. "" while the scope holds an epic, and on a
	// board whose [epic.lanes] cannot be read.
	Subject, Advice string
}

// HaltedEpic is one epic of the focus that hands out nothing.
type HaltedEpic struct {
	Epic core.Epic
	// Waiting is EpicItem.Waiting. With it Says is "".
	Waiting *EpicWait
	// Says is what the epic is and what to do about it: its member signal's
	// sentence (epicSignal.says), or that no task was ever filed under it (lint's
	// epic-empty).
	Says string
}

// NextFocus explains a Next read with o, over one snapshot.
func (a *App) NextFocus(o QueryOpts) (NextFocus, error) {
	return a.NewReadRun().NextFocus(o)
}

// NextFocus is App.NextFocus on the run's snapshot.
func (r *ReadRun) NextFocus(o QueryOpts) (NextFocus, error) {
	f := NextFocus{Repo: o.here()}
	if o.Epic != "" || o.AllEpics {
		return f, nil
	}
	idx, err := r.board()
	if err != nil {
		return f, err
	}
	epics, err := r.epicList()
	if err != nil {
		return f, err
	}
	return r.a.nextFocusIn(idx, epics, o), nil
}

// nextFocusIn is NextFocus over the index and the epics the caller holds, for
// a read that names no epic and does not lift the scope.
func (a *App) nextFocusIn(idx *core.Index, epics []core.Epic, o QueryOpts) NextFocus {
	f := NextFocus{Repo: o.here()}
	members := a.membersIn(idx, epics, a.Clock.Now())
	f.Scope = a.nextScopeIn(epics, members.repos, o)
	switch {
	case !f.Scope.Engaged:
	case len(f.Scope.Active) > 0:
		signals := a.activeSignals(epics, members)
		for _, it := range a.epicListIn(epics, members, EpicQueryOpts{}) {
			if !f.Scope.Active[it.Epic.ID] {
				continue
			}
			h := HaltedEpic{Epic: it.Epic, Waiting: it.Waiting}
			st := members.stats[it.Epic.ID]
			s, signaled := signals[it.Epic.ID]
			switch {
			case signaled:
				h.Says = s.says(addTo(it.Epic.ID, it.Repos.Member))
			case it.Waiting != nil:
			case st.Total+st.Dropped == 0:
				h.Says = "empty — file its first task (`" + addTo(it.Epic.ID, []string{"<repo>"}) + "`)"
			default:
				continue
			}
			f.Halted = append(f.Halted, h)
		}
	case a.EpicLanesMistake() != "":
	default:
		idle, _ := core.IdleRepoOf(f.Repo, idx.Tasks, epics, members.repos, a.Cfg.Terminal, a.noSlotLanes(), a.EpicLanes())
		f.Subject, f.Advice = a.idleAdvice(idle, a.activeSignals(epics, members))
		if f.Repo == "" || len(idle.Active) > 0 {
			break
		}
		// `brief`'s answer. A plan with a task here is among the epics the
		// advice lists for the repo; one with none is in no repo's list.
		if s, _ := a.plannedSuccessor(epics, members, f.Repo); s != nil && s.Reason == "" && s.followsDeclarer(members.repos) {
			f.Advice = a.planAdvice(idle, s)
		}
	}
	return f
}

// planAdvice is idleAdvice where the epic to open is declared (s) and is in no
// repo yet: opening it alone leaves the repo idle, so its first task there, or
// the tasks no epic holds, are part of the answer.
func (a *App) planAdvice(r core.IdleRepo, s *ResolvedSuccessor) string {
	active := core.ShellQuote(a.EpicLanes().Active)
	advice := fmt.Sprintf("%s %q was declared to follow %s, so open it (`furrow epic move %s %s`) and %s", s.ID, s.Title, s.DeclaredBy, s.ID, active, planWork(r, s.ID))
	if len(r.Openable) > 0 {
		advice += fmt.Sprintf("; or pick another with `furrow epic ls -r %s` + `furrow epic move <id> %s`", r.Repo, active)
	}
	return advice
}

// planWork is what gives the declared epic id, which is in no repo yet, its
// work in r. For the whole board the task's repo is the reader's to name.
func planWork(r core.IdleRepo, id string) string {
	switch {
	case r.Repo == "":
		return "add its first task (`" + addTo(id, []string{"<repo>"}) + "`)"
	case len(r.Unfiled) > 0:
		return "file the repo's open tasks under it (`" + fileUnder(r.Unfiled, id) + "`)"
	}
	return "add its first task in " + r.Repo + " (`" + addTo(id, []string{r.Repo}) + "`)"
}

// epicSignal is an active epic's member signal: epic-all-done or epic-stuck.
type epicSignal struct {
	core.RevisitReason
	epic *core.Epic
}

// says is the signal as `next` and lint's epic-no-active word it after "<epic> is",
// with the command for it; file is the write that gives a finished epic its next
// task. It is one sentence because `next -r` reaches a stuck epic by two roads:
// a waiting member holds the epic's slot in the repo, and a shelved one does not.
// Each road had its own wording and its own command (t-dwnn).
func (s epicSignal) says(file string) string {
	if s.Code == core.RevisitEpicAllDone {
		return "finished — " + s.Detail + "; or file its next task (`" + file + "`)"
	}
	return "stuck — " + s.Detail + "; `furrow ls -e " + s.epic.ID + " --tree --all-repos` shows what is in the way"
}

// activeSignals is the member signal of each active epic that has one, as
// `revisit --epics` gives it. Whether an epic is ready to close is that read's
// answer and never a count made beside it: `next` once made its own, and the two
// disagreed about an epic with only shelved members (t-3x8f). A window of 0
// leaves epic-stale out: an epic's age is not the question here.
func (a *App) activeSignals(epics []core.Epic, members epicMembers) map[string]epicSignal {
	lanes := a.EpicLanes()
	out := map[string]epicSignal{}
	for _, it := range a.revisitEpicsFrom(epics, members, QueryOpts{}, 0) {
		if it.Epic.IsActive(lanes) {
			// all-done and stuck exclude each other, and an active epic has no dep-done
			out[it.Epic.ID] = epicSignal{RevisitReason: it.Reasons[0], epic: &it.Epic}
		}
	}
	return out
}

// idleAdvice words an idle repo: subject says that no active epic is at work
// there, advice what changes it. `next` and lint's epic-no-active both print it.
// Every command in it takes the repo up, or closes the epic that has finished
// with it: an epic is offered for opening only when one that would use the repo
// exists. Otherwise the tasks no epic holds are named to be filed, and a repo
// with no work left (lint never asks about one) needs a task before an epic. A
// board with no open epic needs the epic first of all: -e takes a closed one, and
// lint then warns of the task it took (epic-closed).
//
// For the whole board (r.Repo "") one of the last two is the answer, or an epic
// to pick: every open epic is one there.
func (a *App) idleAdvice(r core.IdleRepo, signals map[string]epicSignal) (subject, advice string) {
	where, list, repos := r.Repo, "furrow epic ls -r "+r.Repo, []string{r.Repo}
	if r.Repo == "" {
		where, list, repos = "this board", "furrow epic ls", nil
	}
	subject = "no active epic for " + where
	if r.NoneOpen {
		if len(r.Unfiled) > 0 {
			return subject, "no epic is open, so add one (`" + addEpic + "`) and file the open tasks under it (`" + fileUnder(r.Unfiled, "<epic>") + "`)"
		}
		return subject, "no epic is open and no task is left to work on, so add an epic (`" + addEpic + "`) and its first task (`" + addTo("<epic>", repos) + "`)"
	}
	if len(r.Active) > 0 {
		subject = "no active epic has open work in " + r.Repo
	}
	var says []string
	closable, stuck := false, false
	for _, id := range r.Active {
		s, ok := signals[id]
		if !ok {
			continue // at work in another repo, or waiting for a date
		}
		if s.Code == core.RevisitEpicAllDone {
			closable = true
		} else {
			stuck = true
		}
		file := addTo(id, []string{r.Repo})
		if len(r.Unfiled) > 0 {
			file = fileUnder(r.Unfiled, id)
		}
		says = append(says, fmt.Sprintf("%s %q is %s", id, s.epic.Title, s.says(file)))
	}
	advice = strings.Join(says, "; ")

	pick := fmt.Sprintf("with `%s` + `furrow epic move <id> %s`", list, core.ShellQuote(a.EpicLanes().Active))
	add := " (`" + addTo("<epic>", repos) + "`)"
	switch {
	case closable && len(r.Openable) > 0:
		advice += "; then pick the next epic " + pick
	case closable:
	case len(r.Openable) == 0 && len(r.Unfiled) > 0:
		file := " (`" + fileUnder(r.Unfiled, "<epic>") + "`)"
		switch {
		case stuck:
			advice += "; or file the repo's open tasks under another epic" + file
		case len(r.Active) > 0:
			advice = "no other open epic has work there, so file its open tasks under one" + file
		default:
			advice = "no open epic has work there, so file its open tasks under one" + file + bareActive(r.Bare)
		}
	case stuck && len(r.Openable) == 0:
		advice += "; or add the repo's next task under another epic" + add
	case stuck:
		advice += "; or pick another epic " + pick
	case len(r.Openable) == 0:
		// Belongs: the tasks another repo handed over are still listed beside this.
		advice = "no task that belongs there is left to work on, so add the next one under an epic" + add + bareActive(r.Bare)
	default:
		advice = "pick one " + pick
	}
	return subject, advice
}

// bareActive names the active epics that are in no repo yet (IdleRepo.Bare), as
// candidates for the epic the advice asks for: "" when there is none. It does
// not say that they hold no task: drafts name no repo.
func bareActive(ids []string) string {
	switch n := len(ids); n {
	case 0:
		return ""
	case 1:
		return "; " + ids[0] + " is active and has no task in a repo yet"
	default:
		show, more := CapNames(n)
		return "; " + strings.Join(ids[:show], ", ") + more + " are active and have no task in a repo yet"
	}
}

// addEpic is the `furrow epic add` for a board with no epic to name.
const addEpic = "furrow epic add \"<title>\""

// addTo is the `furrow add` that files a new task under epic. It names the repo
// when there is one to name, since a checkout outside every repo gives a task
// none, and a task with none does not make its epic use any.
func addTo(epic string, repos []string) string {
	cmd := "furrow add \"<title>\" -e " + epic
	switch len(repos) {
	case 0:
		return cmd
	case 1:
		return cmd + " -r " + repos[0]
	}
	return cmd + " -r <repo>"
}

// fileUnder is the `furrow set` that files tasks under epic, naming them while
// they are few enough to name (CapNames).
func fileUnder(tasks []string, epic string) string {
	ids := strings.Join(tasks, " ")
	if _, more := CapNames(len(tasks)); more != "" {
		ids = "<id>..."
	}
	return "furrow set " + ids + " -e " + epic
}

// idleRepos is core.IdleRepos under the board's lanes.
func (a *App) idleRepos(idx *core.Index, epics []core.Epic, repos map[string]core.EpicRepos) []core.IdleRepo {
	return core.IdleRepos(idx.Tasks, epics, repos, a.Cfg.Terminal, a.noSlotLanes(), a.EpicLanes())
}

// idleRepoProblems is epic-no-active (warn): a repo with work to do that no epic
// in the active lane is using. furrow deliberately does not pick the next epic
// when one is closed — choosing is the judgement call — so this warning is what
// does the nagging until a human does.
//
// It stays quiet on a board that has declared no epics at all: nagging a board to
// activate one of the zero epics it has is noise, and a warning that fires on
// every clean board is one the reader stops reading. And under a mistake in
// [epic.lanes] no epic can be told to be active (EpicLanesMistake).
//
// One idle repo gets the targeted line (id = the repo). Several fold into ONE
// problem: on a board with many dormant repos this warn used to print one line
// per repo on every lint/sync/hook run, and a wall the reader scrolls past is a
// warn that no longer warns. The fold keeps every repo NAME in the message, with
// the synthetic id "board" (the archive-backlog precedent: a finding about no
// single entity gets a synthetic id). The code is the same either way, so
// --code / --exclude-code / ignore_codes are unaffected.
//
// members is what the wording counts, and no more: whether a repo is idle is a
// question about Slot, which no archived task takes. So lint hands in membersIn
// and a write, which wants the errors alone, boardMembers.
func (a *App) idleRepoProblems(idx *core.Index, epics []core.Epic, members epicMembers) []core.Problem {
	if len(epics) == 0 || a.EpicLanesMistake() != "" {
		return nil
	}
	idle := a.idleRepos(idx, epics, members.repos)
	if len(idle) == 0 {
		return nil
	}
	signals := a.activeSignals(epics, members)
	if len(idle) == 1 {
		subject, advice := a.idleAdvice(idle[0], signals)
		return []core.Problem{{Severity: core.SevWarn, Code: "epic-no-active", ID: idle[0].Repo, Msg: subject + " — " + advice}}
	}
	var all, unheld, spent []string
	for _, r := range idle {
		all = append(all, r.Repo)
		if slices.ContainsFunc(r.Active, func(id string) bool { _, ok := signals[id]; return ok }) {
			spent = append(spent, r.Repo)
		}
		if len(r.Openable) == 0 {
			unheld = append(unheld, r.Repo)
		}
	}
	var advice []string
	if len(unheld) < len(all) {
		advice = append(advice, fmt.Sprintf("pick one per repo you are working in: `furrow epic ls -r <repo>` + `furrow epic move <id> %s`", core.ShellQuote(a.EpicLanes().Active)))
	}
	switch {
	case len(unheld) == 0:
	case idle[0].NoneOpen: // a fact of the board, the same for every repo
		advice = append(advice, "no epic is open, so add one (`"+addEpic+"`) and file the open tasks under it (`furrow set <id>... -e <epic>`)")
	default:
		where := "them"
		if len(advice) > 0 {
			where = strings.Join(unheld, ", ")
		}
		advice = append(advice, fmt.Sprintf("no epic to open has work in %s, so file the open tasks there under one (`furrow set <id>... -e <epic>`)", where))
	}
	if len(spent) > 0 {
		advice = append(advice, fmt.Sprintf("an active epic hands out nothing in %s, and `furrow next -r <repo>` says what to do with it", strings.Join(spent, ", ")))
	}
	return []core.Problem{{Severity: core.SevWarn, Code: "epic-no-active", ID: "board", Msg: fmt.Sprintf(
		"no active epic for %d repos with open work (%s) — %s", len(all), strings.Join(all, ", "), strings.Join(advice, "; "))}}
}
