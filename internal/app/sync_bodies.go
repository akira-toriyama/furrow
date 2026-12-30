// What a pull does about a body both sides wrote. git merges bodies by itself,
// line by line, and keeps both sides' lines where they touch (`merge=union`,
// which `furrow init` sets and no sync changes: older furrows and plain git
// pull the same board). A line is the wrong grain for the writes furrow makes
// most:
//
//   - `set --title` rewrites the title line, and a `note` on the other side
//     adds its text right below a body that is only that line. The two touch,
//     so git kept the old title line beside the new one, and the heading no
//     longer followed the shard's title (`furrow set --help` promises it does).
//   - two notes each add a blank line and their text at the end. git writes
//     what the two additions begin with once, so the blank line between them
//     was gone and Markdown read two notes as one paragraph (`furrow note
//     --help` promises a block of its own). A line of text both notes begin
//     with, or end with, is written once in the same way: a date, a heading,
//     the fence of a code block. The two notes then shared that line.
//
// The second is the same wherever two notes go in at one place: into one
// section, at the top, or beside one line (`note --section`, `--prepend`,
// `--before`, `--after`). And where each side wrote at two places with three
// lines or fewer between them — a note at the top and one at the end of a short
// body — git takes the two places for one, and writes the lines between them
// once for each side.
//
// All of these are a change that says where it goes on the other side's body:
// a new title line, text after the last line, paragraphs written in before
// lines both sides still have. It is written there as it was made (mergeBody),
// which is what a merge of the two means. Every other meeting of two writes is
// left as git merged it: both versions of a section both rewrote, and a line
// one side removed beside the other's note (`furrow edit --help`).
//
// A rebase replays this checkout's commits one at a time, so a title an
// earlier commit gave and a later one took back meets upstream's too, and its
// line stays beside the heading (the steps a sync-conflict over a title names
// end so). That line is one the rewrite may drop (titlesGiven).
//
// The rewrite runs once the rebase has gone through, on the three versions the
// pull's record names (sync_unfinished.go), and the record stands until it is
// done: a sync killed in between leaves it, and the next writer in this
// checkout does the rewrite before it reads the board (settlePullOf). A custom
// merge driver would do it inside the rebase, and needs a `git config` in every
// checkout, which a board that plain git also pulls cannot ask for.
//
// A write of furrow's that no commit holds goes through the rebase in git's
// autostash, and meets upstream's there, line by line as well: a `note` before
// a `sync --pull-only`. It is rewritten in the same way, and stays uncommitted
// (mergeBodies).
//
// Whatever is rewritten, the rewrite rearranges the text it finds. Beyond that
// it writes only the second copy of a line both sides wrote, where git wrote
// the two as one (rewrite.rearranges): the one guard of every write this file
// makes.

package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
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

// written is what one side wrote into a body without touching a line of it:
// before[i] is the lines it wrote in before the body's line i, and end the
// text it wrote after the last line, when ended.
type written struct {
	before map[int][]string
	end    appended
	ended  bool
}

func blankLine(line string) bool { return strings.TrimSpace(line) == "" }

// writtenInto reads side as a body with paragraphs written into it. lines are
// the body's, down to its last line of text, and closing the line breaks after
// that one. ok is false when side lacks a line of the body, when it differs
// from it in any other way, and when it does not differ.
//
// What is written counts only as paragraphs of its own, with a blank line or
// an end of the body on either side: `note`, `note --section` and `note
// --prepend` write it so. Lines that go on with the paragraph above or below
// belong where their author put them.
//
// A side that holds a line of the body twice can be read in more than one
// way: the body held it twice, or a note holds it too, as one at the top does
// that begins or ends with the body's first line. Each reading is side, line
// for line, and not every one has the written lines as paragraphs of their
// own. The reading taken is the earliest that has (readingOf).
func writtenInto(lines []string, closing, side string) (w written, ok bool) {
	rows := strings.Split(side, "\n")
	starts := make([]int, len(rows)) // where each row begins in side
	for row, at := 0, 0; row < len(rows); row++ {
		starts[row], at = at, at+len(rows[row])+1
	}
	// after is what side holds after the body's last line, read as row: what
	// that row holds beyond the line, and every row below it.
	after := func(row int) string {
		if len(lines) == 0 {
			return side
		}
		return side[starts[row]+len(lines[len(lines)-1]):]
	}
	at, ok := readingOf(lines, rows, func(row int) bool {
		_, _, ok := ending(after(row), closing, true)
		return ok
	})
	if !ok {
		return written{}, false
	}
	last := -1
	for i, row := range at {
		if row > last+1 {
			if w.before == nil {
				w.before = map[int][]string{}
			}
			w.before[i] = rows[last+1 : row]
		}
		last = row
	}
	w.end, w.ended, ok = ending(after(last), closing, len(lines) > 0)
	return w, ok && (w.ended || len(w.before) > 0)
}

