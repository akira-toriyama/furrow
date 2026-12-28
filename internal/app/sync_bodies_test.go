package app

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// The writes furrow makes most — a new title line, a note at the end, a note
// into a section or at the top, and any number of those notes on one side —
// are written onto the other side's body; every other meeting of two writes is
// not for mergeBody.
func TestMergeBodyWritesATitleAndANoteOntoTheOtherSide(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name                  string
		base, upstream, local string
		want, replaced        string
		// between: both sides only wrote paragraphs in, so git may hold a line of
		// base's twice, and mergeBody names every one of them.
		between, refused bool
	}{
		{name: "a note upstream, a new title here",
			base: "# one\n", upstream: "# one\n\nfrom a\n", local: "# two\n",
			want: "# two\n\nfrom a\n", replaced: "# one"},
		{name: "a new title upstream, a note here",
			base: "# one\n", upstream: "# two\n", local: "# one\n\nfrom a\n",
			want: "# two\n\nfrom a\n", replaced: "# one"},
		{name: "a note on each side: upstream's first, a blank line between", between: true,
			base: "# one\n", upstream: "# one\n\nfrom a\n", local: "# one\n\nfrom b\n",
			want: "# one\n\nfrom a\n\nfrom b\n"},
		{name: "a note on each side of a longer body", between: true,
			base: "# one\n\npara\n", upstream: "# one\n\npara\n\nfrom a\n", local: "# one\n\npara\n\nfrom b\n",
			want: "# one\n\npara\n\nfrom a\n\nfrom b\n"},
		{name: "a title and a note here, a note upstream", between: true,
			base: "# one\n", upstream: "# one\n\nfrom a\n", local: "# two\n\nfrom b\n",
			want: "# two\n\nfrom a\n\nfrom b\n", replaced: "# one"},
		{name: "notes of several paragraphs, each kept whole", between: true,
			base: "# one\n", upstream: "# one\n\n## Result\n\nok a\n", local: "# one\n\n## Result\n\nok b\n",
			want: "# one\n\n## Result\n\nok a\n\n## Result\n\nok b\n"},
		{name: "a note here, a section rewritten upstream",
			base: "# one\n\nold\n", upstream: "# one\n\nnew\n", local: "# one\n\nold\n\nfrom b\n",
			want: "# one\n\nnew\n\nfrom b\n"},
		{name: "a new title here, the line below it rewritten upstream",
			base: "# one\ntext\n", upstream: "# one\ntext, edited\n", local: "# two\ntext\n",
			want: "# two\ntext, edited\n", replaced: "# one"},
		{name: "the same title on both sides, a note here",
			base: "# one\n", upstream: "# two\n", local: "# two\n\nfrom b\n",
			want: "# two\n\nfrom b\n", replaced: "# one"},
		{name: "upstream has this side's note already, and one more", between: true,
			base: "# one\n", upstream: "# one\n\nsame\n\nmore\n", local: "# one\n\nsame\n",
			want: "# one\n\nsame\n\nmore\n"},
		{name: "this side has upstream's note already, and one more", between: true,
			base: "# one\n", upstream: "# one\n\nsame\n", local: "# one\n\nsame\n\nmore\n",
			want: "# one\n\nsame\n\nmore\n"},
		{name: "a note that only begins like the other is a note of its own", between: true,
			base: "# one\n", upstream: "# one\n\nsame and more\n", local: "# one\n\nsame\n",
			want: "# one\n\nsame and more\n\nsame\n"},
		{name: "a body with no closing newline", between: true,
			base: "# one", upstream: "# one\n\nfrom a\n", local: "# one\n\nfrom b\n",
			want: "# one\n\nfrom a\n\nfrom b\n"},
		{name: "CRLF line ends stay", between: true,
			base: "# one\r\n", upstream: "# one\r\n\r\nfrom a\r\n", local: "# two\r\n\r\nfrom b\r\n",
			want: "# two\r\n\r\nfrom a\r\n\r\nfrom b\r\n", replaced: "# one\r"},
		{name: "an occurrence's link stays above the title",
			base: "previous: [[t-1]]\n\n# one\n", upstream: "previous: [[t-1]]\n\n# one\n\nfrom a\n", local: "previous: [[t-1]]\n\n# two\n",
			want: "previous: [[t-1]]\n\n# two\n\nfrom a\n", replaced: "# one"},
		{name: "a body that was empty", between: true,
			base: "", upstream: "from a\n", local: "from b\n",
			want: "from a\n\nfrom b\n"},
		{name: "the blank lines a side left before its text are its own", between: true,
			base: "# one\n\n\n", upstream: "# one\n\n\nfrom a\n", local: "# one\n\n\n\nfrom b\n",
			want: "# one\n\n\nfrom a\n\n\n\nfrom b\n"},

		{name: "a note into one section on each side", between: true,
			base: "# one\n\n## Log\n\nentry 0\n\n## After\n\ntail\n", upstream: "# one\n\n## Log\n\nentry 0\n\nentry a\n\n## After\n\ntail\n",
			local: "# one\n\n## Log\n\nentry 0\n\nentry b\n\n## After\n\ntail\n",
			want:  "# one\n\n## Log\n\nentry 0\n\nentry a\n\nentry b\n\n## After\n\ntail\n"},
		{name: "a note at the top on each side, and a new title here", between: true,
			base: "# one\n\npara\n", upstream: "# one\n\nfirst a\n\npara\n", local: "# two\n\nfirst b\n\npara\n",
			want: "# two\n\nfirst a\n\nfirst b\n\npara\n", replaced: "# one"},
		{name: "paragraphs written in between two lines of one paragraph", between: true,
			base: "# one\n\nline 1\nline 2\n", upstream: "# one\n\nline 1\n\nin a\n\nline 2\n", local: "# one\n\nline 1\n\nin b\n\nline 2\n",
			want: "# one\n\nline 1\n\nin a\n\nin b\n\nline 2\n"},
		{name: "a note into one section of a CRLF body", between: true,
			base: "# one\r\n\r\n## Log\r\n\r\n## After\r\n", upstream: "# one\r\n\r\n## Log\r\n\r\nentry a\r\n\r\n## After\r\n",
			local: "# one\r\n\r\n## Log\r\n\r\nentry b\r\n\r\n## After\r\n",
			want:  "# one\r\n\r\n## Log\r\n\r\nentry a\r\n\r\nentry b\r\n\r\n## After\r\n"},

		{name: "notes into two sections", between: true,
			base: "# one\n\n## Log\n\n## Mid\n\n## After\n", upstream: "# one\n\n## Log\n\nentry a\n\n## Mid\n\n## After\n",
			local: "# one\n\n## Log\n\n## Mid\n\nin mid\n\n## After\n",
			want:  "# one\n\n## Log\n\nentry a\n\n## Mid\n\nin mid\n\n## After\n"},
		{name: "a note at the top and one at the end on each side", between: true,
			base: "# one\n\npara\n", upstream: "# one\n\nfirst a\n\npara\n\nlast a\n", local: "# one\n\nfirst b\n\npara\n\nlast b\n",
			want: "# one\n\nfirst a\n\nfirst b\n\npara\n\nlast a\n\nlast b\n"},
		{name: "a note at the top and one at the end upstream, one at the top here", between: true,
			base: "# one\n\npara\n", upstream: "# one\n\nfirst a\n\npara\n\nlast a\n", local: "# one\n\nfirst b\n\npara\n",
			want: "# one\n\nfirst a\n\nfirst b\n\npara\n\nlast a\n"},
		{name: "a note at the end upstream, one at the top and one at the end here: upstream's is first at the end", between: true,
			base: "# one\n\npara\n", upstream: "# one\n\npara\n\nlast a\n", local: "# one\n\nfirst b\n\npara\n\nlast b\n",
			want: "# one\n\nfirst b\n\npara\n\nlast a\n\nlast b\n"},
		{name: "a note into a section and one at the end here, one at the top and a new title upstream", between: true,
			base: "# one\n\n## Log\n\n## After\n", upstream: "# two\n\nfirst a\n\n## Log\n\n## After\n",
			local: "# one\n\n## Log\n\nentry b\n\n## After\n\nlast b\n",
			want:  "# two\n\nfirst a\n\n## Log\n\nentry b\n\n## After\n\nlast b\n", replaced: "# one"},
		{name: "the same note at the top on both sides, and one of its own at the end on each", between: true,
			base: "# one\n\npara\n", upstream: "# one\n\nsame\n\npara\n\nlast a\n", local: "# one\n\nsame\n\npara\n\nlast b\n",
			want: "# one\n\nsame\n\npara\n\nlast a\n\nlast b\n"},
		{name: "upstream's note at the top begins with this side's whole note", between: true,
			base: "# one\n\npara\n", upstream: "# one\n\nsame\n\nmore\n\npara\n\nlast a\n", local: "# one\n\nsame\n\npara\n",
			want: "# one\n\nsame\n\nmore\n\npara\n\nlast a\n"},
		{name: "the same note at the end on both sides, and one at the top upstream", between: true,
			base: "# one\n\npara\n", upstream: "# one\n\nfirst a\n\npara\n\nsame\n", local: "# one\n\npara\n\nsame\n",
			want: "# one\n\nfirst a\n\npara\n\nsame\n"},
		{name: "notes at the top and at the end of a CRLF body", between: true,
			base: "# one\r\n\r\npara\r\n", upstream: "# one\r\n\r\nfirst a\r\n\r\npara\r\n\r\nlast a\r\n",
			local: "# one\r\n\r\nfirst b\r\n\r\npara\r\n\r\nlast b\r\n",
			want:  "# one\r\n\r\nfirst a\r\n\r\nfirst b\r\n\r\npara\r\n\r\nlast a\r\n\r\nlast b\r\n"},
		{name: "a paragraph above a line the body holds twice", between: true,
			base: "# one\n\n- item\n\n- item\n", upstream: "# one\n\n- item\n\nin a\n\n- item\n", local: "# one\n\n- item\n\n- item\n\nlast b\n",
			want: "# one\n\n- item\n\nin a\n\n- item\n\nlast b\n"},

		{name: "a note at the top and one at the end here, a line rewritten upstream", refused: true,
			base: "# one\n\npara\n", upstream: "# one\n\npara, edited\n", local: "# one\n\nfirst b\n\npara\n\nlast b\n"},
		{name: "a note at the top here, and a line that goes on with the last paragraph", refused: true,
			base: "# one\n\npara\n", upstream: "# one\n\nfirst a\n\npara\n", local: "# one\n\nfirst b\n\npara\nmore\n"},
		{name: "a note at the top on each side, and the closing line break gone here", refused: true,
			base: "# one\n\npara\n", upstream: "# one\n\nfirst a\n\npara\n", local: "# one\n\nfirst b\n\npara"},
		{name: "a blank line alone written in", refused: true,
			base: "# one\n\nline 1\nline 2\n", upstream: "# one\n\nline 1\n\nline 2\n", local: "# one\n\nfirst b\n\nline 1\nline 2\n"},
		{name: "both sides hold the same text", base: "# one\n", upstream: "# one\n\nsame\n", local: "# one\n\nsame\n", refused: true},
		{name: "lines that go on with the paragraph above, at one place", refused: true,
			base: "# one\n\npara\n\n## After\n", upstream: "# one\n\npara\nmore a\n\n## After\n", local: "# one\n\npara\nmore b\n\n## After\n"},
		{name: "a note into a section here, the section rewritten upstream", refused: true,
			base: "# one\n\n## Log\n\nentry 0\n\n## After\n", upstream: "# one\n\n## Log\n\nentry zero\n\n## After\n",
			local: "# one\n\n## Log\n\nentry 0\n\nentry b\n\n## After\n"},
		{name: "only upstream changed", base: "# one\n", upstream: "# one\n\nfrom a\n", local: "# one\n", refused: true},
		{name: "only this side changed", base: "# one\n", upstream: "# one\n", local: "# two\n", refused: true},
		{name: "both sides rewrote a section",
			base: "# one\n\nold\n", upstream: "# one\n\nnew a\n", local: "# one\n\nnew b\n", refused: true},
		{name: "a line added straight below the last one goes on with its paragraph",
			base: "# one\n\npara\n", upstream: "# one\n\npara\nmore\n", local: "# one\n\npara, edited\n", refused: true},
		{name: "each side gave the heading a text of its own",
			base: "# one\n", upstream: "# three\n", local: "# two\n", refused: true},
		{name: "a new title here, a heading of its own upstream beside a rewrite",
			base: "# one\n\nold\n", upstream: "# three\n\nnew\n", local: "# two\n\nold\n", refused: true},
		{name: "a side that took lines away",
			base: "# one\n\npara\n\nlast\n", upstream: "# one\n\npara\n", local: "# one\n\nlast\n", refused: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, replaced, gotTwice, ok := mergeBody(c.base, c.upstream, c.local)
			if c.refused {
				if ok {
					t.Fatalf("mergeBody = %q; want it left to git's merge", got)
				}
				return
			}
			var twice []string
			if c.between {
				for line := range strings.SplitSeq(c.base, "\n") {
					if line != "" && line != "\r" && line != c.replaced {
						twice = append(twice, line)
					}
				}
			}
			if !ok || got != c.want || replaced != c.replaced || !slices.Equal(gotTwice, twice) {
				t.Fatalf("mergeBody = %q, replaced %q, twice %q, %v\nwant       %q, replaced %q, twice %q",
					got, replaced, gotTwice, ok, c.want, c.replaced, twice)
			}
		})
	}
}

