// The way out of a stop the resolver could not settle, said as the commands
// to type. A message that said "resolve the paths by hand (pull, fix, commit)"
// named none, and for the stops below no furrow command a reader would guess
// worked: the rebase kept stopping at the same local commit (t-h455).
// settledWhole is what makes these steps end the stop; each sentence here
// brings this checkout's tip to what that rule accepts.

package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
)

// boardSpot is where a commit holds a task or an epic.
type boardSpot int

const (
	spotNowhere  boardSpot = iota
	spotTask               // tasks/<id>.json
	spotEpic               // epics/<id>.json
	spotArchived           // archive/tasks/<id>.json
)

// spotPaths are the shard paths that tell an id's boardSpot, in spotOf's order.
func spotPaths(spec, id string) []string {
	return []string{
		specJoin(spec, core.TaskPath(id)),
		specJoin(spec, core.EpicPath(id)),
		specJoin(spec, "archive/"+core.TaskPath(id)),
	}
}

func spotOf(blobs map[string]string, spec, id string) boardSpot {
	for i, p := range spotPaths(spec, id) {
		if blobs[p] != "" {
			return boardSpot(i + 1)
		}
	}
	return spotNowhere
}

// ownerOf returns the id a board file is filed under — the shard and the body
// of a task or an epic, in the board or its archive/ — or "" for another file.
func ownerOf(spec, path string) string {
	rel, ok := underSpec(spec, path)
	if !ok {
		return ""
	}
	dir, file, found := strings.Cut(strings.TrimPrefix(rel, "archive/"), "/")
	if !found || strings.Contains(file, "/") {
		return ""
	}
	switch dir {
	case "tasks", "epics":
		id, ok := strings.CutSuffix(file, ".json")
		if ok {
			return id
		}
	case "bodies":
		id, ok := strings.CutSuffix(file, ".md")
		if ok {
			return id
		}
	}
	return ""
}

// ownedBy says whether a board file belongs to id: its shard, its body, or a
// file attached to it (bodies/assets/<id>-…), in the board or its archive/.
func ownedBy(spec, path, id string) bool {
	return ownerOf(spec, path) == id || strings.HasPrefix(attachedName(spec, path), id+"-")
}

// mayOwn lists the ids a board file may belong to (ownedBy). The name of an
// attached file does not say where its id ends ("t-k3m9p-before-after.png"), so
// every reading of it is there. At most one of them is an id the board has: no
// id is another's "<id>-" prefix (assetOwnerIn).
func mayOwn(spec, path string) []string {
	if id := ownerOf(spec, path); id != "" {
		return []string{id}
	}
	var ids []string
	name := attachedName(spec, path)
	for i, r := range name {
		if r == '-' && i > 0 {
			ids = append(ids, name[:i])
		}
	}
	return ids
}