// ending reads rest, what a side holds after the body's last line: the text
// written there, or ended false for none. ok is false for line breaks other
// than the body's closing ones with no text behind them, and for text that
// goes on with the last paragraph of a body that has one (below).
func ending(rest, closing string, below bool) (end appended, ended, ok bool) {
	text := strings.TrimLeft(rest, "\r\n")
	gap := rest[:len(rest)-len(text)]
	switch {
	case strings.TrimSpace(text) == "":
		return appended{}, false, rest == closing
	case below && strings.Count(gap, "\n") < 2:
		return appended{}, false, false
	}
	return appended{gap, text}, true, true
}

// readingOf is the earliest reading of rows as lines with paragraphs written
// in: the row each line is read as, in the order of the lines. Earliest is
// each line as the first row that reads the same, below the row of the line
// before it, from which the lines below and the end can be read as well.
// ends says whether the body's last line can be read as a row (ending). ok is
// false when rows have no such reading.
//
// A reading has every line of the body as a row, in order, and the rows
// between two of them, or above the first, as paragraphs of their own: a
// blank line or an end of the body on either side, and text in between.
//
// The first row that reads the same is not always it. A note at the top that
// ends with the body's first line has that line read as the note's, and the
// rest of the note is then no paragraph of its own. So every row a line can be
// is weighed, from the last line up: line i cannot stand above row i, nor
// closer to the end than the lines below it leave room for, which is as many
// rows to weigh for each line as the side wrote, and one more.
func readingOf(lines, rows []string, ends func(row int) bool) (at []int, ok bool) {
	n := len(lines)
	reads := func(i, row int) bool {
		// The body's last line has lost its "\r" with the line breaks after it.
		return rows[row] == lines[i] ||
			i == n-1 && strings.HasSuffix(rows[row], "\r") && rows[row][:len(rows[row])-1] == lines[i]
	}
	// first and last bound the rows of each line: with the lines above it as
	// early as they can be, and with the lines below it as late.
	first, last := make([]int, n), make([]int, n)
	for i, row := 0, 0; i < n; i, row = i+1, row+1 {
		for row < len(rows) && !reads(i, row) {
			row++
		}
		if row == len(rows) {
			return nil, false
		}
		first[i] = row
	}
	for i, row := n-1, len(rows)-1; i >= 0; i, row = i-1, row-1 {
		for !reads(i, row) {
			row--
		}
		last[i] = row
	}
	// blank[row] is whether the row is a blank line, and text[row] the first
	// row of text at or below it; len(rows) stands for the end of the side.
	blank, text := make([]bool, len(rows)+1), make([]int, len(rows)+1)
	text[len(rows)] = len(rows)
	for row := len(rows) - 1; row >= 0; row-- {
		if blank[row], text[row] = blankLine(rows[row]), text[row+1]; !blank[row] {
			text[row] = row
		}
	}
	// closed is whether the rows above row end as a paragraph does, and
	// written whether rows[from:to] are paragraphs of their own, or no rows.
	closed := func(row int) bool { return row > 0 && (blank[row-1] || blank[row]) }
	written := func(from, to int) bool {
		return from == to || (from == 0 || blank[from-1] || blank[from]) && closed(to) && text[from] < to
	}
	// good[i] is the rows line i can be read as with every line below it, and
	// the end, read below that row; in ascending order.
	good := make([][]int, n)
	lowest := -1 // the last of good[i+1] that is closed: paragraphs can be written in above it
	for i := n - 1; i >= 0; i-- {
		var next []int
		if i < n-1 {
			next = good[i+1]
		}
		for row := first[i]; row <= last[i]; row++ {
			if !reads(i, row) {
				continue
			}
			can := false
			if i == n-1 {
				can = ends(row)
			} else {
				for len(next) > 0 && next[0] <= row {
					next = next[1:]
				}
				// The next line is the row below, or paragraphs stand between the two.
				can = len(next) > 0 && next[0] == row+1 || (blank[row] || blank[row+1]) && text[row+1] < lowest
			}
			if can {
				good[i] = append(good[i], row)
			}
		}
		if len(good[i]) == 0 {
			return nil, false
		}
		lowest = -1
		for _, row := range good[i] {
			if closed(row) {
				lowest = row
			}
		}
	}
	at = make([]int, n)
	from := 0 // the first row below the line read last
	for i := range at {
		k := slices.IndexFunc(good[i], func(row int) bool { return row >= from && written(from, row) })
		if k < 0 {
			return nil, false
		}
		at[i], from = good[i][k], good[i][k]+1
	}
	return at, true
}