// The last check before a rewrite lands: a body that holds a line the
// rewrite has not is left as it is, the spare lines apart, once each.
func TestKeepsEveryLineCountsEachLineOfText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name            string
		current, merged string
		spare           []string
		want            bool
	}{
		{"the notes run together", "# one\n\nfrom a\nfrom b\n", "# one\n\nfrom a\n\nfrom b\n", nil, true},
		{"the old title line beside the new one", "# one\n\nfrom a\n# two\n", "# two\n\nfrom a\n", []string{"# one"}, true},
		{"an old title line nothing replaced", "# one\n\nfrom a\n# two\n", "# two\n\nfrom a\n", nil, false},
		{"a line the rewrite has not", "# one\n\nfrom a\nfrom b\nby hand\n", "# one\n\nfrom a\n\nfrom b\n", nil, false},
		{"a line the body holds twice", "# one\n\nx\nx\n", "# one\n\nx\n", nil, false},
		{"the old title line twice", "# one\n# one\n# two\n", "# two\n", []string{"# one"}, false},
		{"blank lines do not count", "# one\n\n\n\nx\n", "# one\nx\n", nil, true},
		{"a line git wrote once for each side", "# one\n\na\n\nx\n\nb\nc\n\nx\n\nd\n", "# one\n\na\n\nc\n\nx\n\nb\n\nd\n", []string{"# one", "x"}, true},
		{"a spare line three times", "# one\n\nx\nx\nx\n", "# one\n\nx\n", []string{"# one", "x"}, false},
		{"a title line an earlier commit gave", "# three\n# two\n\nfrom a\n", "# three\n\nfrom a\n", []string{"# one", "# two"}, true},
	}
	for _, c := range cases {
		if got := keepsEveryLine(c.current, c.merged, c.spare); got != c.want {
			t.Errorf("%s: keepsEveryLine = %v; want %v", c.name, got, c.want)
		}
	}
}

