package app

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/store/fsstore"
)

// `furrow rm` / `furrow epic rm` — withdrawing a filing.
//
// Role: delete a task or an epic outright, shard AND body AND assets, the way
// the operator used to do it by hand with `git rm` (2026-09-10, t-mc03). The
// hand procedure had three holes this file closes: the reverse references
// (another task's dep edge, a [[link]] in some body, an epic's members) were
// checked by a human grep, and any that slipped became lint's dep-missing /
// dangling-link; a plain `furrow sync` would not push a commit furrow did
// not make; and the procedure lived in one person's memory. Not `archive`: archive RETIRES done work into a
// sibling store and is a round trip; rm withdraws a record that should not
// have been filed, and is not.
//
// Contract:
//   - Preview unless Apply (the destructive-op guard archive/tidy share).
//   - A target still referenced is refused (kind `referenced`, exit 2, every
//     reference in details.references) unless Force, which SEVERS them: a dep
//     edge is dropped, a [[id]] link is de-linked to the bare id (the prose
//     keeps its words), a member is unfiled, an epic dep is dropped. Severing
//     never advances `updated` — bookkeeping, not progress (tidy's rule).
//   - The id is never reused: ids are random, nothing recycles a freed one.
//   - Write order: the index (the removal itself plus the severed edges)
//     first, then the de-linked bodies, then the targets' bodies and assets.
//     An interruption after the index write leaves an orphan body or a
//     dangling link — both lint-visible, neither a task without its shard.

// RemoveOpts drives RemoveTasks / RemoveEpic.
type RemoveOpts struct {
	Force bool // sever the references instead of refusing on them
	Apply bool // write; false previews
}

// DepEdge is one dependency edge: From's deps names To (task→task, or with
// epic ids, epic→epic).
type DepEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// TaskDep is a DepEdge between two tasks. InArchive says that archive/ holds
// From.
type TaskDep struct {
	DepEdge
	InArchive bool `json:"in_archive"`
}

// LinkRef is one live [[To]] link inside bodies/<From>.md. From is an id, as
// DepEdge's is: `body` is the word for the prose itself (--body, show's
// `body`), so the id of the body that holds a link does not take it.
type LinkRef struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// MemberRef is a task filed under an epic, on the board or in archive/.
type MemberRef struct {
	Task      string `json:"task"`
	Epic      string `json:"epic"`
	InArchive bool   `json:"in_archive"`
}

// References is everything still pointing at an rm target — what a removal
// must refuse on, or with --force sever. Every slice is [] not null in JSON,
// so a consumer indexes without a nil check.
type References struct {
	Deps     []TaskDep   `json:"deps"`      // task dep edges naming a target task, archived tasks' included
	Links    []LinkRef   `json:"links"`     // live [[id]] links in any body
	Members  []MemberRef `json:"members"`   // tasks filed under a target epic, archived ones included
	EpicDeps []DepEdge   `json:"epic_deps"` // epic dep edges naming a target epic
	// Followers are the tasks whose dates follow a target epic's day (their
	// `follows` names it) — a second pointer from task to epic, severed like
	// membership: the pointer is dropped, the dates stay where they are.
	Followers []MemberRef `json:"followers"`
	// Successors are the epics declaring a target epic as what opens after
	// them (their `successor` field, v12) — From the declarer, To the target.
	Successors []DepEdge `json:"successors"`
}

func newReferences() References {
	return References{Deps: []TaskDep{}, Links: []LinkRef{}, Members: []MemberRef{}, EpicDeps: []DepEdge{}, Followers: []MemberRef{}, Successors: []DepEdge{}}
}

// Empty reports whether nothing references the targets.
func (r References) Empty() bool {
	return len(r.Deps)+len(r.Links)+len(r.Members)+len(r.EpicDeps)+len(r.Followers)+len(r.Successors) == 0
}