// oneAfterTheOther is what two sides wrote in at one place of a body: theirs,
// then mine, a blank line between the two. cr is the "\r" of a CRLF body, ""
// of any other.
//
// A side whose lines the other side's begin with adds nothing, as at the end
// of the body (begins).
func oneAfterTheOther(theirs, mine []string, cr string) []string {
	switch {
	case len(mine) <= len(theirs) && slices.Equal(theirs[:len(mine)], mine):
		return theirs
	case len(theirs) <= len(mine) && slices.Equal(mine[:len(theirs)], theirs):
		return mine
	}
	switch last, first := blankLine(theirs[len(theirs)-1]), blankLine(mine[0]); {
	case last && first:
		mine = mine[1:]
	case !last && !first:
		return slices.Concat(theirs, []string{cr}, mine)
	}
	return slices.Concat(theirs, mine)
}

// mergeText is mergeBody for three texts under one title line, no two alike.
// between says that both sides only wrote paragraphs in: every line of base is
// in merged, and git's merge may hold some of them twice (mergeBody).
func mergeText(base, upstream, local string) (merged string, between, ok bool) {
	end := strings.TrimRight(base, "\r\n")
	closing := base[len(end):]
	var lines []string
	if end != "" {
		lines = strings.Split(end, "\n")
	}
	theirs, wroteIn := writtenInto(lines, closing, upstream)
	mine, wroteInToo := writtenInto(lines, closing, local)
	switch {
	case wroteIn && wroteInToo:
	case wroteInToo && mine.ended && len(mine.before) == 0:
		return mine.end.onto(upstream), false, true
	case wroteIn && theirs.ended && len(theirs.before) == 0:
		return theirs.end.onto(local), false, true
	default:
		return "", false, false
	}
	cr := strings.TrimSuffix(core.BodyEOL(base), "\n")
	var out []string
	for i, line := range lines {
		out = append(append(out, oneAfterTheOther(theirs.before[i], mine.before[i], cr)...), line)
	}
	merged = strings.Join(out, "\n")
	theirEnd, myEnd := theirs.end.gap+theirs.end.text, mine.end.gap+mine.end.text
	switch {
	case !theirs.ended && !mine.ended:
		return merged + closing, true, true
	case !mine.ended || theirs.ended && begins(theirs.end.text, mine.end.text):
		return merged + theirEnd, true, true
	case !theirs.ended || begins(mine.end.text, theirs.end.text):
		return merged + myEnd, true, true
	}
	return mine.end.onto(merged + theirEnd), true, true
}

// mergeBody is the body two sides wrote since base, when what one of them did
// says where it goes on the other's body:
//
//   - a new title line goes onto whatever the other side wrote, as long as
//     that side kept the title line the two shared, or wrote the same one;
//   - paragraphs the two sides wrote in, each before lines of base's or after
//     the last one, and neither touching a line of base's, all stand where
//     they were written. At a place both sides wrote, upstream's come first,
//     which is the order the two were published in and the one git's own
//     merge has (oneAfterTheOther);
//   - text one side wrote after the last line goes after the other side's
//     last line, whatever that side did.
//
// A side whose added text is all there, in the same place, on the other side
// adds nothing: two clones that wrote the same note have written it once, as
// git has it for any change the two sides share.
//
// Two results name the lines of text git's merge of the two may hold once more
// than merged does, which the rewrite is meant to lose (keepsEveryLine):
// replaced is base's title line when merged has another, and twice every line
// of base's where both sides only wrote paragraphs in. git merges two places
// both sides wrote at into one when three lines or fewer lie between them, and
// writes those lines once for each side.
//
// ok is false for every other pair, and for one where a side did not change
// the body or both hold the same text.
func mergeBody(base, upstream, local string) (merged, replaced string, twice []string, ok bool) {
	if upstream == local || upstream == base || local == base {
		return "", "", nil, false
	}
	theirs, title := untitled(base, upstream)
	mine, titleToo := untitled(base, local)
	switch {
	case title == "":
		title = titleToo
	case titleToo != "" && titleToo != title:
		// Each side gave the heading a text of its own, and which one stands
		// is not for a merge to say (the shard's titles stop the sync).
		return "", "", nil, false
	}
	between := false
	switch {
	case theirs == base || theirs == mine:
		merged, ok = mine, true
	case mine == base:
		merged, ok = theirs, true
	default:
		merged, between, ok = mergeText(base, theirs, mine)
	}
	if !ok {
		return "", "", nil, false
	}
	_, was := core.TitleLine(base)
	if title != "" {
		// A side that is not base with a title of its own (untitled) may hold
		// a heading neither title names: that one is not replaced.
		if _, has := core.TitleLine(merged); has != was {
			return "", "", nil, false
		}
		merged, _ = retitleHeading(merged, strings.TrimPrefix(title, "# "))
		replaced = was
	}
	if between {
		for line := range strings.SplitSeq(base, "\n") {
			if !blankLine(line) && line != replaced {
				twice = append(twice, line)
			}
		}
	}
	return merged, replaced, twice, true
}