// Two bodies are the same paragraphs when only the number of blank lines
// between two paragraphs, or the order of the paragraphs, differs.
func TestSameParagraphsIgnoresBlankLinesAndOrder(t *testing.T) {
	t.Parallel()
	cases := []struct {
		a, b string
		want bool
	}{
		{"# one\n\nx\n", "# one\n\n\n\nx\n\n", true},
		{"# one\n\nx", "# one\n\nx\n", true},
		{"", "\n\n", true},
		{"# one\n\nx\ny\n", "# one\n\nx\n\ny\n", false},
		{"# one\nx\n", "# one\n\nx\n", false},
		{"# one\n\nx\n", "# one\n\nx\n\ny\n", false},
		{"# one\n\nx\n", "# one\n\ny\n", false},
		{"\n# one\n", "# one\n", true},
		{"# one\n\nx\n\ny\n", "# one\n\ny\n\nx\n", true},
		{"# one\n\nx\n\nx\n", "# one\n\nx\n", false},
		{"# one\r\n\r\nx\r\n", "# one\r\n\r\n\r\nx\r\n", true},
		{"\nx\ny\n", "x\n\ny\n", false},
	}
	for _, c := range cases {
		if got := sameParagraphs(c.a, c.b); got != c.want {
			t.Errorf("sameParagraphs(%q, %q) = %v; want %v", c.a, c.b, got, c.want)
		}
		if got := sameParagraphs(c.b, c.a); got != c.want {
			t.Errorf("sameParagraphs(%q, %q) = %v; want %v", c.b, c.a, got, c.want)
		}
	}
}

// A body git merges without a conflict is never rewritten: mergeBody has the
// paragraphs git's merge has (sameParagraphs), so the rewrite touches only
// what `merge=union` had to settle. Checked on random bodies against git's own
// three-way merge.
func TestMergeBodyAgreesWithEveryMergeGitMakesWithoutAConflict(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	dir := t.TempDir()
	rng := rand.New(rand.NewPCG(1, 2))
	words := []string{"alpha", "beta", "gamma", "delta", "", "", "## Plan", "- item"}
	body := func() string {
		lines := []string{"# one", ""}
		for range rng.IntN(6) {
			lines = append(lines, words[rng.IntN(len(words))])
		}
		closing := []string{"\n", "\n", "\n", "", "\n\n"}[rng.IntN(5)]
		return strings.Join(lines, "\n") + closing
	}
	edit := func(base string, n int) string {
		lines := strings.Split(base, "\n")
		switch i := rng.IntN(len(lines)); rng.IntN(3) {
		case 0:
			lines[i] = fmt.Sprintf("edited %d", n)
		case 1:
			lines = slices.Delete(lines, i, i+1)
		default:
			lines = slices.Insert(lines, i, fmt.Sprintf("inserted %d", n))
		}
		return strings.Join(lines, "\n")
	}
	plain := func(base string, n int) string {
		side := base
		if rng.IntN(2) == 0 {
			side = strings.Replace(side, "# one", fmt.Sprintf("# title %d", n), 1)
		}
		// One write, or two: a note at the top and one at the end, two notes
		// into the body.
		for write := range 1 + rng.IntN(2) {
			switch pick := rng.IntN(4); {
			case pick == 0:
				// A paragraph written in before a line, as a note into a section is.
				lines := strings.Split(side, "\n")
				at := 1 + rng.IntN(len(lines))
				side = strings.Join(slices.Insert(lines, at, "", fmt.Sprintf("in %d.%d", n, write), ""), "\n")
			case pick == 1 || side == base:
				side = core.AppendParagraph(side, fmt.Sprintf("note %d.%d\n\nits second paragraph", n, write))
			}
		}
		return side
	}
	clean, rewritten := 0, 0
	for n := range 800 {
		base := body()
		upstream, local := plain(base, n), plain(base, n+1000)
		edited := rng.IntN(3)
		switch edited {
		case 0:
			upstream = edit(base, n)
		case 1:
			local = edit(base, n)
		}
		merged, _, _, ok := mergeBody(base, upstream, local)
		if !ok {
			continue
		}
		rewritten++
		// Two sides that only wrote notes and titles: the merge has every line
		// of each, the title line a side kept and the other replaced apart.
		for name, side := range map[string]string{"upstream": upstream, "local": local} {
			if edited == 2 && !keepsEveryLine(side, merged, []string{"# one"}) {
				t.Fatalf("mergeBody has lost a line of %s's\nbase     %q\nupstream %q\nlocal    %q\nmergeBody %q", name, base, upstream, local, merged)
			}
		}
		// `git merge-file <current> <base> <other>`: under a rebase, current is
		// upstream's side. Exit 0 is a merge with no conflict.
		writeFiles(t, dir, map[string]string{"base": base, "upstream": upstream, "local": local})
		cmd := exec.Command(git, "merge-file", "-p", "upstream", "base", "local")
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			continue
		}
		clean++
		if !sameParagraphs(string(out), merged) {
			t.Fatalf("git merged these without a conflict, and mergeBody says otherwise\nbase     %q\nupstream %q\nlocal    %q\ngit      %q\nmergeBody %q",
				base, upstream, local, out, merged)
		}
	}
	if clean < 40 || rewritten < 200 {
		t.Fatalf("%d merges, %d of them clean in git: too few for the comparison to mean anything", rewritten, clean)
	}
	t.Logf("%d merges, %d of them made by git without a conflict", rewritten, clean)
}

// bodyOf is the body of id in clone, as the file holds it.
func bodyOf(t *testing.T, clone, id string) string {
	t.Helper()
	return readFile(t, clone, DirName+"/bodies/"+id+".md")
}

// syncBodies syncs clone, publishing the bodies of ids as the CLI's journal
// would have a plain sync do, and returns the sync's progress and its notes.
func syncBodies(t *testing.T, clone string, ids ...string) (*SyncProgress, string) {
	t.Helper()
	a := openBoard(t, clone)
	p, err := a.Sync(context.Background(), SyncOpts{Bodies: ids})
	if err != nil {
		t.Fatalf("Sync(%s) = %+v, %v", filepath.Base(clone), p, err)
	}
	return p, strings.Join(a.TakeNotes(), "\n")
}

// The first shape, in both orders: one clone notes a task whose body is only
// its title line, the other gives the task another title. The heading follows
// the title, once, in every clone.
func TestSyncKeepsOneTitleLineWhereANoteMeetsANewTitle(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"the note is upstream", "the title is upstream"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			_, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)

			note := func(clone string) {
				if _, err := openBoard(t, clone).AddNote(task.ID, "from a note"); err != nil {
					t.Fatal(err)
				}
			}
			retitle := func(clone string) {
				title := "two"
				if _, _, _, err := openBoard(t, clone).Set(task.ID, SetOpts{Title: &title}); err != nil {
					t.Fatal(err)
				}
			}
			first, second := note, retitle
			if order == "the title is upstream" {
				first, second = retitle, note
			}
			first(cloneA)
			syncBodies(t, cloneA, task.ID)
			second(cloneB)
			p, notes := syncBodies(t, cloneB, task.ID)

			const want = "# two\n\nfrom a note\n"
			if got := bodyOf(t, cloneB, task.ID); got != want {
				t.Fatalf("body = %q; want %q", got, want)
			}
			if !p.Pushed || !slices.Contains(p.CommittedBodies, task.ID) {
				t.Errorf("progress = %+v; want the rewritten body committed and pushed", p)
			}
			if !strings.Contains(notes, "both sides had written the body of "+task.ID) {
				t.Errorf("notes = %q; want the rewrite disclosed", notes)
			}
			if out := gittest.RunGit(t, gittest.GitOrSkip(t), cloneB, "status", "--porcelain"); out != "" {
				t.Errorf("git status = %q; want nothing left uncommitted", out)
			}
			assertNoPullRecord(t, cloneB)
			syncBodies(t, cloneA)
			if got := bodyOf(t, cloneA, task.ID); got != want {
				t.Errorf("body in the other clone = %q; want %q", got, want)
			}
			if got, _, err := openBoard(t, cloneA).Get(task.ID); err != nil || got.Title != "two" {
				t.Errorf("title = %+v, %v; want two", got, err)
			}
		})
	}
}

