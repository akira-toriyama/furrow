package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// endSeries closes id as `furrow set <id> --lane done --clear-repeat` does:
// the rule is dropped and no occurrence is minted.
func endSeries(t *testing.T, b *App, id string) {
	t.Helper()
	done := "done"
	_, _, report, err := b.Set(id, SetOpts{Lane: &done, ClearRepeat: true})
	if err != nil || report != nil && report.Created != nil {
		t.Fatalf("Set --lane done --clear-repeat = %+v, %v; want the series ended and nothing minted", report, err)
	}
}

// closeMinting closes id the usual way and returns the occurrence it minted.
func closeMinting(t *testing.T, b *App, id string) string {
	t.Helper()
	_, reports, err := b.DoneMany([]string{id}, nil)
	if err != nil || len(reports) != 1 || reports[0] == nil || reports[0].Created == nil {
		t.Fatalf("DoneMany = %+v, %v; want one occurrence minted", reports, err)
	}
	return *reports[0].Created
}

// openCarriers lists the open tasks of the clone that carry a repeat rule.
func openCarriers(t *testing.T, clone string) []string {
	t.Helper()
	tasks, err := openBoard(t, clone).List(QueryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tk := range tasks {
		if tk.Repeat != "" && tk.Closed == nil {
			out = append(out, tk.ID)
		}
	}
	return out
}

// One clone ended a series (`set --lane done --clear-repeat`) and the other
// closed the same task the usual way. The occurrence that close minted is a
// shard upstream never held, and the two closes of the task merge — the same
// stamp from two closes in one second, core.MergeAddedShard where both sides
// archived it — so the sync published it without a word, and the series went
// on. It stops before its rebase, as on a fork, and the printed steps end with
// the series ended on both sides.
func TestSyncStopsBeforeCarryingOnASeriesUpstreamEnded(t *testing.T) {
	t.Parallel()
	for _, shape := range []struct {
		name     string
		apart    time.Duration // between the two closes
		archived bool
	}{
		{"both sides archived it", time.Second, true},
		{"both sides archived it, closed in one second", 0, true},
		{"closed in one second", 0, false},
		{"closed a second apart", time.Second, false},
	} {
		t.Run(shape.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
			chore, err := boardAt(t, cloneA, t1).Add("weekly chore", AddOpts{Due: "2026-10-06", Repeat: "weekly"})
			if err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, cloneA)
			syncGoesOn(t, git, cloneB)

			a := boardAt(t, cloneA, t1.Add(time.Minute))
			endSeries(t, a, chore.ID)
			b := boardAt(t, cloneB, t1.Add(time.Minute+shape.apart))
			mine := closeMinting(t, b, chore.ID)
			if shape.archived {
				for _, board := range []*App{a, b} {
					if _, err := board.ArchiveIDs([]string{chore.ID}, false); err != nil {
						t.Fatal(err)
					}
				}
			}
			syncGoesOn(t, git, cloneA)

			fe := syncStops(t, git, cloneB)
			if tree := gittest.RunGit(t, git, cloneB, "ls-tree", "-r", "--name-only", "@{u}"); strings.Contains(tree, mine) {
				t.Fatalf("the sync published %s, the occurrence of a series upstream ended", mine)
			}
			if !shape.archived && shape.apart > 0 {
				// The two stamps differ, and the stop takes upstream's shard first.
				if !strings.Contains(fe.Msg, "checkout @{u} -- .furrow/tasks/"+chore.ID+".json") ||
					!strings.Contains(fe.Msg, "sync holds to it: run after the checkout alone it stops again before rebasing, on the occurrences this checkout still holds") {
					t.Errorf("the stop on two stamps does not take upstream's shard, or does not say what a half-run does:\n%s", fe.Msg)
				}
				gittest.RunGit(t, git, cloneB, "checkout", "@{u}", "--", ".furrow/tasks/"+chore.ID+".json")
				gittest.RunGit(t, git, cloneB, "commit", "-q", "-m", "the first step alone")
				fe = syncStops(t, git, cloneB)
				if strings.Contains(fe.Msg, "checkout @{u}") {
					t.Errorf("the checkout is done, and the message prints it again:\n%s", fe.Msg)
				}
			} else {
				// Before the rebase: the sync's own commit is the tip, upstream's
				// is not under it, and nothing is midway.
				assertNothingBegun(t, git, cloneB, strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-parse", "HEAD")))
				if behind := strings.TrimSpace(gittest.RunGit(t, git, cloneB, "rev-list", "--count", "HEAD..@{u}")); behind == "0" {
					t.Error("the stop came after the rebase: upstream's commits are under HEAD")
				}
			}
			got := conflictDetail[map[string]map[string][]string](fe, "occurrences")[chore.ID]
			if !slices.Equal(got["local"], []string{mine}) || len(got["upstream"]) != 0 {
				t.Errorf("details.occurrences[%s] = %v; want this checkout's %s and none upstream", chore.ID, got, mine)
			}
			for _, want := range []string{
				"which is how a series is ended, while this checkout's close of the same task minted one (" + chore.ID + ": " + mine + " here)",
				"`furrow rm " + mine + " --yes`",
				"upstream ended " + chore.ID + "'s series",
			} {
				if !strings.Contains(fe.Msg, want) {
					t.Errorf("the message lacks %q:\n%s", want, fe.Msg)
				}
			}
			for _, not := range []string{"each minted an occurrence", "the carrier upstream", "rm says that this ends the series"} {
				if strings.Contains(fe.Msg, not) {
					t.Errorf("the message speaks of a fork, with %q, where upstream minted nothing:\n%s", not, fe.Msg)
				}
			}

			if _, err := openBoard(t, cloneB).RemoveTasks([]string{mine}, RemoveOpts{Apply: true}); err != nil {
				t.Fatal(err)
			}
			if notes := seriesNotes(syncGoesOn(t, git, cloneB)); len(notes) != 0 {
				t.Errorf("the sync says a series goes on that both sides ended: %q", notes)
			}
			syncGoesOn(t, git, cloneA)
			for _, clone := range []string{cloneA, cloneB} {
				if open := openCarriers(t, clone); len(open) != 0 {
					t.Errorf("%s still holds %v, open and repeating; want the series ended", clone, open)
				}
			}
		})
	}
}

