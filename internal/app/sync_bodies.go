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
// The second is the same wherever two notes go in at one place: into one
// section, or at the top (`note --section`, `note --prepend`).
//
// Both are a change that says where it goes on the other side's body: a new
// title line, text after the last line, paragraphs both sides wrote in at the
// same line. It is written there as it was made (mergeBody), which is what a
// merge of the two means. Every other meeting of two writes is left as git
// merged it: both versions of a section both rewrote, and a line one side
// removed beside the other's note (`furrow edit --help`).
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
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
)

// untitled is side with the title line base has, and the title line side had
// in its place: "" when side kept base's, or holds no title line where base
// has its own.
func untitled(base, side string) (plain, title string) {
	at, was := core.TitleLine(base)
	if i, now := core.TitleLine(side); at >= 0 && i == at && now != was {
		plain, _ = retitleHeading(side, strings.TrimPrefix(was, "# "))
		return plain, now
	}
	return side, ""
}

// appended is the text one side wrote after the body's last line, with the
// line breaks that close it; gap is the line breaks it left between that line
// and the text.
type appended struct{ gap, text string }

// appendedTo reads side as base with text written after its last line. ok is
// false when side differs from base in any other way, and when it does not
// differ.
//
// The text counts only as a paragraph of its own, behind a blank line: `note`
// writes it so. A line added straight below the last one goes on with that
// paragraph, and belongs where its author put it.
func appendedTo(base, side string) (c appended, ok bool) {
	end := strings.TrimRight(base, "\r\n")
	rest, found := strings.CutPrefix(side, end)
	if !found {
		return appended{}, false
	}
	c.text = strings.TrimLeft(rest, "\r\n")
	c.gap = rest[:len(rest)-len(c.text)]
	if strings.TrimSpace(c.text) == "" || end != "" && strings.Count(c.gap, "\n") < 2 {
		return appended{}, false
	}
	return c, true
}

// onto is other, the body the other side has, with c written after its last
// line.
func (c appended) onto(other string) string {
	end, gap := strings.TrimRight(other, "\r\n"), c.gap
	switch {
	case end == "":
		gap = ""
	case strings.Count(gap, "\n") < 2: // the shared body was empty, and this one is not
		eol := core.BodyEOL(other)
		gap = eol + eol
	}
	return end + gap + c.text
}

// begins reports whether text begins with the whole of part, line for line.
func begins(text, part string) bool {
	part = strings.TrimRight(part, "\r\n")
	rest, found := strings.CutPrefix(text, part)
	return found && (rest == "" || rest[0] == '\n' || rest[0] == '\r')
}

// insertedIn reads side as base with whole lines written in before one of its
// lines: at is that line of base (len(base) for after the last), lines what
// was written. ok is false when side differs from base in any other way.
//
// The lines count only as paragraphs of their own, with a blank line or an end
// of the body on either side: `note --section` and `note --prepend` write them
// so. Lines that go on with the paragraph above or below belong where their
// author put them.
func insertedIn(base, side []string) (at int, lines []string, ok bool) {
	blank := func(line string) bool { return strings.TrimSpace(line) == "" }
	for at < len(base) && at < len(side) && base[at] == side[at] {
		at++
	}
	after := len(base) - at // the lines of base below the ones written in
	if len(side) <= len(base) || !slices.Equal(base[at:], side[len(side)-after:]) {
		return 0, nil, false
	}
	lines = side[at : len(side)-after]
	if !slices.ContainsFunc(lines, func(line string) bool { return !blank(line) }) {
		return 0, nil, false
	}
	above := at == 0 || blank(side[at-1]) || blank(lines[0])
	below := after == 0 || blank(side[len(side)-after]) || blank(lines[len(lines)-1])
	return at, lines, above && below
}