// summary is the one-line human rendering the refusal message carries.
func (r References) summary() string {
	var parts []string
	var hot, archived []DepEdge
	for _, d := range r.Deps {
		if d.InArchive {
			archived = append(archived, d.DepEdge)
		} else {
			hot = append(hot, d.DepEdge)
		}
	}
	if n := len(hot); n > 0 {
		parts = append(parts, fmt.Sprintf("%d dep edge(s) from %s", n, strings.Join(uniqueFrom(hot), ", ")))
	}
	if n := len(archived); n > 0 {
		from := uniqueFrom(archived)
		named, more := CapNames(len(from))
		parts = append(parts, fmt.Sprintf("%d archived dep edge(s) from %s%s", n, strings.Join(from[:named], ", "), more))
	}
	if n := len(r.Links); n > 0 {
		bodies := make([]string, 0, n)
		seen := map[string]bool{}
		for _, l := range r.Links {
			if !seen[l.From] {
				seen[l.From] = true
				bodies = append(bodies, core.BodyPath(l.From))
			}
		}
		parts = append(parts, fmt.Sprintf("%d [[link]](s) in %s", n, strings.Join(bodies, ", ")))
	}
	parts = append(parts, memberParts(r.Members, "member(s)")...)
	if n := len(r.EpicDeps); n > 0 {
		parts = append(parts, fmt.Sprintf("%d epic dep edge(s) from %s", n, strings.Join(uniqueFrom(r.EpicDeps), ", ")))
	}
	parts = append(parts, memberParts(r.Followers, "follower(s) of its anchor")...)
	if n := len(r.Successors); n > 0 {
		parts = append(parts, fmt.Sprintf("%d successor declaration(s) from %s", n, strings.Join(uniqueFrom(r.Successors), ", ")))
	}
	return strings.Join(parts, "; ")
}

// memberParts words the tasks pointing at an epic, the board's apart from
// archive/'s. The archived ones are capped: a long-lived epic has them by the
// dozen, and details.references carries every one.
func memberParts(refs []MemberRef, what string) []string {
	hot, archived := SplitArchived(refs)
	var parts []string
	if len(hot) > 0 {
		parts = append(parts, fmt.Sprintf("%d %s: %s", len(hot), what, strings.Join(hot, ", ")))
	}
	if len(archived) > 0 {
		n, more := CapNames(len(archived))
		parts = append(parts, fmt.Sprintf("%d archived %s: %s%s", len(archived), what, strings.Join(archived[:n], ", "), more))
	}
	return parts
}

// SplitArchived is the tasks of refs, those on the board and those in archive/.
func SplitArchived(refs []MemberRef) (hot, archived []string) {
	for _, m := range refs {
		if m.InArchive {
			archived = append(archived, m.Task)
		} else {
			hot = append(hot, m.Task)
		}
	}
	return hot, archived
}

func uniqueFrom(edges []DepEdge) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range edges {
		if !seen[e.From] {
			seen[e.From] = true
			out = append(out, e.From)
		}
	}
	return out
}

// RemoveTasksReport is `furrow rm`'s result: the targets (as they were) and
// the references found — refused without Force, severed with it.
type RemoveTasksReport struct {
	DryRun     bool
	Force      bool
	Tasks      []core.Task
	References References
	Assets     AssetTransfer // what goes with the targets, and what stays because another body still shows it
}

// RemoveEpicReport is `furrow epic rm`'s result.
type RemoveEpicReport struct {
	DryRun     bool
	Force      bool
	Epic       *core.Epic
	References References
	Assets     AssetTransfer
}