// seriesNotes picks the lines that say a series goes on out of a sync's notes.
func seriesNotes(a *App) []string {
	return slices.DeleteFunc(a.TakeNotes(), func(n string) bool { return !strings.Contains(n, "series goes on") })
}

// The other way round: this checkout ended the series and upstream closed the
// task the usual way. Upstream's occurrence is published and no step here
// settles it, so the sync goes through — and says that the series goes on,
// with the task that carries it. Two closes in one second leave one shard on
// both sides, which git merges with no stop, and the sync said nothing but
// `incoming: 1 created`; two seconds stop on `closed` first, and the sync
// after the steps says it.
func TestSyncSaysThatASeriesThisCheckoutEndedGoesOnUpstream(t *testing.T) {
	t.Parallel()
	for _, shape := range []struct {
		name     string
		apart    time.Duration // between the two closes
		archived bool
		pullOnly bool
	}{
		{"both sides archived it", time.Second, true, false},
		{"both sides archived it, closed in one second", 0, true, false},
		{"closed in one second", 0, false, false},
		{"closed in one second, pulled with --pull-only", 0, false, true},
		{"closed a second apart", time.Second, false, false},
	} {
		t.Run(shape.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
			chore, err := boardAt(t, cloneA, t1).Add("weekly chore", AddOpts{Due: "2026-10-06", Repeat: "weekly"})
			if err != nil {
				t.Fatal(err)
			}
			plain, err := boardAt(t, cloneA, t1).Add("no series", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, cloneA)
			syncGoesOn(t, git, cloneB)

			a := boardAt(t, cloneA, t1.Add(time.Minute))
			theirs := closeMinting(t, a, chore.ID)
			b := boardAt(t, cloneB, t1.Add(time.Minute+shape.apart))
			endSeries(t, b, chore.ID)
			// A task that never repeated, closed on both sides: its closes merge
			// the same way, and there is nothing to say of it.
			for i, board := range []*App{a, b} {
				board.Clock = &fixedClock{t: t1.Add(2*time.Minute + time.Duration(i)*shape.apart)}
				if _, err := board.Done(plain.ID); err != nil {
					t.Fatal(err)
				}
				if shape.archived {
					if _, err := board.ArchiveIDs([]string{chore.ID, plain.ID}, false); err != nil {
						t.Fatal(err)
					}
				}
			}
			syncGoesOn(t, git, cloneA)

			if !shape.archived && shape.apart > 0 {
				fe := syncStops(t, git, cloneB)
				if !strings.Contains(fe.Msg, "redo the work on "+theirs+", the live task that carries "+chore.ID+"'s series upstream") {
					t.Errorf("the stop on two stamps does not name the task that carries the series:\n%s", fe.Msg)
				}
				gittest.RunGit(t, git, cloneB, "checkout", "@{u}", "--", ".furrow/tasks/"+chore.ID+".json")
			}
			synced := openBoard(t, cloneB)
			p, err := synced.Sync(context.Background(), SyncOpts{PullOnly: shape.pullOnly})
			if err != nil || !p.Pulled || shape.archived && shape.apart > 0 && len(p.MergedShards) != 2 {
				t.Fatalf("Sync = %+v, %v; want the closes merged", p, err)
			}
			said := seriesNotes(synced)
			if len(said) != 1 {
				t.Fatalf("the sync said %q of a series going on; want one line, for %s", said, chore.ID)
			}
			for _, want := range []string{chore.ID + " was closed in this checkout and upstream, and its series goes on", "minted " + theirs, "`furrow set " + theirs + " --clear-repeat`"} {
				if !strings.Contains(said[0], want) {
					t.Errorf("the line lacks %q:\n%s", want, said[0])
				}
			}
			if open := openCarriers(t, cloneB); !slices.Equal(open, []string{theirs}) {
				t.Errorf("open and repeating = %v; want upstream's occurrence %s", open, theirs)
			}
			if shape.archived {
				tk, err := core.UnmarshalTask([]byte(readFile(t, cloneB, ".furrow/archive/tasks/"+chore.ID+".json")))
				if err != nil || tk.Closed == nil || !tk.Closed.Equal(t1.Add(time.Minute)) {
					t.Errorf("the archived task = %+v, %v; want it closed at the first close", tk, err)
				}
			}
			if said := seriesNotes(syncGoesOn(t, git, cloneB)); len(said) != 0 {
				t.Errorf("the next sync says it again: %q", said)
			}
		})
	}
}