// mergeInserted is the text of two sides that each wrote paragraphs in before
// the same line of base: base with upstream's there, then local's, a blank
// line between the two. ok is false for every other pair.
//
// It is two notes into one section, or two at the top (`note --section`,
// `note --prepend`): git's merge has both, and writes the blank line the two
// end with once.
func mergeInserted(base, upstream, local string) (merged string, ok bool) {
	blank := func(line string) bool { return strings.TrimSpace(line) == "" }
	lines := strings.Split(base, "\n")
	at, theirs, ok := insertedIn(lines, strings.Split(upstream, "\n"))
	if !ok {
		return "", false
	}
	there, mine, ok := insertedIn(lines, strings.Split(local, "\n"))
	if !ok || there != at {
		return "", false
	}
	out := slices.Concat(lines[:at], theirs)
	switch last, first := blank(theirs[len(theirs)-1]), blank(mine[0]); {
	case last && first:
		mine = mine[1:]
	case !last && !first:
		out = append(out, strings.TrimSuffix(core.BodyEOL(base), "\n")) // "", or the "\r" of a CRLF body
	}
	return strings.Join(slices.Concat(out, mine, lines[at:]), "\n"), true
}

// mergeText is mergeBody for three texts under one title line, no two alike.
func mergeText(base, upstream, local string) (merged string, ok bool) {
	mine, end := appendedTo(base, local)
	theirs, endToo := appendedTo(base, upstream)
	switch {
	case end && endToo && begins(theirs.text, mine.text):
		return upstream, true
	case end && endToo && begins(mine.text, theirs.text):
		return local, true
	case end:
		return mine.onto(upstream), true
	case endToo:
		return theirs.onto(local), true
	}
	return mergeInserted(base, upstream, local)
}

// mergeBody is the body two sides wrote since base, when what one of them did
// says where it goes on the other's body:
//
//   - a new title line goes onto whatever the other side wrote, as long as
//     that side kept the title line the two shared, or wrote the same one;
//   - text after the last line goes after the other side's last line. With
//     both sides so, upstream's text comes first, which is the order the two
//     were published in and the one git's own merge has;
//   - paragraphs both sides wrote in before the same line stand there one
//     after the other, upstream's first (mergeInserted).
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
	theirs, title := untitled(base, upstream)
	mine, titleToo := untitled(base, local)
	switch {
	case title == "":
		title = titleToo
	case titleToo != "" && titleToo != title:
		// Each side gave the heading a text of its own, and which one stands
		// is not for a merge to say (the shard's titles stop the sync).
		return "", "", false
	}
	switch {
	case theirs == base || theirs == mine:
		merged, ok = mine, true
	case mine == base:
		merged, ok = theirs, true
	default:
		merged, ok = mergeText(base, theirs, mine)
	}
	if !ok {
		return "", "", false
	}
	_, was := core.TitleLine(base)
	if title != "" {
		// A side that is not base with a title of its own (untitled) may hold
		// a heading neither title names: that one is not replaced.
		if _, has := core.TitleLine(merged); has != was {
			return "", "", false
		}
		merged, _ = retitleHeading(merged, strings.TrimPrefix(title, "# "))
		replaced = was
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

// sameParagraphs reports whether two bodies hold the same paragraphs — the
// runs of lines between blank ones — each as often as the other, in whatever
// order and with however many blank lines between them.
//
// It is how a body git merged well is told from one to rewrite. The two
// shapes this file is for each leave a paragraph no side wrote: two title
// lines in one, two notes in one. Where git's merge has every paragraph
// mergeBody has, the bytes are git's to choose: the blank lines, and the order
// of two paragraphs that went in at one place, which git settles from where
// in a run of blank lines each side wrote and mergeBody from which side is
// upstream.
func sameParagraphs(a, b string) bool {
	count := map[string]int{}
	tally := func(body string, by int) {
		var para []string
		for line := range strings.SplitSeq(body+"\n\n", "\n") {
			switch {
			case strings.TrimSpace(line) != "":
				para = append(para, line)
			case len(para) > 0:
				count[strings.Join(para, "\n")] += by
				para = para[:0]
			}
		}
	}
	tally(a, 1)
	tally(b, -1)
	for _, n := range count {
		if n != 0 {
			return false
		}
	}
	return true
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