// An epic's body is the same file: `epic set --title` moves the heading
// `epic add` seeded, and a note from another clone keeps it single.
func TestSyncKeepsOneTitleLineInAnEpicsBody(t *testing.T) {
	t.Parallel()
	_, cloneA, cloneB := setupClones(t)
	epic, err := openBoard(t, cloneA).EpicAdd("one", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA)
	syncBodies(t, cloneB)
	if _, _, err := openBoard(t, cloneA).EpicNote(epic.ID, "from a note"); err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA, epic.ID)
	title := "two"
	if _, _, _, err := openBoard(t, cloneB).EpicSet(epic.ID, EpicSetOpts{Title: &title}); err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneB, epic.ID)

	const want = "# two\n\nfrom a note\n"
	if got := bodyOf(t, cloneB, epic.ID); got != want {
		t.Fatalf("body = %q; want %q", got, want)
	}
	syncBodies(t, cloneA)
	if got := bodyOf(t, cloneA, epic.ID); got != want {
		t.Errorf("body in the other clone = %q; want %q", got, want)
	}
}

// The second shape: two clones note one task. Each note is a paragraph of its
// own, upstream's first.
func TestSyncKeepsABlankLineBetweenTheNotesOfTwoClones(t *testing.T) {
	t.Parallel()
	for _, body := range []string{"", "a paragraph the task had"} {
		t.Run("body="+body, func(t *testing.T) {
			t.Parallel()
			_, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: body})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			before := bodyOf(t, cloneB, task.ID)
			if _, err := openBoard(t, cloneA).AddNote(task.ID, "from a"); err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA, task.ID)
			if _, err := openBoard(t, cloneB).AddNote(task.ID, "from b"); err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneB, task.ID)

			want := core.AppendParagraph(core.AppendParagraph(before, "from a"), "from b")
			if got := bodyOf(t, cloneB, task.ID); got != want {
				t.Fatalf("body = %q; want %q", got, want)
			}
			syncBodies(t, cloneA)
			if got := bodyOf(t, cloneA, task.ID); got != want {
				t.Errorf("body in the other clone = %q; want %q", got, want)
			}
		})
	}
}

// The second shape away from the end: two clones each note into one section,
// or each at the top. git writes the blank line the two notes end with once,
// as it does at the end.
func TestSyncKeepsABlankLineBetweenTwoNotesWrittenInAtOnePlace(t *testing.T) {
	t.Parallel()
	const seeded = "# one\n\n## Log\n\nentry 0\n\n## After\n\ntail\n"
	for _, place := range []struct {
		name string
		note func(b *App, id, text string) error
		want func(first, second string) string
	}{
		{"into one section", func(b *App, id, text string) error {
			_, _, err := b.AddNoteToSection(id, "Log", text)
			return err
		}, func(first, second string) string {
			return "# one\n\n## Log\n\nentry 0\n\n" + first + "\n\n" + second + "\n\n## After\n\ntail\n"
		}},
		{"at the top", func(b *App, id, text string) error {
			_, err := b.PrependNote(id, text)
			return err
		}, func(first, second string) string {
			return "# one\n\n" + first + "\n\n" + second + "\n\n" + strings.TrimPrefix(seeded, "# one\n\n")
		}},
	} {
		t.Run(place.name, func(t *testing.T) {
			t.Parallel()
			_, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: seeded})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			if got := bodyOf(t, cloneB, task.ID); got != seeded {
				t.Fatalf("the seeded body = %q; want %q", got, seeded)
			}
			if err := place.note(openBoard(t, cloneA), task.ID, "from a"); err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA, task.ID)
			if err := place.note(openBoard(t, cloneB), task.ID, "from b"); err != nil {
				t.Fatal(err)
			}
			if _, notes := syncBodies(t, cloneB, task.ID); !strings.Contains(notes, "both sides had written the body of "+task.ID) {
				t.Errorf("the sync did not say it rewrote the body: %q", notes)
			}

			want := place.want("from a", "from b")
			if got := bodyOf(t, cloneB, task.ID); got != want {
				t.Fatalf("body = %q; want %q", got, want)
			}
			syncBodies(t, cloneA)
			if got := bodyOf(t, cloneA, task.ID); got != want {
				t.Errorf("body in the other clone = %q; want %q", got, want)
			}
		})
	}
}

// Two clones each write a note at the top and one at the end of a short body.
// git takes two places both sides wrote at for one when three lines or fewer
// lie between them, and writes those lines once for each side: the paragraph
// the two notes stand around came out twice, and the notes ran together. Each
// note is a paragraph of its own, upstream's first at either place, around the
// one paragraph. A checkout that committed each note by itself has them
// replayed one at a time, which git merges otherwise and sync rewrites alike.
func TestSyncKeepsEachNoteWhereTwoClonesWroteAtTheTopAndAtTheEnd(t *testing.T) {
	t.Parallel()
	for _, commits := range []string{"one commit", "a commit for each note"} {
		t.Run(commits, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: "# one\n\na paragraph the task had\n"})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			write := func(clone, top, end string) {
				t.Helper()
				if _, err := openBoard(t, clone).PrependNote(task.ID, top); err != nil {
					t.Fatal(err)
				}
				if commits != "one commit" {
					gittest.RunGit(t, git, clone, "add", "-A")
					gittest.RunGit(t, git, clone, "commit", "-q", "-m", "a note, committed by hand")
				}
				if _, err := openBoard(t, clone).AddNote(task.ID, end); err != nil {
					t.Fatal(err)
				}
			}
			write(cloneA, "top a", "end a")
			syncBodies(t, cloneA, task.ID)
			write(cloneB, "top b", "end b")
			if _, notes := syncBodies(t, cloneB, task.ID); !strings.Contains(notes, "both sides had written the body of "+task.ID) {
				t.Errorf("the sync did not say it rewrote the body: %q", notes)
			}

			const want = "# one\n\ntop a\n\ntop b\n\na paragraph the task had\n\nend a\n\nend b\n"
			if got := bodyOf(t, cloneB, task.ID); got != want {
				t.Fatalf("body = %q; want %q", got, want)
			}
			if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != "" {
				t.Errorf("git status = %q; want nothing left uncommitted", out)
			}
			syncBodies(t, cloneA)
			if got := bodyOf(t, cloneA, task.ID); got != want {
				t.Errorf("body in the other clone = %q; want %q", got, want)
			}
		})
	}
}

