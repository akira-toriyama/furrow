package app

import (
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The occurrence a close mints is created at the instant its predecessor is
// closed, on every close path: `show` finds the occurrence by that equality.
// `set --lane done` read the clock a second time for the occurrence, so under a
// clock that advances between reads its created ran ahead of the closed stamp
// (by one read on a single id, by one more per id in a batch). `updated` is that
// instant too; a `set` over several ids read the clock again for each row's.
func TestACloseMintsTheOccurrenceAtItsClosedInstant(t *testing.T) {
	for _, c := range []struct {
		name  string
		close func(a *App, ids []string) ([]*core.Task, []*RepeatReport, error)
		ids   int
	}{
		{"done", func(a *App, ids []string) ([]*core.Task, []*RepeatReport, error) {
			return a.DoneMany(ids, nil)
		}, 2},
		{"move to done", func(a *App, ids []string) ([]*core.Task, []*RepeatReport, error) {
			return a.MoveMany(ids, a.Cfg.DoneLane, nil)
		}, 2},
		{"apply's close", func(a *App, ids []string) ([]*core.Task, []*RepeatReport, error) {
			res, err := a.ApplyDirectives(DirectiveKeyword+": "+ids[0]+" "+a.Cfg.DoneLane, "", OnMerge, "")
			if err != nil {
				return nil, nil, err
			}
			tk, _, err := a.Get(ids[0])
			return []*core.Task{tk}, []*RepeatReport{res.Outcomes[0].Repeat}, err
		}, 1},
		{"set --lane done", func(a *App, ids []string) ([]*core.Task, []*RepeatReport, error) {
			tk, _, rep, err := a.Set(ids[0], SetOpts{Lane: &a.Cfg.DoneLane})
			return []*core.Task{tk}, []*RepeatReport{rep}, err
		}, 1},
		{"set --lane done over two ids", func(a *App, ids []string) ([]*core.Task, []*RepeatReport, error) {
			return a.SetMany(ids, SetOpts{Lane: &a.Cfg.DoneLane})
		}, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newRepeatApp(time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC))
			a.Clock = &tickingClock{t: time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)}
			var ids []string
			for i := 0; i < c.ids; i++ {
				ids = append(ids, mustAddRepeating(t, a, "水やり", "2026-04-01", "monthly", AddOpts{}).ID)
			}
			closed, reps, err := c.close(a, ids)
			if err != nil {
				t.Fatal(err)
			}
			if len(closed) != c.ids || len(reps) != c.ids {
				t.Fatalf("%d tasks and %d reports for %d ids", len(closed), len(reps), c.ids)
			}
			for i, pred := range closed {
				if pred.Closed == nil || reps[i] == nil || reps[i].Created == nil {
					t.Fatalf("%s: closed %v, report %+v; want a close that minted an occurrence", pred.ID, pred.Closed, reps[i])
				}
				next, _, err := a.Get(*reps[i].Created)
				if err != nil {
					t.Fatal(err)
				}
				if !next.Created.Equal(*pred.Closed) {
					t.Errorf("%s closed %s, its occurrence %s created %s; want one instant",
						pred.ID, pred.Closed.Format(time.RFC3339), next.ID, next.Created.Format(time.RFC3339))
				}
				if !pred.Updated.Equal(*pred.Closed) {
					t.Errorf("%s closed %s and was updated %s; want one instant",
						pred.ID, pred.Closed.Format(time.RFC3339), pred.Updated.Format(time.RFC3339))
				}
			}
		})
	}
}