// keepsEveryLine reports whether merged holds every line of text current
// holds, as often as current does. spare is the lines current may hold once
// more each. Blank lines are no text.
//
// It is one half of the rewrite's guard, and with the two texts the other way
// round, the other half (rewrite.rearranges).
func keepsEveryLine(current, merged string, spare []string) bool {
	left := map[string]int{}
	for line := range strings.SplitSeq(merged, "\n") {
		if !blankLine(line) {
			left[line]++
		}
	}
	for _, line := range spare {
		left[line]++
	}
	for line := range strings.SplitSeq(current, "\n") {
		if blankLine(line) {
			continue
		}
		if left[line] == 0 {
			return false
		}
		left[line]--
	}
	return true
}

// rewrite is what mergeBodies would make of a body, from the three versions
// its pull began with: merged, the lines of text git's merge of the three may
// hold once more than merged does (mergeBody's replaced and twice, and shared,
// which is sharedLines's), and the ones it may hold once less (once, which is
// bothWrote's).
//
// oneSided says that this checkout's tip adds nothing to upstream's text: it
// holds the body as the commit the two sides share does, or as upstream does.
// merged is then upstream's text, and what git's merge holds beyond it is a
// title an earlier commit of this checkout gave and a later one took back
// (titlesGiven).
type rewrite struct {
	merged, replaced    string
	twice, shared, once []string
	oneSided            bool
}

// rewriteOf is the rewrite of a body that base, upstream and local held when
// the pull began. ok is false where mergeBody has no answer and this
// checkout's tip is a text of its own.
func rewriteOf(base, upstream, local string) (w rewrite, ok bool) {
	if local == base || local == upstream {
		w = rewrite{merged: upstream, oneSided: true}
		_, title := core.TitleLine(upstream)
		if _, was := core.TitleLine(base); was != title {
			w.replaced = was
		}
		return w, true
	}
	if w.merged, w.replaced, w.twice, ok = mergeBody(base, upstream, local); ok {
		w.once = bothWrote(w.merged, upstream, local)
		w.shared = sharedLines(base, upstream, local, w.merged)
	}
	return w, ok
}

// lineCounts is how often body holds each line of text. Blank lines are no
// text.
func lineCounts(body string) map[string]int {
	n := map[string]int{}
	for line := range strings.SplitSeq(body, "\n") {
		if !blankLine(line) {
			n[line]++
		}
	}
	return n
}

// sharedLines is the lines of text that upstream and local added to base more
// often, taken together, than merged adds: a note both sides wrote at one
// place, which stands in merged once (mergeBody). Each line is there once for
// every copy merged leaves out. The title line of merged is none: a title
// both sides gave is no note.
//
// git's merge has such a note once as well, as it has any change the two
// sides share. Where a side holds a line of the body twice it may not: its
// diff reads the two in its own way, and that side's note is another change
// than the other side's. A note at the top that holds a line of the body is
// enough for that, with the same note at the end in both clones. The second
// copy is git's, and the rewrite is meant to lose it (rearranges).
func sharedLines(base, upstream, local, merged string) (lines []string) {
	// room is how often merged and base hold a line, less the ones the two
	// sides have been found to hold so far.
	room := lineCounts(merged)
	for line, n := range lineCounts(base) {
		room[line] += n
	}
	_, title := core.TitleLine(merged)
	for _, side := range []string{upstream, local} {
		for line := range strings.SplitSeq(side, "\n") {
			switch {
			case blankLine(line) || line == title:
			case room[line] > 0:
				room[line]--
			default:
				lines = append(lines, line)
			}
		}
	}
	return lines
}

// bothWrote is the lines of text merged holds more often than upstream does
// and more often than local does, each as many times as it holds them beyond
// the side that has more: a line both sides wrote, which stands in merged once
// for each of them.
//
// git's merge writes such a line once where the two wrote it at one place. It
// compares what the two sides added there, and whatever both hold is one
// side's and the other's at once: the lines the two additions begin with, the
// lines they end with, and a run of more than three lines in between (three or
// fewer it writes for each side, as it does between two places).
//
// Each line it writes once there is one line of each side, so where the sides
// wrote lines in and took none out, as they did in a body mergeBody reads,
// git's merge holds every line at least as often as the side that holds it
// most. A line the body holds less often than that was taken out by somebody:
// that is what bothWrote leaves the guard to tell (rearranges).
func bothWrote(merged, upstream, local string) (lines []string) {
	// most is how often the side that holds a line most does, less the ones
	// merged has been found to hold so far.
	most := lineCounts(upstream)
	for line, n := range lineCounts(local) {
		most[line] = max(most[line], n)
	}
	for line := range strings.SplitSeq(merged, "\n") {
		switch {
		case blankLine(line):
		case most[line] > 0:
			most[line]--
		default:
			lines = append(lines, line)
		}
	}
	return lines
}

