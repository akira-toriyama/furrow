// What a pull does about a body both sides wrote. git merges bodies by itself,
// line by line, and keeps both sides' lines where they touch (`merge=union`,
// which `furrow init` sets and no sync changes: older furrows and plain git
// pull the same board). A line is the wrong grain for the two writes furrow
// makes most:
//
//   - `set --title` rewrites the title line, and a `note` on the other side
//     adds its text right below a body that is only that line. The two touch,
//     so git kept the old title line beside the new one, and the heading no
//     longer followed the shard's title (`furrow set --help` promises it does).
//   - two notes each add a blank line and their text at the end. git writes
//     what the two additions begin with once, so the blank line between them
//     was gone and Markdown read two notes as one paragraph (`furrow note
//     --help` promises a block of its own).
//
// Both are one side whose WHOLE change is a new title line, text after the
// end, or the two together. Such a change says where it goes on any body, so
// it is written onto the other side's body as it was made (mergeBody), which
// is what a merge of the two means. Every other meeting of two writes is left
// as git merged it: both versions of a section both rewrote, and a line one
// side removed beside the other's note (`furrow edit --help`).
//
// The rewrite runs once the rebase has gone through, on the three versions the
// pull's record names (sync_unfinished.go), and the record stands until it is
// done: a sync killed in between leaves it, and the next writer in this
// checkout does the rewrite before it reads the board (settlePullOf). A custom
// merge driver would do it inside the rebase, and needs a `git config` in every
// checkout, which a board that plain git also pulls cannot ask for.

package app

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
)

// bodyChange is what one side did to a body since the two sides last met,
// when that is all it did: gave the title line another text, wrote more after
// the last line, or both.
type bodyChange struct {
	// title is the side's title line, "" when it kept the one it had.
	title string
	// text is what the side wrote after the body's last line, with the line
	// breaks that close it, "" for none; gap is the line breaks it left
	// between that line and the text.
	gap, text string
}

// changeOf reads side as base with a bodyChange made to it. ok is false when
// side differs from base in any other way, and when it does not differ.
//
// Text after the end counts only as a paragraph of its own, behind a blank
// line: `note` writes it so. A line added straight below the last one goes on
// with that paragraph, and belongs where its author put it.
func changeOf(base, side string) (c bodyChange, ok bool) {
	plain := side
	if at, was := core.TitleLine(base); at >= 0 {
		if i, now := core.TitleLine(side); i == at && now != was {
			c.title = now
			plain, _ = retitleHeading(side, strings.TrimPrefix(was, "# "))
		}
	}
	end := strings.TrimRight(base, "\r\n")
	rest, found := strings.CutPrefix(plain, end)
	if !found {
		return bodyChange{}, false
	}
	c.text = strings.TrimLeft(rest, "\r\n")
	if c.text == "" {
		// Nothing after the last line: the title alone, with the body's
		// closing line breaks as they were.
		return c, c.title != "" && rest == base[len(end):]
	}
	c.gap = rest[:len(rest)-len(c.text)]
	if strings.TrimSpace(c.text) == "" || end != "" && strings.Count(c.gap, "\n") < 2 {
		return bodyChange{}, false
	}
	return c, true
}

// onto is other, the body the other side has, with c made to it. base is the
// body the two sides share.
//
// ok is false when other's title line is neither the shared one nor c's: the
// other side gave the heading a text of its own, and which one stands is not
// for a merge to say.
func (c bodyChange) onto(base, other string) (merged string, ok bool) {
	merged = other
	if c.title != "" {
		_, was := core.TitleLine(base)
		switch _, has := core.TitleLine(other); has {
		case c.title:
		case was:
			merged, _ = retitleHeading(other, strings.TrimPrefix(c.title, "# "))
		default:
			return "", false
		}
	}
	if c.text == "" {
		return merged, true
	}
	end, gap := strings.TrimRight(merged, "\r\n"), c.gap
	switch {
	case end == "":
		gap = ""
	case strings.Count(gap, "\n") < 2: // the shared body was empty, and this one is not
		eol := core.BodyEOL(merged)
		gap = eol + eol
	}
	return end + gap + c.text, true
}