// A task both clones closed and archived, each with a note of its own: the two
// bodies meet in the archive, as two files both sides added, and git merges
// them as it merges any body. The version the two share is the one the board
// held before either archived it, and the notes are two paragraphs there too.
// A pull-only sync leaves the rewrite uncommitted, as it leaves a body's, and
// the plain sync that follows commits it as it commits any file of the archive.
func TestSyncKeepsABlankLineBetweenTheNotesOfTwoClonesInTheArchive(t *testing.T) {
	t.Parallel()
	for _, pullOnly := range []bool{false, true} {
		name := "a plain sync"
		if pullOnly {
			name = "a pull-only sync, then a plain one"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			closeWith := func(clone, note string) {
				t.Helper()
				if _, err := openBoard(t, clone).AddNote(task.ID, note); err != nil {
					t.Fatal(err)
				}
				if _, err := openBoard(t, clone).Done(task.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := openBoard(t, clone).ArchiveIDs([]string{task.ID}, false); err != nil {
					t.Fatal(err)
				}
			}
			path := DirName + "/archive/bodies/" + task.ID + ".md"
			closeWith(cloneA, "closed by a")
			syncBodies(t, cloneA)
			closeWith(cloneB, "closed by b")

			const want = "# one\n\nclosed by a\n\nclosed by b\n"
			if pullOnly {
				// The archive, committed by hand: the rebase replays that commit. One
				// that nothing committed is held through the rebase
				// (TestSyncPullOnlyMergesTheArchiveOfATaskBothClonesArchived).
				gittest.RunGit(t, git, cloneB, "add", "-A")
				gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "closed and archived, committed by hand")
				b := openBoard(t, cloneB)
				if p, err := b.Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil || p.Committed {
					t.Fatalf("Sync --pull-only = %+v, %v; want nothing committed", p, err)
				}
				if got := readFile(t, cloneB, path); got != want {
					t.Fatalf("archived body after the pull-only sync = %q; want %q", got, want)
				}
				if notes := strings.Join(b.TakeNotes(), "\n"); !strings.Contains(notes, "a plain `furrow sync` publishes it") {
					t.Errorf("notes = %q; want the uncommitted rewrite named", notes)
				}
				if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); strings.TrimSpace(out) != "M "+path {
					t.Errorf("git status = %q; want the archived body alone, uncommitted", out)
				}
			}
			p, notes := syncBodies(t, cloneB)
			if got := readFile(t, cloneB, path); got != want {
				t.Fatalf("archived body = %q; want %q", got, want)
			}
			if !p.Committed || !p.Pushed || len(p.PendingBodies) != 0 {
				t.Errorf("progress = %+v; want the rewritten body committed and pushed", p)
			}
			if !pullOnly && !strings.Contains(notes, "both sides had written the body of "+task.ID) {
				t.Errorf("notes = %q; want the rewrite disclosed", notes)
			}
			if out := gittest.RunGit(t, git, cloneB, "status", "--porcelain"); out != "" {
				t.Errorf("git status = %q; want nothing left uncommitted", out)
			}
			assertNoPullRecord(t, cloneB)
			syncBodies(t, cloneA)
			if got := readFile(t, cloneA, path); got != want {
				t.Errorf("archived body in the other clone = %q; want %q", got, want)
			}
		})
	}
}

// The steps a sync-conflict over a title names: take upstream's title and
// sync, then set this checkout's again and sync once more. The first of those
// syncs replays the commit that holds this checkout's title, which meets
// upstream's as it did before, and git kept its line under the heading: two
// title lines, the second one a title the shard no longer had. The body has
// one title line after either sync, with a note upstream or with none (both
// tips then hold one text, and the file git merged is still no side's).
func TestSyncKeepsOneTitleLineThroughTheStepsOfATitleConflict(t *testing.T) {
	t.Parallel()
	for _, upstream := range []string{"a title and a note", "a title alone"} {
		t.Run("upstream wrote "+upstream, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: "# one\n\na paragraph the task had\n"})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			retitle := func(clone, title string) {
				t.Helper()
				if _, _, _, err := openBoard(t, clone).Set(task.ID, SetOpts{Title: &title}); err != nil {
					t.Fatal(err)
				}
			}
			rest := "\n\na paragraph the task had\n"
			retitle(cloneB, "theirs")
			if upstream == "a title and a note" {
				if _, err := openBoard(t, cloneB).AddNote(task.ID, "from b"); err != nil {
					t.Fatal(err)
				}
				rest += "\nfrom b\n"
			}
			syncBodies(t, cloneB, task.ID)

			retitle(cloneA, "mine")
			_, err = openBoard(t, cloneA).Sync(context.Background(), SyncOpts{Bodies: []string{task.ID}})
			if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncConflict {
				t.Fatalf("Sync = %v; want the two titles to stop it as a sync-conflict", err)
			}
			retitle(cloneA, "theirs")
			if _, notes := syncBodies(t, cloneA, task.ID); !strings.Contains(notes, "both sides had written the body of "+task.ID) {
				t.Errorf("the sync did not say it rewrote the body: %q", notes)
			}
			if got, want := bodyOf(t, cloneA, task.ID), "# theirs"+rest; got != want {
				t.Fatalf("body with upstream's title taken = %q; want %q", got, want)
			}
			if out := gittest.RunGit(t, git, cloneA, "status", "--porcelain"); out != "" {
				t.Errorf("git status = %q; want nothing left uncommitted", out)
			}
			retitle(cloneA, "mine")
			syncBodies(t, cloneA, task.ID)
			want := "# mine" + rest
			if got := bodyOf(t, cloneA, task.ID); got != want {
				t.Fatalf("body with this checkout's title set again = %q; want %q", got, want)
			}
			syncBodies(t, cloneB)
			if got := bodyOf(t, cloneB, task.ID); got != want {
				t.Errorf("body in the other clone = %q; want %q", got, want)
			}
		})
	}
}

// A rebase replays this checkout's commits one at a time, so a title one
// commit gave meets upstream's note even when a later commit replaced it or
// took it back, and git keeps its line. That line goes: it is a title this
// checkout gave on the way, which no version of the body holds as text. A line
// written by hand and taken back is not one, and stays as git merged it
// (`furrow edit --help`).
func TestSyncDropsTheTitleLineAnEarlierCommitGave(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name         string
		bodies       []string // what each commit of this checkout holds, in order
		title, want  string
		leftAsMerged bool
	}{
		{name: "a title replaced by another", bodies: []string{"# two\n", "# three\n"}, title: "three", want: "# three\n\nfrom b\n"},
		{name: "a title taken back", bodies: []string{"# two\n", "# one\n"}, title: "one", want: "# one\n\nfrom b\n"},
		{name: "a line written by hand and taken back", bodies: []string{"# one\n# by hand\n", "# one\n"}, title: "one",
			want: "# one\n\nfrom b\n# by hand\n", leftAsMerged: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			task, err := openBoard(t, cloneA).Add("one", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			if _, err := openBoard(t, cloneB).AddNote(task.ID, "from b"); err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneB, task.ID)
			for _, body := range c.bodies {
				a := openBoard(t, cloneA)
				if _, title := core.TitleLine(body); !c.leftAsMerged {
					title = strings.TrimPrefix(title, "# ")
					if _, _, _, err := a.Set(task.ID, SetOpts{Title: &title}); err != nil {
						t.Fatal(err)
					}
				} else if _, _, err := a.SetBody(task.ID, body, nil); err != nil {
					t.Fatal(err)
				}
				if got := bodyOf(t, cloneA, task.ID); got != body {
					t.Fatalf("body before the commit = %q; want %q", got, body)
				}
				gittest.RunGit(t, git, cloneA, "add", "-A")
				gittest.RunGit(t, git, cloneA, "commit", "-q", "-m", "a write, committed by hand")
			}
			_, notes := syncBodies(t, cloneA, task.ID)
			if got := bodyOf(t, cloneA, task.ID); got != c.want {
				t.Fatalf("body = %q; want %q", got, c.want)
			}
			if strings.Contains(notes, "both sides had written") == c.leftAsMerged {
				t.Errorf("notes = %q; want a rewrite disclosed: %v", notes, !c.leftAsMerged)
			}
			if got, _, err := openBoard(t, cloneA).Get(task.ID); err != nil || got.Title != c.title {
				t.Errorf("title = %+v, %v; want %s", got, err, c.title)
			}
			syncBodies(t, cloneB)
			if got := bodyOf(t, cloneB, task.ID); got != c.want {
				t.Errorf("body in the other clone = %q; want %q", got, c.want)
			}
		})
	}
}