// RemoveTasks deletes the named tasks — shard, body, and the assets nothing
// else still holds (asset_hold.go; the kept ones are in the report) — all-or-nothing:
// a miss removes nothing (the batch not-found shape, details.missing, with
// the archived enrichment: an archived id is not removable, unarchive it
// first). Duplicates collapse. References among the targets themselves do not
// count (removing a chain in one call is fine).
//
// The deps of the tasks in archive/ count beside the board's, for RemoveEpic's
// reason: an `unarchive` would bring back a task waiting on one that is gone,
// which lint calls dep-missing. So an archive/ that cannot be read refuses the
// removal here too.
//
// The removal is one write (whole). The shards go first, so a removal that
// stopped after them had no task left for the same command to name: the
// re-run was refused, and the bodies and assets stayed for good. What it severs
// in archive/ is RemoveEpic's exception to that.
func (a *App) RemoveTasks(ids []string, o RemoveOpts) (*RemoveTasksReport, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	var targets []core.Task
	var missing []string
	targetSet := map[string]bool{}
	for _, id := range ids {
		id = idx.ResolveID(id)
		if targetSet[id] || slices.Contains(missing, id) {
			continue
		}
		t, i := idx.Find(id)
		if i < 0 {
			missing = append(missing, id)
			continue
		}
		targetSet[id] = true
		targets = append(targets, *t)
	}
	if len(missing) > 0 {
		return nil, a.batchMissingErr(missing, len(targets)+len(missing), "removed")
	}

	linkRe := core.LinkPattern(a.Cfg.IDPrefix)
	refs, arc, arcIdx, err := a.referencesTo(idx, targetSet, linkRe)
	if err != nil {
		return nil, err
	}

	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	plan, err := planAssets(a.Store, targetSet, remainingIDs(idx, epics, targetSet))
	if err != nil {
		return nil, err
	}
	rep := &RemoveTasksReport{DryRun: !o.Apply, Force: o.Force, Tasks: targets, References: refs, Assets: newAssetTransfer()}
	rep.Assets.Deleted, rep.Assets.Kept = plan.outcome()
	if !refs.Empty() && !o.Force {
		return nil, referencedErr(strings.Join(ids, ","), refs)
	}
	if err := a.refuseUnwritable(idx, arc, arcIdx); err != nil {
		return nil, err
	}
	if !o.Apply {
		return rep, nil
	}

	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if targetSet[t.ID] {
			continue
		}
		t.Deps = without(t.Deps, targetSet)
	}
	for id := range targetSet {
		idx.Remove(id)
	}
	err = a.whole(func() (err error) {
		if err := a.saveIndex(idx); err != nil {
			return err
		}
		if arc != nil {
			for i := range arcIdx.Tasks {
				arcIdx.Tasks[i].Deps = without(arcIdx.Tasks[i].Deps, targetSet)
			}
			if err := arc.Save(arcIdx); err != nil {
				return err
			}
		}
		if err := a.unlinkBodies(refs.Links, linkRe, targetSet); err != nil {
			return err
		}
		for _, t := range targets {
			if err := a.deleteBody(t.ID); err != nil {
				return err
			}
		}
		rep.Assets.Deleted, rep.Assets.Kept, err = reapAssets(a.Store, plan)
		return err
	})
	if err != nil {
		return nil, err
	}
	return rep, nil
}

// referencesTo is everything that points at the tasks in targets from outside
// them: what a removal refuses on. arc and arcIdx are archive/ where it holds a
// dep on one of them to sever, nil otherwise.
func (a *App) referencesTo(idx *core.Index, targets map[string]bool, linkRe *regexp.Regexp) (refs References, arc *fsstore.Store, arcIdx *core.Index, err error) {
	refs = newReferences()
	for i := range idx.Tasks {
		if t := &idx.Tasks[i]; !targets[t.ID] {
			refs.addDepsOf(t, targets, false)
		}
	}
	if a.Dir != "" {
		if arc, arcIdx, err = a.archiveLoad(); err != nil {
			return refs, nil, nil, err
		}
		onBoard := len(refs.Deps)
		for i := range arcIdx.Tasks {
			refs.addDepsOf(&arcIdx.Tasks[i], targets, true)
		}
		if len(refs.Deps) == onBoard {
			arc = nil
		}
	}
	refs.Links, err = a.linksInto(targets, linkRe)
	return refs, arc, arcIdx, err
}

