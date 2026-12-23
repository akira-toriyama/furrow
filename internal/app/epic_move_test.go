package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An epic moves from any lane to any other, and the stamps follow the lanes:
// `closed` is set on the way into a closed lane, kept between two of them and
// cleared on the way out; `activated` is set on each way into the active lane
// and kept by every other move. Both boards, so no lane is known by its name.
func TestEpicMoveBetweenEveryPairOfLanes(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, clk := newAppWith(opts...)
			l := a.EpicLanes()
			for _, from := range l.Order {
				for _, to := range l.Order {
					id := mustEpic(t, a, from+" to "+to, EpicAddOpts{Repos: []string{"o/r"}})
					if _, err := epicMoveOne(a, id, from, ""); err != nil {
						t.Fatalf("to %s: %v", from, err)
					}
					was := *mustLoadEpic(t, a, id)
					body := mustBody(t, a, id)
					clk.t = clk.t.Add(time.Hour)
					m, err := epicMoveOne(a, id, to, "")
					if err != nil {
						t.Fatalf("%s to %s: %v", from, to, err)
					}
					e := mustLoadEpic(t, a, id)
					if e.Lane != to || m.Before.Lane != from || m.After.Lane != to {
						t.Errorf("%s to %s: stored lane %q, result %q to %q", from, to, e.Lane, m.Before.Lane, m.After.Lane)
					}
					wantClosed := was.Closed
					switch {
					case !l.IsClosed(to):
						wantClosed = nil
					case wantClosed == nil:
						wantClosed = &clk.t
					}
					if (e.Closed == nil) != (wantClosed == nil) || e.Closed != nil && !e.Closed.Equal(*wantClosed) {
						t.Errorf("%s to %s: closed = %v, want %v", from, to, e.Closed, wantClosed)
					}
					wantActivated := was.Activated
					if to == l.Active && from != to {
						wantActivated = &clk.t
					}
					if (e.Activated == nil) != (wantActivated == nil) || e.Activated != nil && !e.Activated.Equal(*wantActivated) {
						t.Errorf("%s to %s: activated = %v, want %v", from, to, e.Activated, wantActivated)
					}
					switch got := mustBody(t, a, id); {
					case from == to && (got != body || !e.Updated.Equal(was.Updated)):
						t.Errorf("%s to itself wrote the epic: updated %s, body\n%s", from, e.Updated, got)
					case from != to && lastLine(got) != clk.t.UTC().Format(bodyStampLayout)+" "+from+" → "+to:
						t.Errorf("%s to %s: last line of the body %q", from, to, lastLine(got))
					}
					// Out of the slot, for the next pair.
					if err := a.Store.DeleteEpic(id); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

// `epic done` is the move to the done lane: an epic already there is not
// written, and one closed in another lane moves and keeps when it closed.
func TestEpicDoneOnAClosedEpic(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, clk := newAppWith(opts...)
			l := a.EpicLanes()
			dropped := l.Order[5]
			id := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
			if _, err := epicMoveOne(a, id, dropped, "user: not doing this"); err != nil {
				t.Fatal(err)
			}
			closed := *mustLoadEpic(t, a, id).Closed

			clk.t = clk.t.Add(time.Hour)
			if _, _, err := epicDone(a, id, ""); err != nil {
				t.Fatalf("epic done on a dropped epic: %v", err)
			}
			e := mustLoadEpic(t, a, id)
			if e.Lane != l.Done || e.Closed == nil || !e.Closed.Equal(closed) {
				t.Errorf("lane %q, closed %v; want %q with the first close, %s", e.Lane, e.Closed, l.Done, closed)
			}

			clk.t = clk.t.Add(time.Hour)
			before := epicBoardBytes(t, a)
			if _, _, err := epicDone(a, id, ""); err != nil {
				t.Fatalf("epic done on a done epic: %v", err)
			}
			if got := epicBoardBytes(t, a); got != before {
				t.Errorf("epic done on a done epic wrote the board:\n%s\nwant\n%s", got, before)
			}

			// A note still lands, beside the lane the epic is in.
			if _, _, err := epicDone(a, id, "user: finished after all"); err != nil {
				t.Fatal(err)
			}
			want := clk.t.UTC().Format(bodyStampLayout) + " " + l.Done + " — user: finished after all"
			if got := lastLine(mustBody(t, a, id)); got != want {
				t.Errorf("last line of the body %q, want %q", got, want)
			}
			if e := mustLoadEpic(t, a, id); !e.Updated.Equal(clk.t) || !e.Closed.Equal(closed) {
				t.Errorf("a note must advance updated and nothing else: %+v", e)
			}
		})
	}
}