// A pull-only sync commits nothing, the rewrite included: it leaves the body
// rewritten and recorded as furrow's write, and the plain sync that follows
// publishes it without being told to.
func TestSyncPullOnlyLeavesTheRewrittenBodyForThePlainSync(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	ctx := context.Background()
	task, err := openBoard(t, cloneA).Add("one", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA)
	syncBodies(t, cloneB)
	if _, err := openBoard(t, cloneA).AddNote(task.ID, "from a"); err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA, task.ID)
	// This checkout's note is committed and not published.
	if _, err := openBoard(t, cloneB).AddNote(task.ID, "from b"); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "add", "-A")
	gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "a note, committed by hand")
	// A write the pull-only sync holds in a commit of its own while it rebases.
	if _, _, _, err := openBoard(t, cloneB).Set(task.ID, SetOpts{AddLabels: []string{"held"}}); err != nil {
		t.Fatal(err)
	}

	b := openBoard(t, cloneB)
	p, err := b.Sync(ctx, SyncOpts{PullOnly: true})
	if err != nil || p.Committed || p.Unpublished == nil || p.Unpublished.Files != 2 {
		t.Fatalf("Sync --pull-only = %+v, %v; want nothing committed, and the shard and the body left to publish", p, err)
	}
	const want = "# one\n\nfrom a\n\nfrom b\n"
	if got := bodyOf(t, cloneB, task.ID); got != want {
		t.Fatalf("body = %q; want %q", got, want)
	}
	if notes := strings.Join(b.TakeNotes(), "\n"); !strings.Contains(notes, "a plain `furrow sync` publishes it") {
		t.Errorf("notes = %q; want the uncommitted rewrite named", notes)
	}

	if p, _ := syncBodies(t, cloneB); !slices.Contains(p.CommittedBodies, task.ID) || len(p.PendingBodies) != 0 {
		t.Fatalf("Sync = %+v; want the rewritten body committed as furrow's own write", p)
	}
	syncBodies(t, cloneA)
	if got := bodyOf(t, cloneA, task.ID); got != want {
		t.Errorf("body in the other clone = %q; want %q", got, want)
	}
}

// What the rewrite leaves alone: a body with an uncommitted edit, which is
// its author's, and a body where git kept a line the rewrite would lose.
func TestSyncLeavesABodyItCannotRewriteAsGitMergedIt(t *testing.T) {
	t.Parallel()
	t.Run("an uncommitted edit", func(t *testing.T) {
		t.Parallel()
		git, cloneA, cloneB := setupClones(t)
		task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: "first\n\nsecond\n\nthird"})
		if err != nil {
			t.Fatal(err)
		}
		syncBodies(t, cloneA)
		syncBodies(t, cloneB)
		if _, err := openBoard(t, cloneA).AddNote(task.ID, "from a"); err != nil {
			t.Fatal(err)
		}
		syncBodies(t, cloneA, task.ID)
		if _, err := openBoard(t, cloneB).AddNote(task.ID, "from b"); err != nil {
			t.Fatal(err)
		}
		gittest.RunGit(t, git, cloneB, "add", "-A")
		gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "a note, committed by hand")
		// Somebody's edit in progress, far from where the notes meet.
		edited := strings.Replace(bodyOf(t, cloneB, task.ID), "first", "first, being edited", 1)
		writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + task.ID + ".md": edited})

		p, notes := syncBodies(t, cloneB)
		got := bodyOf(t, cloneB, task.ID)
		if !strings.Contains(got, "first, being edited") || !strings.Contains(got, "from a\nfrom b\n") {
			t.Fatalf("body = %q; want the edit kept and the notes as git merged them", got)
		}
		if !slices.Contains(p.PendingBodies, task.ID) || strings.Contains(notes, "both sides had written") {
			t.Errorf("progress = %+v, notes = %q; want the body left pending and no rewrite", p, notes)
		}
	})
	t.Run("a line the other side removed", func(t *testing.T) {
		t.Parallel()
		_, cloneA, cloneB := setupClones(t)
		task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: "kept\n\nremoved upstream"})
		if err != nil {
			t.Fatal(err)
		}
		syncBodies(t, cloneA)
		syncBodies(t, cloneB)
		if _, _, err := openBoard(t, cloneA).SetBody(task.ID, "# one\n\nkept\n", nil); err != nil {
			t.Fatal(err)
		}
		syncBodies(t, cloneA, task.ID)
		if _, err := openBoard(t, cloneB).AddNote(task.ID, "from b"); err != nil {
			t.Fatal(err)
		}
		_, notes := syncBodies(t, cloneB, task.ID)
		// `furrow edit --help`: a line one side removed comes back beside the
		// other side's note. That stays git's merge.
		if got := bodyOf(t, cloneB, task.ID); !strings.Contains(got, "removed upstream") || !strings.Contains(got, "from b") {
			t.Fatalf("body = %q; want it as git's line-wise merge left it", got)
		}
		if strings.Contains(notes, "both sides had written") {
			t.Errorf("notes = %q; want no rewrite", notes)
		}
	})
}

// killedAfterItsRebase leaves cloneB as a sync killed right after its pull's
// rebase leaves it: the note of each clone on one task, merged by git alone,
// the commits not pushed, and the pull's record still there.
func killedAfterItsRebase(t *testing.T) (git, cloneA, cloneB, id string) {
	t.Helper()
	git, cloneA, cloneB, id = killedAfterRebasing(t, "# one\n", "# one\n\nfrom a\n", "# one\n\nfrom b\n")
	if got := bodyOf(t, cloneB, id); got != "# one\n\nfrom a\nfrom b\n" {
		t.Fatalf("body = %q; want the two notes as git's merge runs them together", got)
	}
	return git, cloneA, cloneB, id
}

// killedAfterRebasing is killedAfterItsRebase for any body: the task had
// base, cloneA published upstream, and cloneB committed each of local in turn.
func killedAfterRebasing(t *testing.T, base, upstream string, local ...string) (git, cloneA, cloneB, id string) {
	t.Helper()
	git, cloneA, cloneB = setupClones(t)
	task, err := openBoard(t, cloneA).Add("one", AddOpts{Body: base})
	if err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA)
	syncBodies(t, cloneB)
	if got := bodyOf(t, cloneB, task.ID); got != base {
		t.Fatalf("body = %q; want %q", got, base)
	}
	if _, _, err := openBoard(t, cloneA).SetBody(task.ID, upstream, nil); err != nil {
		t.Fatal(err)
	}
	syncBodies(t, cloneA, task.ID)
	// The body alone: a shard both sides wrote stops a rebase that git runs by
	// itself, and sync's resolver is not what this is about.
	for _, text := range local {
		writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + task.ID + ".md": text})
		gittest.RunGit(t, git, cloneB, "commit", "-q", "-a", "-m", "the sync's own commit")
	}
	gittest.RunGit(t, git, cloneB, "fetch", "-q")
	start := gitrepo.PullStart{
		Branch: "main",
		Head:   strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD")),
		Onto:   strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "@{u}")),
	}
	if err := writePullRecord(filepath.Join(cloneB, DirName), start, time.Now()); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, cloneB, "rebase", "-q", "@{u}")
	return git, cloneA, cloneB, task.ID
}