// begins reports whether text begins with the whole of part, line for line.
func begins(text, part string) bool {
	part = strings.TrimRight(part, "\r\n")
	rest, found := strings.CutPrefix(text, part)
	return found && (rest == "" || rest[0] == '\n' || rest[0] == '\r')
}

// mergeBody is the body two sides wrote since base, when one side's whole
// change is a bodyChange: the other side's body with that change made to it.
// With both sides so, upstream's text comes first, which is the order the two
// were published in and the one git's own merge has.
//
// A side whose added text is all there, in the same place, on the other side
// adds nothing: two clones that wrote the same note have written it once, as
// git has it for any change the two sides share.
//
// replaced is base's title line when the merged body has another: the one
// line of base's that the merge is meant to lose (keepsEveryLine).
//
// ok is false for every other pair, and for one where a side did not change
// the body or both hold the same text.
func mergeBody(base, upstream, local string) (merged, replaced string, ok bool) {
	if upstream == local || upstream == base || local == base {
		return "", "", false
	}
	mine, plain := changeOf(base, local)
	theirs, plainToo := changeOf(base, upstream)
	switch {
	case plain && plainToo && begins(theirs.text, mine.text):
		mine.gap, mine.text = "", ""
		merged, ok = mine.onto(base, upstream)
	case plain && plainToo && begins(mine.text, theirs.text):
		theirs.gap, theirs.text = "", ""
		merged, ok = theirs.onto(base, local)
	case plain:
		merged, ok = mine.onto(base, upstream)
	case plainToo:
		merged, ok = theirs.onto(base, local)
	}
	if !ok {
		return "", "", false
	}
	if _, was := core.TitleLine(base); was != "" {
		if _, now := core.TitleLine(merged); now != was {
			replaced = was
		}
	}
	return merged, replaced, true
}

// keepsEveryLine reports whether merged holds every line of text current
// holds, as often as current does. replaced, when not "", is the one line
// current may hold once more: the title line a retitle took the place of.
//
// It is the rewrite's last check, on the body as it stands when the rewrite
// would land. mergeBody answers from the three versions the pull began with,
// and the body may hold more than those by then: the link the resolver wrote
// for a file both sides attached under one name (keepAssetTwice), a line one
// side removed and git kept beside the other's note, or, after a sync that was
// killed, whatever was written since. A body with a line the rewrite would
// lose is left as it is.
func keepsEveryLine(current, merged, replaced string) bool {
	left := map[string]int{}
	for line := range strings.SplitSeq(merged, "\n") {
		if strings.TrimSpace(line) != "" {
			left[line]++
		}
	}
	if replaced != "" {
		left[replaced]++
	}
	for line := range strings.SplitSeq(current, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if left[line] == 0 {
			return false
		}
		left[line]--
	}
	return true
}

// sameParagraphs reports whether two bodies hold the same lines of text in
// the same order, with a blank line between two of them in one wherever the
// other has one. How many blank lines stand there, and how the body begins
// and ends, is not compared: Markdown reads the two alike, and the bytes are
// then git's to choose. mergeBody writes one side's blank lines as that side had them, which
// is not always what a merge git made without a conflict holds.
func sameParagraphs(a, b string) bool {
	next := func(lines []string, i int) (at int, apart bool) {
		for ; i < len(lines) && strings.TrimSpace(lines[i]) == ""; i++ {
			apart = true
		}
		return i, apart
	}
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i, j, first := 0, 0, true; ; i, j, first = i+1, j+1, false {
		var gapX, gapY bool
		i, gapX = next(x, i)
		j, gapY = next(y, j)
		if i == len(x) || j == len(y) {
			return i == len(x) && j == len(y)
		}
		if x[i] != y[j] || gapX != gapY && !first {
			return false
		}
	}
}