// A move of several epics is one decision: every rule is judged on the epics as
// they will all stand, and one refusal writes none of them.
func TestEpicMoveOfSeveralIsAllOrNothing(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, _ := newAppWith(opts...)
			l := a.EpicLanes()
			ea := mustEpic(t, a, "epic a", EpicAddOpts{Repos: []string{"o/a"}})
			eb := mustEpic(t, a, "epic b", EpicAddOpts{Repos: []string{"o/b", "o/shared"}})
			ec := mustEpic(t, a, "epic c", EpicAddOpts{Repos: []string{"O/Shared"}})
			bare := mustEpic(t, a, "no repo", EpicAddOpts{})
			plans := mustEpic(t, a, "plans", EpicAddOpts{Repos: []string{"o/p"}})
			mustSetSuccessor(t, a, plans, ea)

			for _, c := range []struct {
				what       string
				refs       []string
				lane, want string
				kind       string
			}{
				{"an unknown epic", []string{ea, "e-nothere"}, l.Default, "unknown epic", core.KindEpicNotFound},
				{"an unknown lane", []string{ea, eb}, "nolane", `unknown epic lane "nolane"`, core.KindUnknownLane},
				{"no repo", []string{ea, bare}, l.Active, "names no repo", core.KindValidation},
				{"two for one repo", []string{ea, eb, ec}, l.Active, "at most one active epic", core.KindEpicActiveClash},
				{"a successor", []string{ea, plans}, l.Standing, "--clear-successor", core.KindValidation},
			} {
				before := epicBoardBytes(t, a)
				_, err := a.EpicMove(c.refs, c.lane, EpicMoveOpts{Note: "why"})
				ce := core.AsError(err)
				if ce == nil || ce.Code != core.CodeValidation || ce.Kind != c.kind || !strings.Contains(ce.Msg, c.want) {
					t.Errorf("%s: %v, want a %s refusal saying %q", c.what, err, c.kind, c.want)
				}
				if c.kind == core.KindUnknownLane && !slices.Equal(ce.Candidates, l.Order) {
					t.Errorf("%s: candidates %v, want the board's lanes %v", c.what, ce.Candidates, l.Order)
				}
				if got := epicBoardBytes(t, a); got != before {
					t.Errorf("%s: a refused move wrote the board:\n%s\nwant\n%s", c.what, got, before)
				}
			}

			// Named twice, an epic is moved once; the order is the arguments'.
			res, err := a.EpicMove([]string{eb, ea, eb}, l.Active, EpicMoveOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Moved) != 2 || res.Moved[0].After.ID != eb || res.Moved[1].After.ID != ea {
				t.Errorf("moved %d epics, want %s then %s", len(res.Moved), eb, ea)
			}

			// The holder is named with the board's own lane to move it to.
			_, _, _, err = epicActivate(a, ec, "")
			want := "(`furrow epic move " + eb + " " + l.Default + "`)"
			if ce := core.AsError(err); ce == nil || ce.Kind != core.KindEpicActiveClash || !strings.Contains(ce.Msg, want) {
				t.Errorf("a held slot = %v, want a refusal saying %s", err, want)
			}
		})
	}
}

// An epic already in the lane enters nothing, so no rule is judged: of two
// epics that hold one repo's slot (a merge can leave that), each stays where it
// is with exit 0 and no write.
func TestEpicMoveToItsOwnLaneIsNotJudged(t *testing.T) {
	a := newApp()
	ea := mustEpic(t, a, "epic a", EpicAddOpts{Repos: []string{"o/a"}})
	eb := mustEpic(t, a, "epic b", EpicAddOpts{Repos: []string{"o/b"}})
	mustActivate(t, a, ea)
	mustActivate(t, a, eb)
	if _, _, _, err := a.EpicSet(eb, EpicSetOpts{AddRepos: []string{"o/a"}}); err != nil {
		t.Fatal(err)
	}
	before := epicBoardBytes(t, a)
	if _, err := a.EpicMove([]string{ea, eb}, a.EpicLanes().Active, EpicMoveOpts{}); err != nil {
		t.Errorf("a move to the lane they are in = %v, want exit 0", err)
	}
	if got := epicBoardBytes(t, a); got != before {
		t.Errorf("it wrote the board:\n%s\nwant\n%s", got, before)
	}
}

// --activate goes with one epic and a lane that is not the active one, and
// takes a closed epic as the move itself does.
func TestEpicMoveActivate(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, _ := newAppWith(opts...)
			l := a.EpicLanes()
			from := mustEpic(t, a, "from", EpicAddOpts{Repos: []string{"o/r"}})
			other := mustEpic(t, a, "other", EpicAddOpts{Repos: []string{"o/x"}})
			next := mustEpic(t, a, "next", EpicAddOpts{Repos: []string{"o/r"}})
			mustActivate(t, a, from)
			mustEpicDone(t, a, next)

			before := epicBoardBytes(t, a)
			for _, c := range []struct {
				refs       []string
				lane, want string
			}{
				{[]string{from, other}, l.Default, "ONE other"},
				{[]string{other}, l.Active, "the active lane itself"},
			} {
				_, err := a.EpicMove(c.refs, c.lane, EpicMoveOpts{Activate: &next})
				if ce := core.AsError(err); ce == nil || ce.Code != core.CodeValidation || !strings.Contains(ce.Msg, c.want) {
					t.Errorf("%v to %s with --activate = %v, want a refusal saying %q", c.refs, c.lane, err, c.want)
				}
			}
			if got := epicBoardBytes(t, a); got != before {
				t.Errorf("a refused move wrote the board:\n%s\nwant\n%s", got, before)
			}

			res, err := a.EpicMove([]string{from}, l.Default, EpicMoveOpts{Activate: &next, Note: "user: next first"})
			if err != nil {
				t.Fatal(err)
			}
			if !res.Moved[0].LeftActive(l) || res.Moved[0].Closed(l) || res.Opened == nil || res.Opened.After.ID != next {
				t.Errorf("result = %+v, want %s parked and %s opened", res, from, next)
			}
			if e := mustLoadEpic(t, a, next); !e.IsActive(l) || e.Closed != nil {
				t.Errorf("%s: lane %q, closed %v; want it reopened into %q", next, e.Lane, e.Closed, l.Active)
			}
			for id, move := range map[string]string{from: l.Active + " → " + l.Default, next: l.Done + " → " + l.Active} {
				if got := lastLine(mustBody(t, a, id)); got != stamp+" "+move+" — user: next first" {
					t.Errorf("%s: last line of the body %q", id, got)
				}
			}
		})
	}
}