// Both sides bound a rule to a task that had none where they diverged, one
// ended its series and the other closed the task the usual way. No rule is
// left on the task for a stop to go by, and the occurrence is a series of the
// other side's own: it is published, whoever syncs first, and the checkout
// that ended its series is told that the other one goes on. Its close is in
// this pull's range when it syncs second, and at the fork already when it had
// synced first.
func TestSyncSaysThatASeriesBegunUpstreamGoesOn(t *testing.T) {
	t.Parallel()
	for _, shape := range []struct {
		name       string
		endedFirst bool          // the side that ended its series syncs first
		inOneWrite bool          // ended by `set --lane done --clear-repeat`, not --clear-repeat and then done
		apart      time.Duration // between the two closes
	}{
		{"the ended side syncs second, closed in one second", false, true, 0},
		{"the ended side syncs second, closed a second apart", false, true, time.Second},
		{"the ended side syncs second, the rule cleared before the close", false, false, time.Second},
		{"the ended side syncs first, closed in one second", true, true, 0},
		{"the ended side syncs first, closed a second apart", true, true, time.Second},
		{"the ended side syncs first, the rule cleared before the close", true, false, time.Second},
	} {
		t.Run(shape.name, func(t *testing.T) {
			t.Parallel()
			git, minting, ending := setupClones(t)
			t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
			task, err := boardAt(t, minting, t1).Add("a plain task", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, minting)
			syncGoesOn(t, git, ending)

			due, rule := "2026-10-06", "weekly"
			m, e := boardAt(t, minting, t1.Add(time.Minute)), boardAt(t, ending, t1.Add(time.Minute))
			for _, board := range []*App{m, e} {
				if _, _, _, err := board.Set(task.ID, SetOpts{Due: &due, Repeat: &rule}); err != nil {
					t.Fatal(err)
				}
			}
			m.Clock = &fixedClock{t: t1.Add(2 * time.Minute)}
			carrier := closeMinting(t, m, task.ID)
			e.Clock = &fixedClock{t: t1.Add(2*time.Minute + shape.apart)}
			if shape.inOneWrite {
				endSeries(t, e, task.ID)
			} else {
				if _, _, _, err := e.Set(task.ID, SetOpts{ClearRepeat: true}); err != nil {
					t.Fatal(err)
				}
				if _, err := e.Done(task.ID); err != nil {
					t.Fatal(err)
				}
			}

			var said []string
			if shape.endedFirst {
				syncGoesOn(t, git, ending)
			}
			if notes := seriesNotes(syncGoesOn(t, git, minting)); len(notes) != 0 {
				t.Errorf("the side whose series it is was told that it goes on: %q", notes)
			}
			said = seriesNotes(syncGoesOn(t, git, ending))
			if len(said) != 1 {
				t.Fatalf("the sync said %q of a series going on; want one line, for %s", said, task.ID)
			}
			for _, want := range []string{
				task.ID + " was closed in this checkout, and a series goes on that upstream began on it",
				"minted " + carrier, "`furrow set " + carrier + " --clear-repeat`",
			} {
				if !strings.Contains(said[0], want) {
					t.Errorf("the line lacks %q:\n%s", want, said[0])
				}
			}
			if open := openCarriers(t, ending); !slices.Equal(open, []string{carrier}) {
				t.Errorf("open and repeating = %v; want %s", open, carrier)
			}
			if said := seriesNotes(syncGoesOn(t, git, ending)); len(said) != 0 {
				t.Errorf("the next sync says it again: %q", said)
			}
		})
	}
}