// mergeBodies rewrites the bodies that a pull which went through left as
// git's line-wise merge has them where mergeBody has other paragraphs
// (sameParagraphs), and returns their ids, sorted. start is the pull: the
// commit this checkout was on and the upstream it replayed that onto. fork is
// the commit the two share, "" for the caller that has not asked git.
//
// A body is rewritten only where HEAD and the working tree hold the same
// text: an uncommitted change is its author's, and the rewrite would publish
// it or lose it. The one such body it takes is the one that already reads as
// the rewrite would leave it, which a sync killed between the write and its
// commit left behind: it is in the ids again, so that the caller records it as
// furrow's write.
//
// With nothing to rewrite it costs one git process, and none when either side
// has no commit of its own.
func (a *App) mergeBodies(ctx context.Context, r *gitrepo.Repo, start gitrepo.PullStart, fork string) (ids []string, err error) {
	if a.Writable() != nil {
		return nil, nil // a board this furrow does not write takes no merge from it either
	}
	if fork == "" {
		fork = r.MergeBase(ctx, start.Head, start.Onto)
	}
	// start.Released is the commit under the one a pull-only sync holds, which
	// has no body in it (hold).
	if fork == "" || fork == start.Head || fork == start.Onto || fork == start.Released {
		return nil, nil
	}
	spec := r.DirSpec()
	prefix := specJoin(spec, "bodies/")
	both, err := r.ChangedOnBoth(ctx, fork, start.Onto, start.Head, strings.TrimSuffix(prefix, "/"))
	if err != nil {
		return nil, err
	}
	type meeting struct {
		id, path string
		at       gitrepo.BothChanged
	}
	var meets []meeting
	var names, paths []string
	for _, c := range both {
		name, body := strings.CutPrefix(c.Path, prefix)
		id, md := strings.CutSuffix(name, ".md")
		if !body || !md || id == "" || strings.Contains(id, "/") {
			continue // an attached file, which no line-wise merge touches
		}
		meets = append(meets, meeting{id: id, path: c.Path, at: c})
		names = append(names, c.Fork, c.Ours, c.Theirs, "HEAD:"+c.Path)
		paths = append(paths, c.Path)
	}
	if len(meets) == 0 {
		return nil, nil
	}
	texts := r.Blobs(ctx, names)
	var head, now map[string]string
	for _, m := range meets {
		base, upstream, local, current := texts[m.at.Fork], texts[m.at.Ours], texts[m.at.Theirs], texts["HEAD:"+m.path]
		if base == nil || upstream == nil || local == nil || current == nil {
			continue // unread, or no body at HEAD any more
		}
		merged, replaced, ok := mergeBody(string(base), string(upstream), string(local))
		if !ok {
			continue
		}
		if head == nil {
			if head, err = r.BlobsAt(ctx, "HEAD", paths...); err != nil {
				return ids, err
			}
			now = r.WorktreeBlobs(ctx, paths...)
		}
		switch {
		case head[m.path] == "" || now[m.path] == "":
		case head[m.path] != now[m.path]:
			if onDisk, lerr := a.Store.LoadBody(m.id); lerr == nil && onDisk == merged {
				a.settleBodyTouched(m.id, bodyState{exists: true, content: merged})
				ids = append(ids, m.id)
			}
		case sameParagraphs(string(current), merged) || !keepsEveryLine(string(current), merged, replaced):
		default:
			if err := a.saveBody(m.id, merged); err != nil {
				return ids, err
			}
			ids = append(ids, m.id)
		}
	}
	sort.Strings(ids)
	return ids, ctx.Err()
}