// RemoveEpic deletes one epic — shard, body, and the assets nothing else still
// holds — resolving ref more strictly than the other epic commands
// (resolveEpicToRemove). Its references are its members (the `epic` field of each), the followers of its day (the
// `follows` field of each), the epics whose deps name it, the epics declaring it
// as their successor, and the live [[e-id]] links in the board's other bodies. A
// link in an archived body does not count: `lint` reports it (dangling-link)
// once an `unarchive` brings the body back.
//
// Members and followers count in archive/ too: that finished work is what the
// epic's goal and body are the record of, and an `unarchive` would bring back a
// task naming an epic that is gone. So an archive/ that cannot be read refuses
// the removal.
//
// What the removal writes on the board is one write (whole), for
// RemoveTasks' reason: the epic's shard gone and its body not is a state the
// same command cannot finish. archive/ is another store, which no record
// covers; its members are severed first, and that is not undone with the
// rest: the re-run finds them severed and removes the epic.
func (a *App) RemoveEpic(ref string, o RemoveOpts) (*RemoveEpicReport, error) {
	e, err := a.resolveEpicToRemove(ref)
	if err != nil {
		return nil, a.epicSubjectMiss(ref, taskUse{cmd: "rm"}, err)
	}
	id := e.ID
	// The removal deletes the epic's shard and rewrites the epics that point
	// at it: refused, ahead of the members it severs first, on a store where
	// every write of an epic is.
	if err := a.checkEpicIDs(); err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	targetSet := map[string]bool{id: true}
	refs := newReferences()
	refs.addTasksOf(id, idx, false)
	var arc *fsstore.Store // nil when there is nothing in archive/ to sever
	var arcIdx *core.Index
	if a.Dir != "" {
		if arc, arcIdx, err = a.archiveLoad(); err != nil {
			return nil, err
		}
		if !refs.addTasksOf(id, arcIdx, true) {
			arc = nil
		}
	}
	for i := range epics {
		if epics[i].ID == id {
			continue
		}
		if slices.Contains(epics[i].Deps, id) {
			refs.EpicDeps = append(refs.EpicDeps, DepEdge{From: epics[i].ID, To: id})
		}
		if epics[i].Successor == id {
			refs.Successors = append(refs.Successors, DepEdge{From: epics[i].ID, To: id})
		}
	}
	linkRe := core.LinkPattern(a.Cfg.EpicIDPrefix)
	links, err := a.linksInto(targetSet, linkRe)
	if err != nil {
		return nil, err
	}
	refs.Links = links

	plan, err := planAssets(a.Store, targetSet, remainingIDs(idx, epics, targetSet))
	if err != nil {
		return nil, err
	}
	rep := &RemoveEpicReport{DryRun: !o.Apply, Force: o.Force, Epic: e, References: refs, Assets: newAssetTransfer()}
	rep.Assets.Deleted, rep.Assets.Kept = plan.outcome()
	if !refs.Empty() && !o.Force {
		return nil, referencedErr(id, refs)
	}
	if err := a.refuseUnwritable(idx, arc, arcIdx); err != nil {
		return nil, err
	}
	if !o.Apply {
		return rep, nil
	}

	severTasksOf(id, idx)
	err = a.whole(func() (err error) {
		if err := a.saveIndex(idx); err != nil {
			return err
		}
		if arc != nil {
			severTasksOf(id, arcIdx)
			if err := arc.Save(arcIdx); err != nil {
				return err
			}
		}
		for i := range epics {
			e := &epics[i]
			if e.ID == id || (!slices.Contains(e.Deps, id) && e.Successor != id) {
				continue
			}
			e.Deps = without(e.Deps, targetSet)
			if e.Successor == id {
				e.Successor = ""
			}
			if err := a.saveEpic(e); err != nil {
				return err
			}
		}
		if err := a.unlinkBodies(refs.Links, linkRe, targetSet); err != nil {
			return err
		}
		if err := a.Store.DeleteEpic(id); err != nil {
			return err
		}
		if err := a.deleteBody(id); err != nil {
			return err
		}
		rep.Assets.Deleted, rep.Assets.Kept, err = reapAssets(a.Store, plan)
		return err
	})
	if err != nil {
		return nil, err
	}
	return rep, nil
}

// resolveEpicToRemove is resolveEpicRecord for the removal, which takes a title
// only when no other epic's title holds it, open or closed. ResolveEpic goes on to
// the next epic that fits once the first is gone, so `epic rm inbox --yes` run a
// second time deleted another epic.
func (a *App) resolveEpicToRemove(ref string) (*core.Epic, error) {
	epics, err := a.Store.LoadEpics()
	if err != nil {
		return nil, err
	}
	id, err := a.resolveEpicIn(ref, epics)
	if err != nil {
		return nil, err
	}
	lower := strings.ToLower(ref)
	if !strings.HasPrefix(strings.ToLower(id), lower) { // named by its title
		hits := []string{id}
		for i := range epics {
			if e := &epics[i]; e.ID != id && strings.Contains(strings.ToLower(e.Title), lower) {
				hits = append(hits, e.ID)
			}
		}
		if len(hits) > 1 {
			ce := epicAmbiguous(ref, hits)
			ce.Msg += " — a removal takes a title only when no other epic's title holds it, open or closed: name the epic by id"
			return nil, ce
		}
	}
	return findEpic(epics, id), nil
}