// A sync killed between its rebase and the rewrite leaves the pull's record,
// and the next writer in the checkout does the rewrite before it reads the
// board. The sync after that publishes it.
func TestTheNextWriterRewritesTheBodiesOfASyncKilledAfterItsRebase(t *testing.T) {
	t.Parallel()
	const want = "# one\n\nfrom a\n\nfrom b\n"
	t.Run("a writer, then a sync", func(t *testing.T) {
		t.Parallel()
		_, cloneA, cloneB, id := killedAfterItsRebase(t)
		b := openBoard(t, cloneB)
		unlock, err := b.LockBoard(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		if got := bodyOf(t, cloneB, id); got != want {
			t.Fatalf("body = %q; want %q", got, want)
		}
		assertNoPullRecord(t, cloneB)
		notes := strings.Join(b.TakeNotes(), "\n")
		for _, part := range []string{"an earlier furrow sync stopped after its pull", "the body of " + id, "the next `furrow sync` publishes it"} {
			if !strings.Contains(notes, part) {
				t.Errorf("notes = %q; want %q in them", notes, part)
			}
		}
		if p, _ := syncBodies(t, cloneB); !slices.Contains(p.CommittedBodies, id) || len(p.PendingBodies) != 0 || !p.Pushed {
			t.Fatalf("Sync = %+v; want the rewritten body committed as furrow's own write, and pushed", p)
		}
		syncBodies(t, cloneA)
		if got := bodyOf(t, cloneA, id); got != want {
			t.Errorf("body in the other clone = %q; want %q", got, want)
		}
	})
	t.Run("a sync", func(t *testing.T) {
		t.Parallel()
		_, cloneA, cloneB, id := killedAfterItsRebase(t)
		if p, _ := syncBodies(t, cloneB); !slices.Contains(p.CommittedBodies, id) || !p.Pushed {
			t.Fatalf("Sync = %+v; want the rewritten body committed and pushed", p)
		}
		assertNoPullRecord(t, cloneB)
		syncBodies(t, cloneA)
		if got := bodyOf(t, cloneA, id); got != want {
			t.Errorf("body in the other clone = %q; want %q", got, want)
		}
	})
	// Killed one step later: the body is rewritten on disk, and neither
	// committed nor recorded as furrow's write. Left so, a plain sync would
	// take it for somebody's edit and never publish it.
	t.Run("a sync killed between the write and its commit", func(t *testing.T) {
		t.Parallel()
		_, cloneA, cloneB, id := killedAfterItsRebase(t)
		writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + id + ".md": want})
		if p, _ := syncBodies(t, cloneB); !slices.Contains(p.CommittedBodies, id) || len(p.PendingBodies) != 0 {
			t.Fatalf("Sync = %+v; want the body committed as furrow's own write", p)
		}
		syncBodies(t, cloneA)
		if got := bodyOf(t, cloneA, id); got != want {
			t.Errorf("body in the other clone = %q; want %q", got, want)
		}
	})
	// The same where this checkout's tip is the body the two shared: its
	// commits gave a title and took it back, and upstream's text stands.
	t.Run("a sync killed between the write of upstream's text and its commit", func(t *testing.T) {
		t.Parallel()
		const upstream = "# one\n\nfrom a\n"
		_, cloneA, cloneB, id := killedAfterRebasing(t, "# one\n", upstream, "# two\n", "# one\n")
		if got := bodyOf(t, cloneB, id); !strings.Contains(got, "# two\n") {
			t.Fatalf("body = %q; want the title given on the way in git's merge", got)
		}
		writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + id + ".md": upstream})
		if p, _ := syncBodies(t, cloneB); !slices.Contains(p.CommittedBodies, id) || len(p.PendingBodies) != 0 {
			t.Fatalf("Sync = %+v; want the body committed as furrow's own write", p)
		}
		syncBodies(t, cloneA)
		if got := bodyOf(t, cloneA, id); got != upstream {
			t.Errorf("body in the other clone = %q; want %q", got, upstream)
		}
	})
	// The writer that comes later cannot tell the second copy git wrote of a
	// paragraph from a line somebody wrote, and committed, since the sync was
	// killed. It takes no such line away: the body stays as git merged it.
	t.Run("a paragraph git wrote twice stays", func(t *testing.T) {
		t.Parallel()
		_, _, cloneB, id := killedAfterRebasing(t, "# one\n\npara\n",
			"# one\n\ntop a\n\npara\n\nend a\n", "# one\n\ntop b\n\npara\n\nend b\n")
		asMerged := bodyOf(t, cloneB, id)
		if strings.Count(asMerged, "para\n") != 2 {
			t.Fatalf("body = %q; want the paragraph twice, as git's merge writes it", asMerged)
		}
		b := openBoard(t, cloneB)
		unlock, err := b.LockBoard(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		if got := bodyOf(t, cloneB, id); got != asMerged {
			t.Errorf("body = %q; want it as git merged it, %q", got, asMerged)
		}
		assertNoPullRecord(t, cloneB)
		if notes := strings.Join(b.TakeNotes(), "\n"); strings.Contains(notes, "both sides had written") {
			t.Errorf("notes = %q; want no rewrite", notes)
		}
	})
	// A record whose pull did not go through says nothing of the bodies.
	t.Run("a record of a pull that did not happen", func(t *testing.T) {
		t.Parallel()
		git, _, cloneB, id := killedAfterItsRebase(t)
		// As if the same merge had been made, and published, long before.
		gittest.RunGit(t, git, cloneB, "push", "-q")
		start := gitrepo.PullStart{Branch: "main", Head: strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD")),
			Onto: strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD~1"))}
		if err := writePullRecord(filepath.Join(cloneB, DirName), start, time.Now()); err != nil {
			t.Fatal(err)
		}
		unlock, err := openBoard(t, cloneB).LockBoard(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		if got := bodyOf(t, cloneB, id); got != "# one\n\nfrom a\nfrom b\n" {
			t.Errorf("body = %q; want it untouched", got)
		}
	})
}

// After a sync killed past its rebase, HEAD may hold a commit made since. A
// body that commit changed is no merge of git's where the pull gave it no two
// sides to merge — no clone wrote it, or upstream alone did — and the next
// writer leaves it as committed: a paragraph taken out by hand stays out.
func TestTheNextWriterLeavesABodyCommittedSinceTheKilledSync(t *testing.T) {
	t.Parallel()
	const base = "# x\n\nkeep\n\ndrop me\n"
	for _, c := range []struct{ name, upstream string }{
		{"no clone wrote it", ""},
		{"upstream alone wrote it", "# x\n\nkeep\n\ndrop me\n\nfrom a\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			x, err := openBoard(t, cloneA).Add("x", AddOpts{Body: base})
			if err != nil {
				t.Fatal(err)
			}
			both, err := openBoard(t, cloneA).Add("one", AddOpts{Body: "# one\n"})
			if err != nil {
				t.Fatal(err)
			}
			syncBodies(t, cloneA)
			syncBodies(t, cloneB)
			bodies := map[string]string{both.ID: "# one\n\nfrom a\n"}
			if c.upstream != "" {
				bodies[x.ID] = c.upstream
			}
			for id, body := range bodies {
				if _, _, err := openBoard(t, cloneA).SetBody(id, body, nil); err != nil {
					t.Fatal(err)
				}
			}
			syncBodies(t, cloneA, both.ID, x.ID)
			// The sync's own commit, its pull's record, and its rebase.
			writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + both.ID + ".md": "# one\n\nfrom b\n"})
			gittest.RunGit(t, git, cloneB, "commit", "-q", "-a", "-m", "the sync's own commit")
			gittest.RunGit(t, git, cloneB, "fetch", "-q")
			start := gitrepo.PullStart{
				Branch: "main",
				Head:   strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD")),
				Onto:   strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "@{u}")),
			}
			if err := writePullRecord(filepath.Join(cloneB, DirName), start, time.Now()); err != nil {
				t.Fatal(err)
			}
			gittest.RunGit(t, git, cloneB, "rebase", "-q", "@{u}")
			// Since: a paragraph of x taken out by hand, and committed.
			pulled := bodyOf(t, cloneB, x.ID)
			edited := strings.Replace(pulled, "\n\ndrop me\n", "\n", 1)
			if edited == pulled {
				t.Fatalf("body of x = %q; want %q in it", pulled, "drop me")
			}
			writeFiles(t, cloneB, map[string]string{DirName + "/bodies/" + x.ID + ".md": edited})
			gittest.RunGit(t, git, cloneB, "commit", "-q", "-a", "-m", "by hand")

			b := openBoard(t, cloneB)
			unlock, err := b.LockBoard(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			unlock()
			assertNoPullRecord(t, cloneB)
			if got := bodyOf(t, cloneB, x.ID); got != edited {
				t.Errorf("body of x = %q; want it as committed by hand, %q", got, edited)
			}
			if got := bodyOf(t, cloneB, both.ID); got != "# one\n\nfrom a\n\nfrom b\n" {
				t.Errorf("body both clones wrote = %q; want it rewritten", got)
			}
			notes := strings.Join(b.TakeNotes(), "\n")
			if !strings.Contains(notes, "the body of "+both.ID) || strings.Contains(notes, x.ID) {
				t.Errorf("notes = %q; want the rewrite of %s, and of it alone, named", notes, both.ID)
			}
		})
	}
}