// mergePulledBodies is the pull's last step before its record goes (rebase):
// the bodies both sides wrote, rewritten where git's merge ran two writes into
// each other (mergeBodies), and published with what the pull replayed.
// A plain sync commits them, under its own message; a pull-only sync commits
// nothing, and leaves them as it leaves every write of this checkout,
// recorded as furrow's for the plain sync that follows.
//
// An error leaves the pull's record where it is, and the bodies it has
// written recorded: the next writer looks again, and the next sync commits
// them.
func (s *syncRun) mergePulledBodies(start gitrepo.PullStart) error {
	a, ctx := s.a, s.ctx
	ids, err := a.mergeBodies(ctx, s.r, start, s.fork)
	if len(ids) == 0 {
		return err
	}
	paths := make([]string, len(ids))
	for i, id := range ids {
		paths[i] = specJoin(s.spec, core.BodyPath(id))
	}
	if err == nil && !s.pullOnly {
		message := DefaultSyncMessage + "\n\n" + syncTrailer(ctx, a.As, s.r.Toplevel())
		commit := func() error { return s.r.Commit(ctx, message, paths...) }
		switch err = retryTransient(commit, s.sleep, defaultConcurrentWait, s.r.Toplevel()); {
		case errors.Is(err, gitrepo.ErrNothingToCommit):
			err = nil // a co-writer's commit took them
		case err == nil:
			s.p.Committed = true
			s.p.CommittedBodies = appendUnique(s.p.CommittedBodies, ids...)
			sort.Strings(s.p.CommittedBodies)
		}
		if err == nil {
			for _, id := range ids {
				delete(a.bodiesTouched, id)
			}
		}
	}
	a.JournalTouchedBodies(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	left := ""
	if s.pullOnly {
		left = "The rewrite is not committed, as nothing a --pull-only sync does is: a plain `furrow sync` publishes it"
	}
	a.note("%s", mergedBodiesNote(ids, left))
	return nil
}

// mergeBodiesLeft is mergeBodies for a pull whose record outlived it with
// every file in place (settlePullOf): the rebase went through, and the sync
// that ran it was killed, or failed, before it had looked at the bodies. The
// writer that holds the board lock next does that here, before it reads the
// board, and records the bodies as furrow's writes; the next sync commits
// them. whose names the sync, as settlePullOf does.
//
// A record whose pull did not happen — the branch is where it was, or has
// not got upstream's tip — has no merge to look at. Nothing here stops the
// writer: a body that is not rewritten reads as it did before there was a
// rewrite.
func (a *App) mergeBodiesLeft(ctx context.Context, r *gitrepo.Repo, start gitrepo.PullStart, whose string) {
	head := r.Head(ctx)
	if head == "" || head == start.Head || head == start.Released || r.MergeBase(ctx, head, start.Onto) != start.Onto {
		return
	}
	ids, err := a.mergeBodies(ctx, r, start, "")
	if len(ids) > 0 {
		a.JournalTouchedBodies(ctx)
		a.note("%s stopped after its pull, before it had looked at the bodies both sides wrote: %s", whose,
			mergedBodiesNote(ids, "The rewrite is not committed: the next `furrow sync` publishes it"))
	}
	if err != nil {
		a.note("%s stopped after its pull, and the bodies both sides wrote could not be looked at in its place (%v): "+
			"they stay as git's line-by-line merge left them", whose, err)
	}
}

// mergedBodiesNote discloses the rewrite, a write nobody typed. left is the
// sentence for a rewrite that is not committed, "" for one that is.
func mergedBodiesNote(ids []string, left string) string {
	s := "both sides had written " + plural(len(ids), "the body of ", "the bodies of ") + strings.Join(ids, ", ") +
		", and git's line-by-line merge left an old title line beside the new one or ran two notes into one paragraph: " +
		"sync rewrote " + plural(len(ids), "it", "them") + " as one side's body with the other's title and added text, and removed no other line"
	if left != "" {
		s += ". " + left
	}
	return s
}
