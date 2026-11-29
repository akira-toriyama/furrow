package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// liveCarriers is the ids of the tasks holding a repeat rule, sorted. A closed
// task holds none (the close consumes it), so these are the open ones.
func liveCarriers(t *testing.T) []string {
	t.Helper()
	out := mustRun(t, "--json", "ls", "-q", "has:repeat")
	var rows []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("ls --json: %v\n%s", err, out)
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	return ids
}

// wantCarriers asserts which tasks hold a rule, in any order.
func wantCarriers(t *testing.T, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := liveCarriers(t); !slices.Equal(got, want) {
		t.Errorf("tasks holding a rule = %v, want %v", got, want)
	}
}

// ruleOf is the stored rule and lane of one task.
func ruleOf(t *testing.T, id string) (rule, lane string) {
	t.Helper()
	out := mustRun(t, "--json", "show", id, "--no-body")
	var rows []struct {
		Repeat string `json:"repeat"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("show %s --json: %v\n%s", id, err, out)
	}
	return rows[0].Repeat, rows[0].Status
}

// linkPrevious hand-writes id's body so its first line names prev as the task
// whose close minted it — the edit (or merge) no furrow command makes.
func linkPrevious(t *testing.T, id, prev string) {
	t.Helper()
	path := filepath.Join(os.Getenv(app.EnvDir), "bodies", id+".md")
	if err := os.WriteFile(path, []byte("previous: [["+prev+"]]\n\nby hand\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// forkFindings is `lint --json --code repeat-fork <args>`: the findings and the
// exit code. Only the array on stdout is decoded — lintProblems takes any
// output holding the word "error" for an error envelope, which every
// error-level finding does.
func forkFindings(t *testing.T, args ...string) ([]core.Problem, int) {
	t.Helper()
	stdout, stderr, code := runSplit(t, append([]string{"--json", "lint", "--code", "repeat-fork"}, args...)...)
	var ps []core.Problem
	if err := json.NewDecoder(strings.NewReader(stdout)).Decode(&ps); err != nil {
		t.Fatalf("lint --json --code repeat-fork printed no finding array: %v\n%s%s", err, stdout, stderr)
	}
	return ps, code
}

// wantForkRefusal asserts fe is the exit-2 refusal of a rule bound above
// carrier: it names the carrier and the write that changes the series there
// (rule as the shell would take it), and offers removing the carrier exactly
// when it is the task's own occurrence.
func wantForkRefusal(t *testing.T, fe *core.Error, carrier, rule string, offersRm bool) {
	t.Helper()
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("want an exit-2 refusal naming %s, got %+v", carrier, fe)
	}
	if set := "`furrow set " + carrier + " --repeat " + rule + "`"; !strings.Contains(fe.Msg, set) {
		t.Errorf("refusal does not print %s:\n%s", set, fe.Msg)
	}
	if rm := "`furrow rm " + carrier + " --yes`"; strings.Contains(fe.Msg, rm) != offersRm {
		t.Errorf("refusal prints %s = %v, want %v:\n%s", rm, !offersRm, offersRm, fe.Msg)
	}
	if strings.Contains(fe.Msg, "reopen it first") {
		t.Errorf("refusal sends the operator to the reopen that forks the series:\n%s", fe.Msg)
	}
}

// Close, reopen, `set --repeat`, close: every step exited 0, lint stayed
// clean, and the series ran on two tasks from then on (t-08ee). The bind is
// refused wherever a live occurrence already carries the series further down,
// through every door that reaches a set, and nothing is written.
func TestSetRepeatRefusesARuleAboveTheLiveCarrier(t *testing.T) {
	for _, c := range []struct {
		name string
		// build returns the task the rule is bound onto and the live carrier
		// below it.
		build    func(t *testing.T) (pred, carrier string)
		set      func(pred string) []string
		rule     string
		offersRm bool
	}{
		{
			name: "reopened predecessor",
			build: func(t *testing.T) (string, string) {
				pred := addSeries(t, "chore")
				next := mintedBy(t, "done", pred)[0]
				mustRun(t, "move", pred, "inbox")
				return pred, next
			},
			set:      func(pred string) []string { return []string{"set", pred, "--repeat", "weekly"} },
			rule:     "weekly",
			offersRm: true,
		},
		{
			name: "predecessor still closed",
			build: func(t *testing.T) (string, string) {
				pred := addSeries(t, "chore")
				return pred, mintedBy(t, "done", pred)[0]
			},
			set:      func(pred string) []string { return []string{"set", pred, "--repeat", "weekly"} },
			rule:     "weekly",
			offersRm: true,
		},
		{
			name: "carrier beyond a closed middle link",
			build: func(t *testing.T) (string, string) {
				pred := addSeries(t, "chore")
				mid := mintedBy(t, "done", pred)[0]
				last := mintedBy(t, "done", mid)[0]
				mustRun(t, "move", pred, "inbox")
				return pred, last
			},
			set:  func(pred string) []string { return []string{"set", pred, "--repeat", "weekly"} },
			rule: "weekly",
		},
		{
			name: "a rule of several words is printed as one shell word",
			build: func(t *testing.T) (string, string) {
				pred := addSeries(t, "chore")
				next := mintedBy(t, "done", pred)[0]
				mustRun(t, "move", pred, "inbox")
				return pred, next
			},
			set:      func(pred string) []string { return []string{"set", pred, "--repeat", "every 2 weeks"} },
			rule:     `"every 2 weeks"`,
			offersRm: true,
		},
		{
			name: "bound and closed in one write",
			build: func(t *testing.T) (string, string) {
				pred := addSeries(t, "chore")
				next := mintedBy(t, "done", pred)[0]
				mustRun(t, "move", pred, "inbox")
				return pred, next
			},
			set:      func(pred string) []string { return []string{"set", pred, "--repeat", "weekly", "-s", "done"} },
			rule:     "weekly",
			offersRm: true,
		},
		{
			name: "a selection applied with --yes",
			build: func(t *testing.T) (string, string) {
				pred := addSeries(t, "chore")
				next := mintedBy(t, "done", pred)[0]
				mustRun(t, "move", pred, "inbox")
				return pred, next
			},
			set: func(string) []string {
				return []string{"set", "-q", "has:due no:repeat", "--repeat", "weekly", "--yes"}
			},
			rule:     "weekly",
			offersRm: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			pred, carrier := c.build(t)
			_, laneBefore := ruleOf(t, pred)

			fe, _ := runErr(t, c.set(pred)...)
			wantForkRefusal(t, fe, carrier, c.rule, c.offersRm)

			wantCarriers(t, carrier)
			if rule, lane := ruleOf(t, pred); rule != "" || lane != laneBefore {
				t.Errorf("the refused set wrote: %s is {repeat %q, lane %s}, was {\"\", %s}", pred, rule, lane, laneBefore)
			}
		})
	}
}

// The refusal is the whole write's: a row that could take the rule is not
// written beside the one that cannot — nor is a fork made INSIDE one write,
// where the occurrence's row closes first and its rule is by then on a task
// the index does not hold yet.
func TestSetRepeatForkRefusalIsAllOrNothing(t *testing.T) {
	t.Run("an unrelated row is not written", func(t *testing.T) {
		initStore(t)
		other := addSeries(t, "other")
		pred := addSeries(t, "chore")
		next := mintedBy(t, "done", pred)[0]
		mustRun(t, "move", pred, "inbox")

		fe, _ := runErr(t, "set", other, pred, "--repeat", "weekly")
		wantForkRefusal(t, fe, next, "weekly", true)
		if rule, _ := ruleOf(t, other); !strings.Contains(rule, "FREQ=DAILY") {
			t.Errorf("the refused write changed %s's rule to %q", other, rule)
		}
		wantCarriers(t, other, next)
	})

	t.Run("the occurrence and its predecessor closed in one write", func(t *testing.T) {
		initStore(t)
		pred := addSeries(t, "chore")
		next := mintedBy(t, "done", pred)[0]
		mustRun(t, "move", pred, "inbox")

		fe, _ := runErr(t, "set", next, pred, "--repeat", "weekly", "-s", "done")
		wantForkRefusal(t, fe, next, "weekly", true)
		wantCarriers(t, next)
		for _, id := range []string{pred, next} {
			if _, lane := ruleOf(t, id); lane != "inbox" {
				t.Errorf("the refused write closed %s (lane %s)", id, lane)
			}
		}
	})
}

// Both ways out the refusal prints work, and a task whose series no longer
// runs anywhere takes a rule again: the refusal is about a live carrier, not
// about having repeated once.
func TestSetRepeatBindsOnceNoLiveCarrierRunsBelow(t *testing.T) {
	// forked returns a reopened predecessor and its open occurrence, after
	// checking the bind is refused while that occurrence carries the series.
	forked := func(t *testing.T) (pred, next string) {
		t.Helper()
		initStore(t)
		pred = addSeries(t, "chore")
		next = mintedBy(t, "done", pred)[0]
		mustRun(t, "move", pred, "inbox")
		fe, _ := runErr(t, "set", pred, "--repeat", "weekly")
		wantForkRefusal(t, fe, next, "weekly", true)
		return pred, next
	}

	t.Run("the occurrence removed, the series runs from the predecessor again", func(t *testing.T) {
		pred, next := forked(t)
		mustRun(t, "rm", next, "--yes")
		mustRun(t, "set", pred, "--repeat", "weekly")
		wantCarriers(t, pred)
	})

	t.Run("the rule changed where the series lives", func(t *testing.T) {
		pred, next := forked(t)
		mustRun(t, "set", next, "--repeat", "weekly")
		if rule, _ := ruleOf(t, next); !strings.Contains(rule, "FREQ=WEEKLY") {
			t.Errorf("%s's rule = %q, want the weekly one", next, rule)
		}
		wantCarriers(t, next)
		if rule, _ := ruleOf(t, pred); rule != "" {
			t.Errorf("%s took a rule (%q) from a set of %s", pred, rule, next)
		}
	})

	t.Run("the occurrence kept as a one-off", func(t *testing.T) {
		pred, next := forked(t)
		mustRun(t, "set", next, "--clear-repeat")
		mustRun(t, "set", pred, "--repeat", "weekly")
		wantCarriers(t, pred)
	})

	t.Run("a series that completed", func(t *testing.T) {
		initStore(t)
		// A due no clock has passed: the first close mints the second and
		// last occurrence instead of settling the whole count at once.
		pred := addTask(t, "twice", "--due", "2099-01-01", "--repeat", "daily for 2 times")
		last := mintedBy(t, "done", pred)[0]
		mustRun(t, "done", last)
		wantCarriers(t)
		mustRun(t, "move", pred, "inbox")
		mustRun(t, "set", pred, "--repeat", "daily")
		wantCarriers(t, pred)
	})
}

// A selection's preview must not promise the write --yes refuses: the row
// above a live carrier is marked, the count says nothing will be written, and
// a `-s done` riding along promises no occurrence.
func TestSetRepeatPreviewMarksTheRowAboveALiveCarrier(t *testing.T) {
	initStore(t)
	pred := addSeries(t, "chore")
	next := mintedBy(t, "done", pred)[0]
	mustRun(t, "move", pred, "inbox")

	human := mustRun(t, "set", "-q", "has:due", "--repeat", "weekly")
	if want := "would set 0 of 2 task(s)"; !strings.Contains(human, want) {
		t.Errorf("preview does not say %q:\n%s", want, human)
	}
	if want := "its series runs on " + next + " — refused"; !strings.Contains(human, want) {
		t.Errorf("preview does not tag %s with %q:\n%s", pred, want, human)
	}

	type preview struct {
		Refused []string          `json:"refused"`
		Series  []json.RawMessage `json:"series"`
	}
	read := func(args ...string) preview {
		t.Helper()
		out := mustRun(t, append([]string{"--json"}, args...)...)
		var p preview
		if err := json.Unmarshal([]byte(out), &p); err != nil {
			t.Fatalf("%v --json: %v\n%s", args, err, out)
		}
		return p
	}
	if p := read("set", "-q", "has:due", "--repeat", "weekly"); !slices.Equal(p.Refused, []string{pred}) {
		t.Errorf("preview refused = %v, want [%s]", p.Refused, pred)
	}

	closing := []string{"set", "-q", "has:due", "--repeat", "weekly", "-s", "done"}
	if out := mustRun(t, closing...); strings.Contains(out, tagWillRepeat) || strings.Contains(out, tagWillComplete) {
		t.Errorf("preview promises a series step of a write --yes refuses:\n%s", out)
	}
	if p := read(closing...); len(p.Series) != 0 || !slices.Equal(p.Refused, []string{pred}) {
		t.Errorf("closing preview = {refused %v, series %s}, want {[%s], none}", p.Refused, p.Series, pred)
	}
}

// lint is the net under the write-time refusal: a series is a lineage of
// `previous:` back-links, and one finding names every open task carrying a
// rule in it — whether one descends from the other or both from a third, with
// the chain read through archive/, which the write does not open. It is not
// inferred from an equal rule and anchor.
func TestLintReportsASeriesCarriedByMoreThanOneTask(t *testing.T) {
	for _, c := range []struct {
		name string
		// build returns the carriers the finding must name (none = no finding)
		// and the task their links meet at ("" = not asserted).
		build func(t *testing.T) (carriers []string, origin string)
	}{
		{"an occurrence and the task its link names", func(t *testing.T) ([]string, string) {
			a, b := addSeries(t, "a"), addSeries(t, "b")
			linkPrevious(t, b, a)
			return []string{a, b}, a
		}},
		{"two occurrences of one predecessor", func(t *testing.T) ([]string, string) {
			pred := addSeries(t, "chore")
			first := mintedBy(t, "done", pred)[0]
			second := addSeries(t, "chore")
			linkPrevious(t, second, pred)
			return []string{first, second}, pred
		}},
		{"two occurrences of a task that is gone", func(t *testing.T) ([]string, string) {
			a, b := addSeries(t, "a"), addSeries(t, "b")
			linkPrevious(t, a, "t-gone0")
			linkPrevious(t, b, "t-gone0")
			return []string{a, b}, "t-gone0"
		}},
		{"three carriers, one finding", func(t *testing.T) ([]string, string) {
			a, b, c := addSeries(t, "a"), addSeries(t, "b"), addSeries(t, "c")
			linkPrevious(t, b, a)
			linkPrevious(t, c, b)
			return []string{a, b, c}, a
		}},
		{"links in a loop", func(t *testing.T) ([]string, string) {
			a, b := addSeries(t, "a"), addSeries(t, "b")
			linkPrevious(t, a, b)
			linkPrevious(t, b, a)
			return []string{a, b}, ""
		}},
		{"a chain through the archive, which the write does not open", func(t *testing.T) ([]string, string) {
			pred := addSeries(t, "chore")
			mid := mintedBy(t, "done", pred)[0]
			last := mintedBy(t, "done", mid)[0]
			mustRun(t, "archive", mid, "--yes")
			mustRun(t, "move", pred, "inbox")
			mustRun(t, "set", pred, "--repeat", "daily")
			return []string{pred, last}, pred
		}},
		{"a chain handed on cleanly", func(t *testing.T) ([]string, string) {
			pred := addSeries(t, "chore")
			mid := mintedBy(t, "done", pred)[0]
			mintedBy(t, "done", mid)
			return nil, ""
		}},
		{"two series sharing a rule and an anchor", func(t *testing.T) ([]string, string) {
			addSeries(t, "a")
			addSeries(t, "a")
			return nil, ""
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			carriers, origin := c.build(t)
			slices.Sort(carriers)

			ps, code := forkFindings(t)
			if len(carriers) == 0 {
				if len(ps) != 0 || code != int(core.CodeOK) {
					t.Fatalf("lint --code repeat-fork = %v (exit %d), want nothing", ps, code)
				}
				return
			}
			if len(ps) != 1 || code != int(core.CodeValidation) {
				t.Fatalf("lint --code repeat-fork = %v (exit %d), want one error finding", ps, code)
			}
			p := ps[0]
			if p.Severity != core.SevError || p.ID != carriers[0] {
				t.Errorf("finding = {%v, id %s}, want {error, id %s}", p.Severity, p.ID, carriers[0])
			}
			if list := strings.Join(carriers, ", "); !strings.Contains(p.Msg, list) {
				t.Errorf("finding does not name every carrier (%s):\n%s", list, p.Msg)
			}
			if origin != "" && !strings.Contains(p.Msg, "meet at "+origin) {
				t.Errorf("finding does not name where the links meet (%s):\n%s", origin, p.Msg)
			}
			for _, way := range []string{"`furrow rm <id> --yes`", "`furrow set <id> --clear-repeat`"} {
				if !strings.Contains(p.Msg, way) {
					t.Errorf("finding does not print %s:\n%s", way, p.Msg)
				}
			}
		})
	}
}

// repeat-fork is a lint code like any other: the filter flags take it, and
// [lint.severity] re-levels it for a board.
func TestLintRepeatForkFollowsTheFiltersAndTheBoardsSeverity(t *testing.T) {
	initStore(t)
	a, b := addSeries(t, "a"), addSeries(t, "b")
	linkPrevious(t, b, a)

	if ps, code := forkFindings(t); len(ps) != 1 || ps[0].Severity != core.SevError || code != int(core.CodeValidation) {
		t.Fatalf("lint --code repeat-fork = %v (exit %d), want the one error and exit 2", ps, code)
	}
	if ps, code := forkFindings(t, "--severity", "error"); len(ps) != 1 || code != int(core.CodeValidation) {
		t.Errorf("lint --code repeat-fork --severity error = %v (exit %d), want the one error and exit 2", ps, code)
	}
	if ps, code := forkFindings(t, "--exclude-code", "repeat-fork"); len(ps) != 0 || code != int(core.CodeOK) {
		t.Errorf("lint --exclude-code repeat-fork = %v (exit %d), want nothing and exit 0", ps, code)
	}

	writeConfig(t, "[lint.severity]\nrepeat-fork = \"warn\"\n")
	ps, code := forkFindings(t)
	if len(ps) != 1 || ps[0].Severity != core.SevWarn || code != int(core.CodeOK) {
		t.Errorf("under [lint.severity] repeat-fork = warn: %v (exit %d), want one warn and exit 0", ps, code)
	}
}
