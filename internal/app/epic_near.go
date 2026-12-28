package app

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// epicCandidateLimit caps the candidates of an epic ref that names no epic. A
// board only ever gains epics, so the whole list grows without bound, and one
// slip would print all of it.
const epicCandidateLimit = 5

// epicNotFound is the miss of every epic ref, whichever path resolved it: the
// epics nearest to ref as the candidates, nearest first. The message counts the
// board when they are not all of it, so a cut list never reads as the board.
func epicNotFound(ref string, epics []core.Epic, lanes core.EpicLanes) *core.Error {
	near := nearestEpics(ref, epics, lanes, epicCandidateLimit)
	msg := fmt.Sprintf("unknown epic %q", ref)
	if len(near) < len(epics) {
		msg += fmt.Sprintf(" (candidates holds the %d nearest of %d epics; `furrow epic ls --all-repos` lists the open ones)", len(near), len(epics))
	}
	return &core.Error{Code: core.CodeValidation, Kind: core.KindEpicNotFound, Msg: msg, Candidates: near}
}

// nearestEpics is the ids of the n epics whose id or title comes closest to
// ref, nearest first. On a tie an id beats a title (a title can quote another
// epic's id), an open epic a closed one, and then the lower id.
func nearestEpics(ref string, epics []core.Epic, lanes core.EpicLanes, n int) []string {
	type hit struct {
		id      string
		dist    int
		byTitle bool
		closed  bool
	}
	want := []rune(strings.ToLower(ref))
	hits := make([]hit, 0, len(epics))
	for i := range epics {
		e := &epics[i]
		h := hit{id: e.ID, dist: refDistance(want, []rune(strings.ToLower(e.ID)), false), closed: !e.IsOpen(lanes)}
		if d := refDistance(want, []rune(strings.ToLower(e.Title)), true); d < h.dist {
			h.dist, h.byTitle = d, true
		}
		hits = append(hits, h)
	}
	later := func(a, b bool) int {
		switch {
		case a == b:
			return 0
		case a:
			return 1
		}
		return -1
	}
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(a.dist, b.dist), later(a.byTitle, b.byTitle), later(a.closed, b.closed), cmp.Compare(a.id, b.id))
	})
	ids := make([]string, 0, min(n, len(hits)))
	for _, h := range hits[:min(n, len(hits))] {
		ids = append(ids, h.id)
	}
	return ids
}

// refDistance is the edit distance (insert, delete, substitute, swap two
// neighbours) from ref to the part of s the resolver would have matched: a
// prefix of s, or any run of it when anywhere is set. An id resolves by prefix
// and a title by substring, so what follows the match costs nothing, nor does
// what precedes it in a title.
func refDistance(ref, s []rune, anywhere bool) int {
	prev2, prev, cur := make([]int, len(s)+1), make([]int, len(s)+1), make([]int, len(s)+1)
	if !anywhere {
		for j := range prev {
			prev[j] = j
		}
	}
	for i, r := range ref {
		cur[0] = i + 1
		for j, c := range s {
			d := prev[j]
			if r != c {
				d++
			}
			d = min(d, prev[j+1]+1, cur[j]+1)
			if i > 0 && j > 0 && r == s[j-1] && ref[i-1] == c {
				d = min(d, prev2[j-1]+1)
			}
			cur[j+1] = d
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return slices.Min(prev)
}