// addDepsOf records the deps of t that name a target. archived says which store
// t is in.
func (r *References) addDepsOf(t *core.Task, targets map[string]bool, archived bool) {
	for _, dep := range t.Deps {
		if targets[dep] {
			r.Deps = append(r.Deps, TaskDep{DepEdge: DepEdge{From: t.ID, To: dep}, InArchive: archived})
		}
	}
}

// addTasksOf records the tasks of idx that point at epic id, and reports
// whether there was one. archived says which store idx is.
func (r *References) addTasksOf(id string, idx *core.Index, archived bool) (found bool) {
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		ref := MemberRef{Task: t.ID, Epic: id, InArchive: archived}
		if t.Epic == id {
			r.Members, found = append(r.Members, ref), true
		}
		if t.Follows == id {
			r.Followers, found = append(r.Followers, ref), true
		}
	}
	return found
}

// severTasksOf drops what addTasksOf records.
func severTasksOf(id string, idx *core.Index) {
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		if t.Epic == id {
			t.Epic = ""
		}
		if t.Follows == id {
			t.Follows = ""
		}
	}
}

// linksInto scans every body but the targets' own for live [[id]] links naming
// a target — the reverse of Backlinks, over BOTH entity kinds' bodies (the
// shared bodies/ dir holds task and epic prose alike). Sorted by body id, then
// by target, so the report is stable.
func (a *App) linksInto(targetSet map[string]bool, re *regexp.Regexp) ([]LinkRef, error) {
	bodyIDs, err := a.Store.ListBodyIDs()
	if err != nil {
		return nil, err
	}
	out := []LinkRef{}
	for _, bid := range bodyIDs {
		if targetSet[bid] {
			continue
		}
		body, err := a.Store.LoadBody(bid)
		if err != nil {
			return nil, err
		}
		var hits []string
		for _, ref := range core.ExtractLinks(body, re) {
			if targetSet[ref] {
				hits = append(hits, ref)
			}
		}
		sort.Strings(hits)
		for _, ref := range hits {
			out = append(out, LinkRef{From: bid, To: ref})
		}
	}
	return out, nil
}

// unlinkBodies rewrites each linking body once, de-linking every [[id]] that
// names a target. Goes through saveBody so the edit rides the body journal
// (autocommit / a plain sync publish it).
func (a *App) unlinkBodies(links []LinkRef, re *regexp.Regexp, targetSet map[string]bool) error {
	done := map[string]bool{}
	for _, l := range links {
		if done[l.From] {
			continue
		}
		done[l.From] = true
		body, err := a.Store.LoadBody(l.From)
		if err != nil {
			return err
		}
		text, n := core.UnlinkIDs(body, re, targetSet)
		if n == 0 {
			continue
		}
		if err := a.saveBody(l.From, text); err != nil {
			return err
		}
	}
	return nil
}

// referencedErr is the refusal: exit 2, kind `referenced`, every reference in
// details.references (the same object the report carries), and the escape
// named — --force, or dropping the references by hand first.
func referencedErr(subject string, refs References) *core.Error {
	return &core.Error{
		Code:    core.CodeValidation,
		Kind:    core.KindReferenced,
		Subject: subject,
		Msg: fmt.Sprintf("still referenced — %s; drop the references first, or pass --force to sever them "+
			"(dep edges dropped, [[links]] de-linked to the bare id, members unfiled, followers unpointed — their dates stay)", refs.summary()),
		Details: map[string]any{"references": refs},
	}
}

func without(set []string, drop map[string]bool) []string {
	out := make([]string, 0, len(set))
	for _, s := range set {
		if !drop[s] {
			out = append(out, s)
		}
	}
	return out
}