// rearranges is the guard of every rewrite: it reports whether w.merged may
// stand where a body holds current.
//
// w is computed from three versions the pull began with. current is read when
// the rewrite would land: after the rebase and its resolver, and, for a pull
// that is not the sync's own, after whatever was typed and committed since.
// It may hold more than the three versions, or less: the link the resolver
// wrote for a file both sides attached under one name (keepAssetTwice), a
// line one side removed and git kept beside the other's note, a paragraph
// somebody has deleted in the meantime. A rewrite is for lines git's merge
// put in the wrong place, so all it may do to the body it finds is rearrange
// it:
//
//   - it adds no line of text: every line of w.merged is in current, as
//     often. A line it would add is one that was taken out of the body after
//     the three versions were read, and the rewrite brought that paragraph
//     back (t-ddwt's first review). For the sync's own pull (own) one kind of
//     line is no such thing: the second copy of a line both sides wrote, which
//     git's merge wrote once (w.once). Nothing was typed between that merge
//     and the rewrite, so the rewrite writes it. After any other pull the
//     copy may as well have been deleted since, and the body stays as it is;
//   - it drops no line of text but the ones git's merge wrote and nobody did:
//     the title line w replaces, and for the sync's own pull (own) the lines
//     git wrote twice, the second copy of a note both sides wrote (w.shared)
//     and the titles this checkout gave on the way (given, which is asked
//     only where the others do not account for current). A pull that is not
//     the sync's own spares the replaced title alone: a line committed since
//     may read like any of the others.
//
// Where a blank line stands is what the rewrite changes, so a commit made
// after a killed sync that moved nothing but blank lines is not told from
// git's merge.
//
// The three uses in mergeBodies ask it of the text the rewrite replaces:
// HEAD's where the working tree holds the same, the working tree's for a body
// furrow had written and not committed, and HEAD's again, with own, for a
// body found already rewritten (the take).
func (w rewrite) rearranges(current string, own bool, given func() []string) bool {
	var once []string
	if own {
		once = w.once
	}
	if !keepsEveryLine(w.merged, current, once) {
		return false
	}
	var spare []string
	if w.replaced != "" {
		spare = []string{w.replaced}
	}
	if keepsEveryLine(current, w.merged, spare) {
		return true
	}
	if !own {
		return false
	}
	if spare = append(append(spare, w.twice...), w.shared...); keepsEveryLine(current, w.merged, spare) {
		return true
	}
	_, title := core.TitleLine(w.merged)
	for _, line := range given() {
		if line != title && !slices.Contains(spare, line) {
			spare = append(spare, line)
		}
	}
	return keepsEveryLine(current, w.merged, spare)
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

// bodyAt reads path as a body's, under the board at spec: its id, and the half
// of the board that holds it, "archive/" or "" for the board itself.
func bodyAt(spec, path string) (half, id string, ok bool) {
	rel, under := underSpec(spec, path)
	if in, archived := strings.CutPrefix(rel, "archive/"); archived {
		half, rel = "archive/", in
	}
	name, body := strings.CutPrefix(rel, "bodies/")
	id, md := strings.CutSuffix(name, ".md")
	return half, id, under && body && md && id != "" && !strings.Contains(id, "/")
}

// titlesGiven is the title lines the bodies of ids had in the commits this
// checkout made between fork and head, in either half of the board, by id.
//
// A rebase replays those commits one at a time. A title one of them gave and
// a later one took back therefore meets upstream's all the same, and git keeps
// its line beside the heading: the title this checkout set before a
// sync-conflict over the title, which the conflict's own steps then replace
// with upstream's. No version mergeBody reads holds that line, and nobody
// wrote it as text.
//
// It costs two git processes, and runs only for a body that holds a line the
// rewrite would lose. A git failure reads as no title.
func titlesGiven(ctx context.Context, r *gitrepo.Repo, fork, head string, ids []string) map[string][]string {
	spec := r.DirSpec()
	var paths []string
	for _, id := range ids {
		paths = append(paths, specJoin(spec, core.BodyPath(id)), specJoin(spec, "archive/"+core.BodyPath(id)))
	}
	commits, err := r.CommitsTouching(ctx, fork, head, paths...)
	if err != nil {
		return nil
	}
	var names []string
	for _, commit := range commits {
		for _, p := range paths {
			names = append(names, commit+":"+p)
		}
	}
	texts := r.Blobs(ctx, names)
	titles := map[string][]string{}
	for _, commit := range commits {
		for i, p := range paths {
			id := ids[i/2]
			if _, line := core.TitleLine(string(texts[commit+":"+p])); line != "" && !slices.Contains(titles[id], line) {
				titles[id] = append(titles[id], line)
			}
		}
	}
	return titles
}

// rewritten is a body mergeBodies wrote: its id, and the half of the board
// that holds it (bodyAt).
type rewritten struct{ id, half string }

// heldAsWritten names the bodies this checkout held uncommitted when the pull
// start describes began, each exactly as furrow had written it: the blob the
// journal has for the write (bodyWrite) is the one the pull's snapshot holds.
// By path, the body's id. One git process when the journal names a blob, none
// otherwise.
//
// The journal is what tells furrow's own write from an edit by hand, and the
// blob that nothing was typed into the file after it. A body with an edit over
// the write is not listed: its text is partly its author's.
func (a *App) heldAsWritten(ctx context.Context, r *gitrepo.Repo, start gitrepo.PullStart, spec string) map[string]string {
	if start.Snapshot == "" {
		return nil
	}
	wrote := map[string]bodyWrite{}
	var paths []string
	for _, w := range readBodyJournal(a.Dir) {
		if w.Blob != "" {
			path := specJoin(spec, core.BodyPath(w.ID))
			wrote[path] = w
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	held := map[string]string{}
	for path, blob := range r.TreeBlobs(ctx, start.Snapshot, paths...) {
		if w := wrote[path]; blob == w.Blob {
			held[path] = w.ID
		}
	}
	return held
}

// mergeBodies rewrites the bodies that a pull which went through left as
// git's line-wise merge has them where mergeBody has other paragraphs
// (sameParagraphs), and returns them, sorted by id. start is the pull: the
// commit this checkout was on and the upstream it replayed that onto. fork is
// the commit the two share, "" for the caller that has not asked git.
//
// It looks at two kinds of body. The first is one HEAD holds as neither side's
// tip and not fork has it (gitrepo.MergedFiles): the rebase merged this
// checkout's commits into upstream's text there. Two of those are not two
// writes of one file:
//
//   - a body in the archive. Both sides closed and archived the task, each
//     with a note of its own, and git merged the two files as it merges any
//     body. The version the two share is the one fork holds in the other half
//     of the board.
//   - a body this checkout's tip holds as fork or as upstream does
//     (rewrite.oneSided). Its commits on the way gave the task a title and
//     took it back, and git kept that title line. Upstream's text stands.
//
// The second is a body furrow had written and nothing had committed when the
// pull began (heldAsWritten), which upstream wrote too. No commit holds that
// write, so the rebase merged nothing: git put it back over upstream's text
// from its autostash, line by line, and ran two notes into one paragraph as
// it does in a commit. A --pull-only sync, which commits nothing first, meets
// every body so that a `note` wrote before it. This checkout's side is then
// the text the pull's snapshot holds, and the text to rewrite is the working
// tree's, read as a commit would hold it (gitrepo.WorktreeTexts): the three
// versions are blobs, and a checkout under core.autocrlf holds other line
// ends than its blobs. The body stays uncommitted, as its write was, and
// recorded as furrow's. carried says that the record of such a write is to be
// written again (JournalTouchedBodies): the file holds git's merge of the
// write and upstream's text, rewritten or not, and the record names the text
// furrow left.
//
// What may be written is rewrite.rearranges's to say, for every body. Three
// cases, by what the working tree holds:
//
//   - the same text as HEAD, or the body is one furrow held uncommitted: it is
//     rewritten when the rewrite only rearranges it;
//   - any other text: an uncommitted change is its author's, and the rewrite
//     would publish it or lose it. The body is left alone, but for the one
//     that reads exactly as the rewrite would leave it while HEAD's text is
//     one the sync's own pull rewrites to that: a sync killed between the
//     write and its commit left it behind. It is returned again, so that the
//     caller records it as furrow's write;
//   - since: the pull is not this sync's own (mergeBodiesLeft), and the text
//     may hold what was committed after it. The rewrite then spares the
//     replaced title line alone (rearranges), and a oneSided body is not
//     rewritten at all: what makes its text another than upstream's may be a
//     commit made since as well as a title given on the way, and a commit's
//     text is its author's. It is still taken where the killed sync had
//     written upstream's text.
//
// The take asks rearranges of HEAD's text for a reason of its own. After a
// pull that is not the sync's own, a file that reads as the rewrite proves
// nothing: a body committed by hand since, and then put back to upstream's
// text in the working tree, read so too, and was published as furrow's write
// (t-ddwt's third review). The killed sync wrote under the rule of its own
// pull, so that rule is the one asked.
//
// There is no take for a body furrow held uncommitted, and it needs none. One
// a killed sync had rewritten and not yet recorded reads as the rewrite, and
// the journal still has the write before it, which no commit holds: that
// record stands, and the next plain sync publishes the file as it publishes
// whatever a body holds over such a write (written).
//
// With no body git merged it costs one git process, and none when this
// checkout has no commit of its own. A journal that names a blob costs one
// (heldAsWritten). A body of either kind costs one more, which reads the
// texts. The working tree is asked for a body a commit holds only where
// mergeBody has other paragraphs for it, and for every body furrow held
// uncommitted that upstream wrote too.
func (a *App) mergeBodies(ctx context.Context, r *gitrepo.Repo, start gitrepo.PullStart, fork string, since bool) (wrote []rewritten, carried bool, err error) {
	if a.Writable() != nil {
		return nil, false, nil // a board this furrow does not write takes no merge from it either
	}
	if fork == "" {
		fork = r.MergeBase(ctx, start.Head, start.Onto)
	}
	if fork == "" || fork == start.Onto {
		return nil, false, nil
	}
	spec := r.DirSpec()
	held := a.heldAsWritten(ctx, r, start, spec)
	var files []gitrepo.MergedFile
	if fork != start.Head {
		files, err = r.MergedFiles(ctx, "HEAD", fork, start.Onto, start.Head, specJoin(spec, "bodies"), specJoin(spec, "archive/bodies"))
		if err != nil {
			return nil, false, err
		}
	}
	// meeting is one body to look at. base, upstream, local and now name its
	// three versions and the text HEAD holds (Repo.Blobs); tip names what this
	// checkout's commit held of a body it also held uncommitted.
	type meeting struct {
		rewritten
		path                            string
		base, upstream, local, now, tip string
		uncommitted                     bool
	}
	var meets []meeting
	var names []string
	for _, f := range files {
		half, id, body := bodyAt(spec, f.Path)
		if !body || f.Now == "" || f.Ours == "" || f.Theirs == "" {
			continue // an attached file, which no line-wise merge touches, or a body a side has not got
		}
		m := meeting{rewritten: rewritten{id, half}, path: f.Path, base: f.Fork, upstream: f.Ours, local: f.Theirs, now: f.Now}
		if m.base == "" {
			other := map[string]string{"": "archive/", "archive/": ""}[half]
			m.base = fork + ":" + specJoin(spec, other+core.BodyPath(id))
		}
		meets = append(meets, m)
		names = append(names, m.base, m.upstream, m.local, m.now)
	}
	for path, id := range held {
		m := meeting{id: id, path: path, uncommitted: true, now: "HEAD:" + path,
			base: fork + ":" + path, upstream: start.Onto + ":" + path, local: start.Snapshot + ":" + path, tip: start.Head + ":" + path}
		meets = append(meets, m)
		names = append(names, m.base, m.upstream, m.local, m.tip, m.now)
	}
	if len(meets) == 0 {
		return nil, false, nil
	}
	texts := r.Blobs(ctx, names)
	// A body is read once. The one furrow held uncommitted is read with that
	// write as this checkout's side where upstream wrote the body too, unless a
	// commit had the text by then: the journal's record of it was over, and the
	// commit is what the rebase replayed.
	uncommitted := map[string]bool{}
	meets = slices.DeleteFunc(meets, func(m meeting) bool {
		if !m.uncommitted {
			return false
		}
		local, tip := texts[m.local], texts[m.tip]
		uncommitted[m.path] = local != nil && tip != nil && string(local) != string(tip) &&
			string(texts[m.base]) != string(texts[m.upstream])
		return !uncommitted[m.path]
	})
	meets = slices.DeleteFunc(meets, func(m meeting) bool { return !m.uncommitted && uncommitted[m.path] })
	slices.SortStableFunc(meets, func(a, b meeting) int { return strings.Compare(a.id, b.id) })
	var ids, committed, loose []string
	for _, m := range meets {
		ids = append(ids, m.id)
		if m.uncommitted {
			loose = append(loose, m.path)
		} else {
			committed = append(committed, m.path)
		}
	}
	var titles map[string][]string
	asked := false
	given := func(id string) func() []string {
		return func() []string {
			if !asked {
				titles, asked = titlesGiven(ctx, r, fork, start.Head, ids), true
			}
			return titles[id]
		}
	}
	var now map[string]string    // the working tree's blobs, of the bodies a commit holds
	var inTree map[string][]byte // the working tree's texts, of the bodies furrow held uncommitted
	for _, m := range meets {
		if texts[m.base] == nil || texts[m.upstream] == nil || texts[m.local] == nil {
			continue // unread, or a body the two sides share no version of
		}
		// current is the text the rewrite would replace.
		current, read := texts[m.now]
		if m.uncommitted {
			if inTree == nil {
				inTree = r.WorktreeTexts(ctx, loose...)
			}
			head := current
			if current, read = inTree[m.path]; read && !since && string(current) != string(head) {
				// The write came through this sync's own pull, and the file holds
				// git's merge of it and upstream's text, which nobody typed: the
				// record of the write follows it, rewritten here or not. Left with
				// the blob of the text before the pull, the record took the next
				// pull's merge for an edit by hand, and no commit of the body
				// made by hand ended it (written).
				if onDisk, lerr := a.Store.LoadBody(m.id); lerr == nil {
					a.settleBodyTouched(m.id, bodyState{exists: true, content: onDisk})
					carried = true
				}
			}
		}
		w, ok := rewriteOf(string(texts[m.base]), string(texts[m.upstream]), string(texts[m.local]))
		if !ok || !read || current == nil || sameParagraphs(string(current), w.merged) {
			continue
		}
		store := core.Store(a.Store)
		if m.half != "" {
			arc, aerr := a.archiveStore()
			if aerr != nil {
				return wrote, carried, aerr
			}
			store = arc
		}
		if !m.uncommitted {
			if now == nil {
				now = r.WorktreeBlobs(ctx, committed...)
			}
			if now[m.path] == "" {
				continue
			}
			if now[m.path] != m.now {
				// Somebody's uncommitted text, or the rewrite a killed sync wrote.
				if onDisk, lerr := store.LoadBody(m.id); lerr == nil && onDisk == w.merged && w.rearranges(string(current), true, given(m.id)) {
					if m.half == "" {
						a.settleBodyTouched(m.id, bodyState{exists: true, content: w.merged})
					}
					wrote = append(wrote, m.rewritten)
				}
				continue
			}
		}
		switch {
		case since && w.oneSided:
			// After a pull that is not this sync's own, the text may be a commit
			// made since, not git's merge: it stands.
		case !w.rearranges(string(current), !since, given(m.id)):
		case m.half == "":
			if err := a.saveBody(m.id, w.merged); err != nil {
				return wrote, carried, err
			}
			wrote = append(wrote, m.rewritten)
		default:
			// An archived body is a file furrow alone writes (machineSyncPath):
			// the next sync commits it with nothing recorded.
			if err := store.SaveBody(m.id, w.merged); err != nil {
				return wrote, carried, err
			}
			wrote = append(wrote, m.rewritten)
		}
	}
	slices.SortFunc(wrote, func(a, b rewritten) int { return strings.Compare(a.id, b.id) })
	return wrote, carried, ctx.Err()
}

// mergePulledBodies is the pull's last step before its record goes (rebase):
// the bodies both sides wrote, rewritten where git's merge ran two writes into
// each other (mergeBodies), and published with what the pull replayed.
// A plain sync commits them, under its own message; a pull-only sync commits
// nothing, and leaves them as it leaves every write of this checkout,
// recorded as furrow's for the plain sync that follows. So is a body furrow
// had written that came through the pull uncommitted with nothing to rewrite
// (mergeBodies's carried).
//
// An error leaves the pull's record where it is, and the bodies it has
// written recorded: the next writer looks again, and the next sync commits
// them.
func (s *syncRun) mergePulledBodies(start gitrepo.PullStart) error {
	a, ctx := s.a, s.ctx
	wrote, carried, err := a.mergeBodies(ctx, s.r, start, s.fork, false)
	if len(wrote) == 0 {
		if carried {
			a.JournalTouchedBodies(context.WithoutCancel(ctx))
		}
		return err
	}
	var ids, hot, paths []string
	for _, w := range wrote {
		ids = append(ids, w.id)
		paths = append(paths, specJoin(s.spec, w.half+core.BodyPath(w.id)))
		if w.half == "" {
			hot = append(hot, w.id)
		}
	}
	if err == nil && !s.pullOnly {
		message := DefaultSyncMessage + "\n\n" + syncTrailer(ctx, a.As, s.r.Toplevel())
		commit := func() error { return s.r.Commit(ctx, message, paths...) }
		switch err = retryTransient(commit, s.sleep, defaultConcurrentWait, s.r.Toplevel()); {
		case errors.Is(err, gitrepo.ErrNothingToCommit):
			err = nil // a co-writer's commit took them
		case err == nil:
			s.p.Committed = true
			s.p.CommittedBodies = appendUnique(s.p.CommittedBodies, hot...)
			slices.Sort(s.p.CommittedBodies)
		}
		if err == nil {
			for _, id := range hot {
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
// The note says that the rewrite waits for the next sync, unless the writer
// is a sync (App.syncing). A plain sync takes the lock before its own commit,
// which holds every body recorded as furrow's write: the rewrite is published
// by the time the note is read, and the sentence sent the reader to a sync
// that had nothing to do. A --pull-only sync counts the bodies in what it
// leaves unpublished, and says so itself.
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
	wrote, _, err := a.mergeBodies(ctx, r, start, "", true)
	if len(wrote) > 0 {
		ids := make([]string, len(wrote))
		for i, w := range wrote {
			ids[i] = w.id
		}
		a.JournalTouchedBodies(ctx)
		left := "The rewrite is not committed: the next `furrow sync` publishes it"
		if a.syncing {
			left = ""
		}
		a.note("%s stopped after its pull, before it had looked at the bodies both sides wrote: %s", whose, mergedBodiesNote(ids, left))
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
		", and git's line-by-line merge left an old title line beside the new one, ran two notes into one paragraph " +
		"or wrote a line twice: sync rewrote " + plural(len(ids), "it", "them") + " as one side's body with the other's title " +
		"and added text, and dropped no line either side wrote"
	if left != "" {
		s += ". " + left
	}
	return s
}