// wayOut words the steps for the conflicts that are no dispute over a shard's
// fields (those have their own sentences): a file one side deleted and the
// other changed, an attached file both changed, config.toml, and whatever is
// left. Each backticked command runs as it stands, with the real toplevel,
// paths and ids. "" when cs holds no such conflict.
//
// For a deleted file the step puts this checkout where UPSTREAM is — remove
// what it removed, archive what it archived, bring back what it still has —
// because that is the one direction a command here can take: nothing run in
// this checkout changes what upstream holds. The operator's own intent is
// redone after the sync, on a board that has both sides' work.
//
// It reads this checkout's side and @{u}, so it is called after the rebase was
// aborted. That side is localSide's: in the HEAD of a pull-only sync, which
// commits only what upstream changed too (hold), a removed task still has its
// body and an archived one is in no archive/. Steps read from there restored
// the shard alone, and the next plain sync published the body's removal.
func (s *syncRun) wayOut(cs []shardConflict) string {
	top := core.ShellQuote(s.r.Toplevel())
	config := specJoin(s.spec, "config.toml")
	var gone, attached, other []string
	hasConfig := false
	ids := map[string]bool{}
	for _, c := range cs {
		switch {
		case len(c.Fields) > 0:
		case c.Gone != goneNeither:
			gone = append(gone, c.Path)
			for _, id := range mayOwn(s.spec, c.Path) {
				ids[id] = true
			}
		case c.Path == config:
			hasConfig = true
		case attachedName(s.spec, c.Path) != "":
			attached = append(attached, c.Path)
		default:
			other = append(other, c.Path)
		}
	}

	var probe []string
	for id := range ids {
		probe = append(probe, spotPaths(s.spec, id)...)
	}
	fork, mine := s.sides()
	here := s.r.TreeBlobs(s.ctx, mine, probe...)
	theirs := s.r.TreeBlobs(s.ctx, "@{upstream}", probe...)
	var remove, removeEpic, archive, unarchive, restore []string
	settled := map[string]bool{}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	for _, id := range sorted {
		switch h, u := spotOf(here, s.spec, id), spotOf(theirs, s.spec, id); {
		case h == spotTask && u == spotNowhere:
			remove = append(remove, id)
		case h == spotEpic && u == spotNowhere:
			removeEpic = append(removeEpic, id)
		case h == spotTask && u == spotArchived:
			archive = append(archive, id)
		case h == spotArchived && u == spotTask:
			unarchive = append(unarchive, id)
		case h == spotNowhere && u != spotNowhere:
			restore = append(restore, id)
		default:
			continue
		}
		settled[id] = true
	}
	// A deleted file no step above covers — one filed under no id, or under one
	// the two sides hold in a way no command moves between — is left to git.
	for _, p := range gone {
		covered := false
		for id := range settled {
			covered = covered || ownedBy(s.spec, p, id)
		}
		if !covered {
			other = append(other, p)
		}
	}

	var steps []string
	if len(remove) > 0 {
		steps = append(steps, fmt.Sprintf("Upstream removed %s, which this checkout wrote to: remove %s here too with `furrow rm %s --yes` "+
			"(what was written here goes with %s).", strings.Join(remove, ", "), itOrThem(len(remove)), strings.Join(remove, " "), itOrThem(len(remove))))
	}
	for _, id := range removeEpic {
		steps = append(steps, fmt.Sprintf("Upstream removed %s, which this checkout wrote to: remove it here too with `furrow epic rm %s --yes`.", id, id))
	}
	if len(archive) > 0 {
		steps = append(steps, fmt.Sprintf("Upstream archived %s, which this checkout wrote to: archive %s here too with `furrow archive %s --yes` "+
			"(only a task in the done lane goes: `furrow done %s` first where it is open here).",
			strings.Join(archive, ", "), itOrThem(len(archive)), strings.Join(archive, " "), strings.Join(archive, " ")))
	}
	if len(unarchive) > 0 {
		steps = append(steps, fmt.Sprintf("This checkout archived %s, which upstream wrote to: bring %s back with `furrow unarchive %s`.",
			strings.Join(unarchive, ", "), itOrThem(len(unarchive)), strings.Join(unarchive, " ")))
	}
	if len(restore) > 0 {
		// Every file of the task upstream has and this checkout does not: the
		// removal took the body and the attached files too, and a stop names
		// only the ones upstream changed. Into the working tree alone: a body
		// that is new there is one a plain sync commits, and one added to the
		// index is left pending as an edit (partitionSync).
		//
		// A pull-only sync commits no such file, and git begins no rebase over an
		// untracked one, so what upstream added since the two sides parted is left
		// out for it: the pull that follows brings that.
		arrives := map[string]bool{}
		if s.pullOnly && fork != "" {
			for _, ch := range s.r.ChangedFiles(s.ctx, fork, "@{upstream}", s.spec) {
				arrives[ch.Path] = ch.Status == 'A'
			}
		}
		var files []string
		for _, ch := range s.r.ChangedFiles(s.ctx, mine, "@{upstream}", s.spec) {
			for _, id := range restore {
				if ch.Status == 'A' && !arrives[ch.Path] && ownedBy(s.spec, ch.Path, id) {
					files = append(files, ch.Path)
					break
				}
			}
		}
		sort.Strings(files)
		steps = append(steps, fmt.Sprintf("This checkout removed %s, which upstream wrote to, and no furrow command brings a removed one back: "+
			"take upstream's with `git -C %s restore --source=@{u} --worktree -- %s`.", strings.Join(restore, ", "), top, shellWords(files)))
	}
	if len(attached) > 0 {
		// No furrow command writes over an attached file, so both sides did it by
		// hand, and upstream's is taken whole, as config.toml is below.
		sort.Strings(attached)
		steps = append(steps, fmt.Sprintf("Both sides changed %s: copy yours elsewhere if %s still wanted, then take upstream's "+
			"with `git -C %s checkout @{u} -- %s`.", strings.Join(attached, ", "), itIsOrTheyAre(len(attached)), top, shellWords(attached)))
	}
	if len(steps) > 0 {
		// The sync that stopped (again): after a --pull-only one, "re-run furrow
		// sync" read as the plain one, which publishes what that flag kept back.
		again := "Then re-run " + s.again() + "."
		if len(archive)+len(unarchive)+len(restore)+len(attached) > 0 {
			again = "Then re-run " + s.again() + ": it goes on from where upstream is, and what this checkout meant to do can be done again after it."
		}
		steps = append(steps, again)
	}
	if hasConfig {
		// Upstream's whole file, not its value of each key: when the two sides
		// added different keys ([meta.<key>] tables, [lint.severity] codes),
		// setting a key to upstream's value leaves the file unlike upstream's,
		// and the next sync stops on it again (t-jqty).
		steps = append(steps, fmt.Sprintf("Both sides changed the same lines of %s: `git -C %s diff HEAD @{u} -- %s` prints what differs. "+
			"Take upstream's file with `git -C %s checkout @{u} -- %s`, re-run %s, then set yours again with furrow config set.",
			config, top, shellWords([]string{config}), top, shellWords([]string{config}), s.again()))
	}
	if len(other) > 0 {
		// git begins no rebase over an uncommitted change, and a sync leaves some
		// where they are: an edited body (partitionSync), a file that is not the
		// board's. The autostash carries those across the rebase, as it does in
		// sync's own. It cannot carry the board's files (dirtyMeetsUpstream), which
		// a pull-only sync leaves uncommitted too, so a plain one goes first there.
		sort.Strings(other)
		if s.pullOnly {
			it := itOrThem(len(other))
			steps = append(steps, fmt.Sprintf("No furrow command settles %s: run `furrow sync` without --pull-only, which commits this checkout's "+
				"board files, stops on %s again before it publishes anything, and names the git command to resolve %s with.",
				strings.Join(other, ", "), it, it))
		} else {
			steps = append(steps, fmt.Sprintf("No furrow command settles %s: `git -C %s pull --rebase --autostash` stops on %s, to be resolved there; "+
				"with that rebase finished, re-run furrow sync.", strings.Join(other, ", "), top, itOrThem(len(other))))
		}
	}
	return strings.Join(steps, " ")
}

func itIsOrTheyAre(n int) string {
	if n == 1 {
		return "it is"
	}
	return "they are"
}

// shellWords joins paths as the pathspecs of one printed git command, each a
// word of it (gitrepo.Pathspec, core.ShellQuote): a board can sit in a directory
// whose name holds a space.
func shellWords(paths []string) string {
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = core.ShellQuote(gitrepo.Pathspec(p))
	}
	return strings.Join(quoted, " ")
}