// Several clones note and retitle the same few tasks and sync in any order. A
// note goes to the end of the body or to its top, and a clone now and then
// writes a second one at the other end, or commits what it wrote by hand, so
// that its next sync replays more than one commit. Afterwards every clone
// holds the same bodies, each body has every line that was written to it once
// and its title line once, as the shard has the title, and every note is a
// block of its own.
func TestSyncOfManyClonesKeepsEveryNoteAndOneTitleLine(t *testing.T) {
	t.Parallel()
	manyClonesWrite(t, false)
}

// The same, as the CLI does it: every write is recorded as furrow's (the
// journal), a plain sync is given no body to include, and now and then a
// --pull-only sync runs before it. A note then meets upstream's writes in no
// commit as often as in one, and no body is left pending.
func TestSyncOfManyClonesKeepsEveryNoteThroughPullOnlySyncs(t *testing.T) {
	t.Parallel()
	manyClonesWrite(t, true)
}

// manyClonesWrite is the run of the two tests above; pullOnly makes it the
// second.
func manyClonesWrite(t *testing.T, pullOnly bool) {
	rounds, more := 6, 1
	if os.Getenv("FURROW_SOAK") != "" {
		rounds, more = 60, 2
	}
	git, first, second := setupClones(t)
	clones := []string{first, second}
	for range more {
		clone := filepath.Join(t.TempDir(), "c")
		gittest.RunGit(t, git, filepath.Dir(clone), "clone", "-q", strings.TrimSpace(gittest.RunGit(t, git, first, "remote", "get-url", "origin")), clone)
		for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
			gittest.RunGit(t, git, clone, "config", kv[0], kv[1])
		}
		clones = append(clones, clone)
	}
	var ids []string
	for i := range 3 {
		task, err := openBoard(t, first).Add(fmt.Sprintf("task %d", i), AddOpts{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, task.ID)
	}
	for _, clone := range clones {
		syncBodies(t, clone)
	}

	rng := rand.New(rand.NewPCG(7, uint64(rounds)))
	written := map[string][][]string{} // per task, the notes written to it, line by line
	notes, tops, retitles, byHand, pulls := 0, 0, 0, 0, 0
	// wrote ends a write as the process of a furrow command ends it.
	wrote := func(a *App) {
		if pullOnly {
			a.JournalTouchedBodies(context.Background())
		}
	}
	sync := func(clone string) {
		t.Helper()
		if !pullOnly {
			syncBodies(t, clone, ids...)
			return
		}
		if p, _ := syncBodies(t, clone); len(p.PendingBodies) != 0 {
			t.Fatalf("Sync(%s) = %+v; want no body left pending: furrow wrote them all", filepath.Base(clone), p)
		}
	}
	for round := range rounds {
		for c, clone := range clones {
			// One clone gives titles, every other round: two that set one task's
			// title differently stop the sync with a conflict, which is not what
			// this is about.
			retitle := c == 0 && round%2 == 1
			if !retitle && rng.IntN(4) == 0 {
				continue // this clone sits the round out, and falls behind
			}
			id := ids[rng.IntN(len(ids))]
			if retitle {
				title := fmt.Sprintf("title %d of %s", round, id)
				a := openBoard(t, clone)
				if _, _, _, err := a.Set(id, SetOpts{Title: &title}); err != nil {
					t.Fatal(err)
				}
				wrote(a)
				retitles++
			}
			atTop := rng.IntN(3) == 0
			for write := range 1 + rng.IntN(3)/2 {
				if write > 0 {
					atTop = !atTop
				}
				lines := []string{fmt.Sprintf("note %d.%d by clone %d", round, write, c)}
				if rng.IntN(2) == 0 {
					lines = append(lines, "", fmt.Sprintf("second paragraph of note %d.%d by clone %d", round, write, c))
				}
				a := openBoard(t, clone)
				note := a.AddNote
				if atTop {
					note, tops = a.PrependNote, tops+1
				}
				if _, err := note(id, strings.Join(lines, "\n")); err != nil {
					t.Fatal(err)
				}
				wrote(a)
				written[id] = append(written[id], lines)
				notes++
				if rng.IntN(3) == 0 {
					gittest.RunGit(t, git, clone, "add", "-A")
					gittest.RunGit(t, git, clone, "commit", "-q", "-m", "a write, committed by hand")
					byHand++
				}
			}
		}
		for _, c := range rng.Perm(len(clones)) {
			if pullOnly && rng.IntN(2) == 0 {
				if p, err := openBoard(t, clones[c]).Sync(context.Background(), SyncOpts{PullOnly: true}); err != nil {
					t.Fatalf("Sync --pull-only(%s) = %+v, %v", filepath.Base(clones[c]), p, err)
				}
				pulls++
			}
			if rng.IntN(3) > 0 {
				sync(clones[c])
			}
		}
	}
	for range 2 {
		for _, clone := range clones {
			sync(clone)
		}
	}

	for _, id := range ids {
		body := bodyOf(t, first, id)
		for _, clone := range clones[1:] {
			if got := bodyOf(t, clone, id); got != body {
				t.Fatalf("%s differs between clones:\n%q\n%q", id, body, got)
			}
		}
		task, _, err := openBoard(t, first).Get(id)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
		if lines[0] != "# "+task.Title {
			t.Errorf("%s begins %q; want the title line of %q\n%s", id, lines[0], task.Title, body)
		}
		for i, line := range lines[1:] {
			if strings.HasPrefix(line, "# ") {
				t.Errorf("%s has a second title line, %q, at line %d\n%s", id, line, i+2, body)
			}
		}
		for _, note := range written[id] {
			at := slices.Index(lines, note[0])
			if at < 0 || !slices.Equal(lines[at:min(at+len(note), len(lines))], note) {
				t.Errorf("%s has lost %q, or does not hold it whole\n%s", id, note, body)
				continue
			}
			if lines[at-1] != "" || at+len(note) < len(lines) && lines[at+len(note)] != "" {
				t.Errorf("%s: the note %q is not a block of its own\n%s", id, note[0], body)
			}
		}
		count := 0
		for _, line := range lines {
			if strings.TrimSpace(line) != "" {
				count++
			}
		}
		want := 1
		for _, note := range written[id] {
			want += len(note) - strings.Count(strings.Join(note, "\n"), "\n\n")
		}
		if count != want {
			t.Errorf("%s holds %d lines of text; want %d: the title line and every line written\n%s", id, count, want, body)
		}
	}
	if notes < rounds || tops == 0 || retitles == 0 || byHand == 0 || pullOnly && pulls == 0 {
		t.Fatalf("%d notes, %d of them at the top, %d new titles, %d commits by hand and %d pull-only syncs: too few for the run to mean anything",
			notes, tops, retitles, byHand, pulls)
	}
	lines := 0
	for _, of := range written {
		for _, note := range of {
			lines += len(note) - strings.Count(strings.Join(note, "\n"), "\n\n")
		}
	}
	t.Logf("%d clones, %d rounds: %d notes (%d lines of text), %d of them at the top, %d new titles, %d commits by hand and %d pull-only syncs on %d tasks",
		len(clones), rounds, notes, lines, tops, retitles, byHand, pulls, len(ids))
}
