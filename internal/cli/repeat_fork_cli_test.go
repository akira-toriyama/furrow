package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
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
	var row struct {
		Repeat string `json:"repeat"`
		Status string `json:"lane"`
	}
	if err := json.Unmarshal([]byte(out), &row); err != nil {
		t.Fatalf("show %s --json: %v\n%s", id, err, out)
	}
	return row.Repeat, row.Status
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

// forkFindings is `lint --json --code repeat-fork <args>`.
func forkFindings(t *testing.T, args ...string) ([]core.Problem, int) {
	t.Helper()
	return lintProblems(t, append([]string{"--code", "repeat-fork"}, args...)...)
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
			rule:     `'every 2 weeks'`,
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
			set:      func(pred string) []string { return []string{"set", pred, "--repeat", "weekly", "--lane", "done"} },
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

		fe, _ := runErr(t, "set", next, pred, "--repeat", "weekly", "--lane", "done")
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

	// `rm` refuses a task that another one depends on or links to, so it is not
	// offered there: the refusal says who holds the occurrence, and prints the
	// write that works (t-yp8r; lint's repeat-fork does the same count).
	for _, c := range []struct {
		name  string
		hold  func(next string) // makes something point at the occurrence
		holds string            // what the refusal says of it
	}{
		{"a task of the board depends on it", func(next string) {
			addTask(t, "holder", "--dep", next)
		}, "1 dep edge(s) from "},
		{"a task in archive/ depends on it", func(next string) {
			holder := addTask(t, "holder", "--dep", next)
			mustRun(t, "done", holder)
			mustRun(t, "archive", holder, "--yes")
		}, "1 archived dep edge(s) from "},
		{"another body links to it", func(next string) {
			mustRun(t, "note", addTask(t, "holder"), "see [["+next+"]]")
		}, "1 [[link]](s) in bodies/"},
	} {
		t.Run(c.name, func(t *testing.T) {
			pred, next := forked(t)
			c.hold(next)
			if fe, _ := runErr(t, "rm", next, "--yes"); fe == nil || fe.Kind != core.KindReferenced {
				t.Fatalf("rm %s should be refused as referenced, got %+v", next, fe)
			}

			fe, _ := runErr(t, "set", pred, "--repeat", "weekly")
			wantForkRefusal(t, fe, next, "weekly", false)
			clears := "`furrow set " + next + " --clear-repeat`"
			if !strings.Contains(fe.Msg, clears) || !strings.Contains(fe.Msg, "`rm` refuses it as it stands: "+c.holds) {
				t.Errorf("want %s and %q in:\n%s", clears, c.holds, fe.Msg)
			}
			mustRun(t, "set", next, "--clear-repeat")
			mustRun(t, "set", pred, "--repeat", "weekly")
			wantCarriers(t, pred)
		})
	}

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
// a `--lane done` riding along promises no occurrence.
func TestSetRepeatPreviewMarksTheRowAboveALiveCarrier(t *testing.T) {
	initStore(t)
	pred := addSeries(t, "chore")
	next := mintedBy(t, "done", pred)[0]
	mustRun(t, "move", pred, "inbox")

	human := mustRun(t, "set", "-q", "has:due", "--repeat", "weekly")
	if want := "would set 0 of 2 task(s)"; !strings.Contains(human, want) {
		t.Errorf("preview does not say %q:\n%s", want, human)
	}
	if want := "refused " + pred + ": task " + pred + "'s series already runs on " + next; !strings.Contains(human, want) {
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

	closing := []string{"set", "-q", "has:due", "--repeat", "weekly", "--lane", "done"}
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
		{"a carrier another task depends on", func(t *testing.T) ([]string, string) {
			a, b := addSeries(t, "a"), addSeries(t, "b")
			linkPrevious(t, b, a)
			addDanglingDep(t, addTask(t, "waits"), b)
			return []string{a, b}, a
		}},
		{"a carrier an archived task depends on", func(t *testing.T) ([]string, string) {
			a, b := addSeries(t, "a"), addSeries(t, "b")
			c := addSeries(t, "c")
			linkPrevious(t, b, a)
			linkPrevious(t, c, a)
			archivedTask(t, "waited", "--dep", b)
			return []string{a, b, c}, a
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
			if len(ps) != 1 || code != int(core.CodeUnhealthy) {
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
			if way := "`furrow set <id> --clear-repeat`"; !strings.Contains(p.Msg, way) {
				t.Errorf("finding does not print %s:\n%s", way, p.Msg)
			}
			// The removals it prints are the ones rm takes — no more, no
			// fewer: rm's own preview is asked of every carrier, then the
			// first printed command is run as printed.
			var offered []string
			for _, argv := range printedFurrow(p.Msg) {
				if argv[0] == "rm" {
					offered = append(offered, argv[1])
				}
			}
			for _, id := range carriers {
				_, code := run(t, "rm", id)
				if takes := code == int(core.CodeOK); takes != slices.Contains(offered, id) {
					t.Errorf("rm %s exits %d, but the finding offers it = %v:\n%s", id, code, !takes, p.Msg)
				}
			}
			if len(offered) == 0 {
				if !strings.Contains(p.Msg, "none can be removed") {
					t.Errorf("finding offers no removal and does not say so:\n%s", p.Msg)
				}
				return
			}
			mustRun(t, "rm", offered[0], "--yes")
			if len(carriers) == 2 {
				if ps, code := forkFindings(t); len(ps) != 0 || code != int(core.CodeOK) {
					t.Errorf("after the printed rm, lint --code repeat-fork = %v (exit %d), want nothing", ps, code)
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

	if ps, code := forkFindings(t); len(ps) != 1 || ps[0].Severity != core.SevError || code != int(core.CodeUnhealthy) {
		t.Fatalf("lint --code repeat-fork = %v (exit %d), want the one error and exit 1", ps, code)
	}
	if ps, code := forkFindings(t, "--severity", "error"); len(ps) != 1 || code != int(core.CodeUnhealthy) {
		t.Errorf("lint --code repeat-fork --severity error = %v (exit %d), want the one error and exit 1", ps, code)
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

// printedFurrow is the furrow commands a message prints to be run as they
// stand (printedCommands), each as the arguments a shell would hand furrow.
func printedFurrow(msg string) [][]string {
	var out [][]string
	for _, line := range printedCommands(msg) {
		if words := shellWords(line); len(words) > 2 && words[0] == "furrow" {
			out = append(out, words[1:])
		}
	}
	return out
}

// dropped returns a predecessor that holds the rule again and its occurrence
// that no longer does: closed, the occurrence's rule cleared, the predecessor
// reopened — with rebind, bound again; without, neither holds a rule.
func dropped(t *testing.T, rebind bool) (pred, next string) {
	t.Helper()
	initStore(t)
	pred = addSeries(t, "chore")
	next = mintedBy(t, "done", pred)[0]
	mustRun(t, "set", next, "--clear-repeat")
	mustRun(t, "move", pred, "inbox")
	if rebind {
		mustRun(t, "set", pred, "--repeat", "weekly")
	}
	return pred, next
}

// The guard looked down the chain only: with the occurrence's rule dropped
// and the predecessor bound again, a rule on the occurrence went through and
// the series ran on both. A live carrier ABOVE the task refuses the bind too,
// and both commands the refusal prints work as printed.
func TestSetRepeatRefusesARuleBelowTheLiveCarrier(t *testing.T) {
	pred, next := dropped(t, true)

	fe, _ := runErr(t, "set", next, "--repeat", "weekly")
	if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "already runs on "+pred+", an open task further up it") {
		t.Fatalf("want an exit-2 refusal naming %s above %s, got %+v", pred, next, fe)
	}
	wantCarriers(t, pred)

	cmds := printedFurrow(fe.Msg)
	want := [][]string{{"set", pred, "--repeat", "weekly"}, {"set", pred, "--clear-repeat"}}
	if len(cmds) != 2 || !slices.Equal(cmds[0], want[0]) || !slices.Equal(cmds[1], want[1]) {
		t.Fatalf("refusal prints %v, want %v:\n%s", cmds, want, fe.Msg)
	}
	for _, argv := range cmds {
		mustRun(t, argv...)
	}
	mustRun(t, "set", next, "--repeat", "weekly")
	wantCarriers(t, next)
}

// Two rows of one write that stand in one chain would both end holding the
// rule, though neither holds it yet — in either order, closed in the same
// write or not. Nothing is written, and the preview marks the lower row.
func TestSetRepeatRefusesTwoRowsOfOneSeriesInOneWrite(t *testing.T) {
	for _, c := range []struct {
		name string
		args func(pred, next string) []string
	}{
		{"predecessor first, closing", func(p, n string) []string { return []string{"set", p, n, "--repeat", "weekly", "--lane", "done"} }},
		{"occurrence first, closing", func(p, n string) []string { return []string{"set", n, p, "--repeat", "weekly", "--lane", "done"} }},
		{"bound and left open", func(p, n string) []string { return []string{"set", p, n, "--repeat", "weekly"} }},
		{"a selection applied with --yes", func(string, string) []string {
			return []string{"set", "-q", "has:due", "--repeat", "weekly", "--yes"}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			pred, next := dropped(t, false)

			fe, _ := runErr(t, c.args(pred, next)...)
			if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "tasks "+pred+" and "+next+" are one series") {
				t.Fatalf("want an exit-2 refusal naming %s and %s as one series, got %+v", pred, next, fe)
			}
			wantCarriers(t)
			for _, id := range []string{pred, next} {
				if _, lane := ruleOf(t, id); lane != "inbox" {
					t.Errorf("the refused write closed %s (lane %s)", id, lane)
				}
			}
		})
	}

	pred, next := dropped(t, false)
	human := mustRun(t, "set", "-q", "has:due", "--repeat", "weekly")
	if want := "would set 0 of 2 task(s)"; !strings.Contains(human, want) {
		t.Errorf("preview does not say %q:\n%s", want, human)
	}
	if want := "refused " + next + ": tasks " + pred + " and " + next + " are one series"; !strings.Contains(human, want) {
		t.Errorf("preview does not tag %s with %q:\n%s", next, want, human)
	}
}

// What is wrong with the task alone is said first — the write can cure it,
// or it denies the request outright — and the series' other holder, which
// only a write to ANOTHER task settles, after: the order origin/main gave
// these refusals before the fork one was put ahead of them.
func TestSetRepeatForkRefusalComesAfterTheTasksOwn(t *testing.T) {
	// reopened returns a reopened predecessor whose occurrence carries the
	// series, on dues no clock has passed.
	reopened := func(t *testing.T) string {
		t.Helper()
		initStore(t)
		pred := addTask(t, "chore", "--due", "2099-01-01", "--repeat", "weekly")
		mintedBy(t, "done", pred)
		mustRun(t, "move", pred, "inbox")
		return pred
	}
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, pred string)
		rule  string
		want  string
	}{
		{"no due to count from", func(t *testing.T, pred string) { mustRun(t, "set", pred, "--clear-due") }, "weekly", "--repeat needs a --due"},
		{"a rule that ends before the due", func(*testing.T, string) {}, "weekly until 2098-12-01", "before the series begins"},
	} {
		t.Run(c.name, func(t *testing.T) {
			pred := reopened(t)
			c.setup(t, pred)
			fe, _ := runErr(t, "set", pred, "--repeat", c.rule)
			if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, c.want) {
				t.Fatalf("want the task's own refusal (%q), got %+v", c.want, fe)
			}
			if strings.Contains(fe.Msg, "already runs on") {
				t.Errorf("the fork refusal was put ahead of the task's own:\n%s", fe.Msg)
			}
		})
	}
}

// A refusal must not print a command furrow refuses in turn. The set on the
// holder is printed only when the rule can start from the HOLDER's due; the
// rm offer stays, carrying the one condition it is refused under.
func TestSetRepeatForkRefusalPrintsOnlyCommandsThatWork(t *testing.T) {
	// forked returns a reopened predecessor due 2099-01-01 and its occurrence,
	// due a week later.
	forked := func(t *testing.T) (pred, next string) {
		t.Helper()
		initStore(t)
		pred = addTask(t, "chore", "--due", "2099-01-01", "--repeat", "weekly")
		next = mintedBy(t, "done", pred)[0]
		mustRun(t, "move", pred, "inbox")
		return pred, next
	}

	t.Run("a rule the holder's due can start", func(t *testing.T) {
		pred, next := forked(t)
		fe, _ := runErr(t, "set", pred, "--repeat", "every 2 weeks")
		wantForkRefusal(t, fe, next, `'every 2 weeks'`, true)
		cmds := printedFurrow(fe.Msg)
		want := [][]string{{"set", next, "--repeat", "every 2 weeks"}, {"rm", next, "--yes"}}
		if len(cmds) != 2 || !slices.Equal(cmds[0], want[0]) || !slices.Equal(cmds[1], want[1]) {
			t.Fatalf("refusal prints %v, want %v:\n%s", cmds, want, fe.Msg)
		}
		for _, argv := range cmds {
			mustRun(t, argv...)
		}
	})

	t.Run("a rule only the predecessor's due can start", func(t *testing.T) {
		pred, next := forked(t)
		// One occurrence after 2099-01-01, none after the holder's 2099-01-08.
		const rule = "weekly until 2099-01-10"
		fe, _ := runErr(t, "set", pred, "--repeat", rule)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "already runs on "+next) {
			t.Fatalf("want the fork refusal naming %s, got %+v", next, fe)
		}
		if !strings.Contains(fe.Msg, "cannot be bound there") {
			t.Errorf("refusal does not say why it prints no set for %s:\n%s", next, fe.Msg)
		}
		for _, argv := range printedFurrow(fe.Msg) {
			if argv[0] == "set" {
				t.Errorf("refusal prints `furrow %s`, which is refused:\n%s", strings.Join(argv, " "), fe.Msg)
			}
		}
		if bound, _ := runErr(t, "set", next, "--repeat", rule); bound == nil {
			t.Fatalf("set %s --repeat %q went through; the case no longer tests an unbindable rule", next, rule)
		}
		wantCarriers(t, next)
	})
}