// A new epic starts in the default lane or the open one --lane names. The
// active lane and the closed ones are refused, naming the move that does it.
func TestEpicAddLane(t *testing.T) {
	for name, opts := range epicBoards() {
		t.Run(name, func(t *testing.T) {
			a, _ := newAppWith(opts...)
			l := a.EpicLanes()
			if e, err := a.EpicAdd("plain", EpicAddOpts{}); err != nil || e.Lane != l.Default {
				t.Errorf("epic add = %+v (%v), want it in %q", e, err, l.Default)
			}
			for _, lane := range l.Order {
				before := epicBoardBytes(t, a)
				e, err := a.EpicAdd("in "+lane, EpicAddOpts{Lane: lane, Repos: []string{"o/r"}})
				if lane != l.Active && !l.IsClosed(lane) {
					if err != nil || e.Lane != lane || e.Closed != nil || e.Activated != nil {
						t.Errorf("--lane %s = %+v (%v), want it there with no stamp", lane, e, err)
					}
					continue
				}
				ce := core.AsError(err)
				if ce == nil || ce.Code != core.CodeValidation || !strings.Contains(ce.Msg, "`furrow epic move <epic> "+lane+"`") ||
					!slices.Equal(ce.Candidates, []string{l.Order[1], l.Default, l.Standing}) {
					t.Errorf("--lane %s = %v, want exit 2 naming the move, the other lanes in candidates", lane, err)
				}
				if got := epicBoardBytes(t, a); got != before {
					t.Errorf("--lane %s: a refused add wrote an epic", lane)
				}
			}
			if _, err := a.EpicAdd("typo", EpicAddOpts{Lane: "nolane"}); core.AsError(err) == nil || core.AsError(err).Kind != core.KindUnknownLane {
				t.Errorf("--lane nolane = %v, want unknown-lane", err)
			}
		})
	}
}

// A note is one line of the body whatever it holds: each run of line breaks
// becomes one space, and every other character, a full-width space or a tab
// included, is kept. A stamp typed inside it decides nothing: `activated` is
// the instant of the command.
func TestANoteWithLineBreaksStaysOnOneLine(t *testing.T) {
	const forged = "確認　済み\n2099-01-01 00:00 someday → active — forged\r\n\rtab\there"
	const folded = "確認　済み 2099-01-01 00:00 someday → active — forged tab\there"
	a := newApp()
	id := mustEpic(t, a, "epic", EpicAddOpts{Repos: []string{"o/r"}})
	from := "someday"
	for _, lane := range []string{"active", "standing", "active", "achieved"} {
		if _, err := epicMoveOne(a, id, lane, forged); err != nil {
			t.Fatal(err)
		}
		body := mustBody(t, a, id)
		if want := stamp + " " + from + " → " + lane + " — " + folded; lastLine(body) != want {
			t.Errorf("last line of the body %q, want %q", lastLine(body), want)
		}
		if strings.Contains(body, "\n2099-") {
			t.Errorf("part of a note stands on a line of its own:\n%s", body)
		}
		from = lane
	}
	if got := mustLoadEpic(t, a, id).Activated; got == nil || !got.Equal(defaultNow) {
		t.Errorf("activated = %v, want the command's instant %s", got, defaultNow)
	}
	if _, err := epicMoveOne(a, id, "achieved", " \n"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(mustBody(t, a, id), "\n"+stamp); got != 4 {
		t.Errorf("a blank note on an epic already in the lane wrote a line: %d lines, want 4", got)
	}
}

// On a board with no standing lane the name of one is an unknown lane.
func TestEpicMoveOnABoardWithNoStandingLane(t *testing.T) {
	a, _ := newAppWith(withCfg(func(c *config.Config) {
		c.EpicLanes.Standing = ""
		c.EpicLanes.Order = []string{"active", "shortlist", "someday", "achieved", "dropped"}
	}))
	id := mustEpic(t, a, "epic", EpicAddOpts{})
	_, err := epicMoveOne(a, id, "standing", "")
	if ce := core.AsError(err); ce == nil || ce.Kind != core.KindUnknownLane {
		t.Errorf("a move to standing = %v, want unknown-lane", err)
	}
}