// bite-exempt: guards an exception of the line TestSyncSaysThatASeriesBegunUpstreamGoesOn
// pins, which the source before it never says. A task that was closed where the
// two sides diverged, and that upstream reopened, bound a rule to and closed
// again, is upstream's own work: this checkout's old close ended nothing, and
// the pull says nothing of a series.
func TestSyncSaysNothingOfASeriesUpstreamBeganOnAReopenedTask(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
	old, err := boardAt(t, cloneB, t1).Add("closed long ago", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := boardAt(t, cloneB, t1.Add(time.Minute)).Done(old.ID); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneB)
	syncGoesOn(t, git, cloneA)

	a := boardAt(t, cloneA, t1.Add(time.Hour))
	inbox, due, rule := "inbox", "2026-10-06", "weekly"
	if _, _, _, err := a.Set(old.ID, SetOpts{Lane: &inbox, Due: &due, Repeat: &rule}); err != nil {
		t.Fatal(err)
	}
	carrier := closeMinting(t, a, old.ID)
	syncGoesOn(t, git, cloneA)

	if said := seriesNotes(syncGoesOn(t, git, cloneB)); len(said) != 0 {
		t.Errorf("the sync said %q of a task upstream reopened", said)
	}
	if open := openCarriers(t, cloneB); !slices.Equal(open, []string{carrier}) {
		t.Errorf("open and repeating = %v; want %s", open, carrier)
	}
}

// A task upstream holds closed as the merge base did is no series upstream
// ended: reopening it here, binding a rule and closing it again is this
// checkout's work alone, and the sync publishes the occurrence.
func TestSyncPublishesAnOccurrenceOfATaskUpstreamDidNotClose(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
	a := boardAt(t, cloneA, t1)
	old, err := a.Add("closed long ago", AddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Done(old.ID); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneA)
	syncGoesOn(t, git, cloneB)

	if _, err := boardAt(t, cloneA, t1.Add(time.Minute)).Add("upstream's own work", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	syncGoesOn(t, git, cloneA)
	b := boardAt(t, cloneB, t1.Add(2*time.Minute))
	inbox, due, rule := "inbox", "2026-10-06", "weekly"
	if _, _, _, err := b.Set(old.ID, SetOpts{Lane: &inbox, Due: &due, Repeat: &rule}); err != nil {
		t.Fatal(err)
	}
	mine := closeMinting(t, b, old.ID)

	syncGoesOn(t, git, cloneB)
	if open := openCarriers(t, cloneB); !slices.Equal(open, []string{mine}) {
		t.Errorf("open and repeating = %v; want this checkout's occurrence %s published", open, mine)
	}
}

// A series this checkout began is no series upstream ended: the task had no
// rule where the two diverged, and upstream's close of it ended nothing. The
// sync publishes the occurrence, as it did before there was a stop for an
// ended series, and says nothing of a series going on.
func TestSyncPublishesTheOccurrenceOfASeriesThisCheckoutBegan(t *testing.T) {
	t.Parallel()
	for _, shape := range []struct {
		name     string
		apart    time.Duration // between the two closes
		archived bool
	}{
		{"both sides archived it", time.Second, true},
		{"closed in one second", 0, false},
	} {
		t.Run(shape.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			t1 := time.Date(2026, 10, 5, 4, 47, 41, 0, time.UTC)
			task, err := boardAt(t, cloneA, t1).Add("a plain task", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, cloneA)
			syncGoesOn(t, git, cloneB)

			a := boardAt(t, cloneA, t1.Add(time.Minute))
			if _, err := a.Done(task.ID); err != nil {
				t.Fatal(err)
			}
			b := boardAt(t, cloneB, t1.Add(time.Minute+shape.apart))
			due, rule := "2026-10-06", "weekly"
			if _, _, _, err := b.Set(task.ID, SetOpts{Due: &due, Repeat: &rule}); err != nil {
				t.Fatal(err)
			}
			mine := closeMinting(t, b, task.ID)
			if shape.archived {
				for _, board := range []*App{a, b} {
					if _, err := board.ArchiveIDs([]string{task.ID}, false); err != nil {
						t.Fatal(err)
					}
				}
			}
			syncGoesOn(t, git, cloneA)

			if notes := seriesNotes(syncGoesOn(t, git, cloneB)); len(notes) != 0 {
				t.Errorf("the sync says a series goes on that upstream never had: %q", notes)
			}
			if open := openCarriers(t, cloneB); !slices.Equal(open, []string{mine}) {
				t.Errorf("open and repeating = %v; want this checkout's occurrence %s published", open, mine)
			}
		})
	}
}
