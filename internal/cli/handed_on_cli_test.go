package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// addSeries adds a daily series due after frozenNow and returns its id.
func addSeries(t *testing.T, title string, extra ...string) string {
	t.Helper()
	return addTask(t, append([]string{title, "--due", "2026-07-01", "--repeat", "daily"}, extra...)...)
}

// mintedBy runs one close and returns the occurrence each envelope minted, in
// envelope order.
func mintedBy(t *testing.T, args ...string) []string {
	t.Helper()
	out := mustRun(t, append([]string{"--json"}, args...)...)
	var envs []struct {
		Repeat *struct {
			Created *string `json:"occurrence"`
		} `json:"repeat_report"`
	}
	if err := json.Unmarshal([]byte(out), &envs); err != nil {
		t.Fatalf("%v --json: %v\n%s", args, err, out)
	}
	ids := make([]string, 0, len(envs))
	for _, e := range envs {
		if e.Repeat == nil || e.Repeat.Created == nil {
			t.Fatalf("%v minted no occurrence:\n%s", args, out)
		}
		ids = append(ids, *e.Repeat.Created)
	}
	return ids
}

// handedOn is `show <args> --json`'s handed_on_to for the one task the args
// name: the successor's id ("" for null), and whether the key is there at all.
func handedOn(t *testing.T, args ...string) (id string, present bool) {
	t.Helper()
	out := mustRun(t, append([]string{"--json", "show"}, args...)...)
	var row map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &row); err != nil {
		t.Fatalf("show %v --json: %v\n%s", args, err, out)
	}
	raw, ok := row["handed_on_to"]
	if !ok {
		return "", false
	}
	var ref *struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		t.Fatalf("handed_on_to = %s: %v", raw, err)
	}
	if ref == nil {
		return "", true
	}
	return ref.ID, true
}

// wantHandedOn asserts the key is present and names want ("" = null).
func wantHandedOn(t *testing.T, want string, args ...string) {
	t.Helper()
	got, present := handedOn(t, args...)
	if !present {
		t.Errorf("show %v --json carries no handed_on_to key; null is part of the shape", args)
		return
	}
	if got != want {
		t.Errorf("show %v: handed_on_to = %q, want %q", args, got, want)
	}
}

// A closed occurrence carries no rule, so `show` on it said nothing about the
// series it belonged to nor where that series went (t-ss27). Every close path
// leaves the pointer, in the human block and in the two JSON shapes that
// carry body; the two --no-body shapes omit the key with body.
func TestShowNamesTheOccurrenceTheSeriesWasHandedOnTo(t *testing.T) {
	for _, c := range []struct {
		name  string
		close func(id string) []string
	}{
		{"done", func(id string) []string { return []string{"done", id} }},
		{"move to done", func(id string) []string { return []string{"move", id, "done"} }},
		{"set --lane done", func(id string) []string { return []string{"set", id, "--lane", "done"} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			pred := addSeries(t, "水やり")
			next := mintedBy(t, c.close(pred)...)[0]

			out := mustRun(t, "--json", "show", pred)
			var row struct {
				HandedOnTo *struct {
					ID     string `json:"id"`
					Title  string `json:"title"`
					Status string `json:"lane"`
				} `json:"handed_on_to"`
			}
			if err := json.Unmarshal([]byte(out), &row); err != nil {
				t.Fatalf("show --json: %v\n%s", err, out)
			}
			got := row.HandedOnTo
			if got == nil || got.ID != next || got.Title != "水やり" || got.Status != "inbox" {
				t.Fatalf("handed_on_to = %+v, want {%s 水やり inbox}:\n%s", got, next, out)
			}
			if at, facts := strings.Index(out, `"handed_on_to"`), strings.Index(out, `"blocked_by"`); at < facts {
				t.Errorf("handed_on_to must append after the derived facts, not displace a key:\n%s", out)
			}
			wantHandedOn(t, next, pred, "--backlinks")

			human := mustRun(t, "show", pred)
			line := "repeat:   handed on to " + next + "  [inbox]  水やり\n"
			if !strings.Contains(human, line) {
				t.Errorf("show has no %q:\n%s", line, human)
			}

			for _, lean := range [][]string{{pred, "--no-body"}, {pred, "--no-body", "--backlinks"}, {pred, "--outline"}, {pred, "--outline", "--backlinks"}} {
				if _, present := handedOn(t, lean...); present {
					t.Errorf("show %v --json carries handed_on_to; %s omits it with body", lean, lean[1])
				}
			}
			if human := mustRun(t, "show", pred, "--no-body"); strings.Contains(human, "handed on to") {
				t.Errorf("show --no-body printed the pointer its --json omits:\n%s", human)
			}

			// The occurrence itself is open: the key is there, and null.
			wantHandedOn(t, "", next)
		})
	}
}

// The stamp nominates, the body decides. Under a stopped clock every task on
// the board is created at the instant every close stamps, so the timestamp
// tells nothing apart: two series closed in one write, a chain closed twice,
// a task that never repeated, and a body that links the predecessor below its
// first line.
func TestShowHandedOnToIsConfirmedByTheBodyNotTheInstant(t *testing.T) {
	for _, c := range []struct {
		name  string
		close func(ids ...string) []string
	}{
		{"done", func(ids ...string) []string { return append([]string{"done"}, ids...) }},
		{"set --lane done", func(ids ...string) []string { return append(append([]string{"set"}, ids...), "--lane", "done") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			freezeClock(t)
			a, b := addSeries(t, "a"), addSeries(t, "b")
			plain := addTask(t, "never repeated")
			// Ahead of the occurrences in the lane, so a reader that took any
			// `previous:` line for the first one would name it instead.
			addTask(t, "decoy", "--body", "# decoy\n\nprevious: [["+a+"]]\n")

			mustRun(t, c.close(plain)...)
			minted := mintedBy(t, c.close(a, b)...)
			if len(minted) != 2 {
				t.Fatalf("one write over two series minted %v", minted)
			}
			a2, b2 := minted[0], minted[1]
			wantHandedOn(t, a2, a)
			wantHandedOn(t, b2, b)
			wantHandedOn(t, "", plain)

			a3 := mintedBy(t, c.close(a2)...)[0]
			wantHandedOn(t, a2, a)
			wantHandedOn(t, a3, a2)
			if human := mustRun(t, "show", a); !strings.Contains(human, "repeat:   handed on to "+a2+"  [done]  a\n") {
				t.Errorf("the pointer does not carry the successor's lane as it is now:\n%s", human)
			}
		})
	}
}

// What the derivation cannot name, it does not guess at.
func TestShowHandedOnToNamesNothingItCannotConfirm(t *testing.T) {
	at := time.Date(2026, 6, 25, 3, 0, 0, 0, time.UTC)
	setClock := func(t *testing.T, now time.Time) {
		t.Helper()
		testClock = instantClock{now}
		t.Cleanup(func() { testClock = nil })
	}

	t.Run("a reopened predecessor", func(t *testing.T) {
		initStore(t)
		setClock(t, at)
		pred := addSeries(t, "x")
		next := mintedBy(t, "done", pred)[0]
		wantHandedOn(t, next, pred)

		mustRun(t, "move", pred, "inbox")
		wantHandedOn(t, "", pred)
		if human := mustRun(t, "show", pred); strings.Contains(human, "handed on to") {
			t.Errorf("an open task printed a pointer:\n%s", human)
		}

		// The known limit: a re-close mints nothing, so the new `closed` is an
		// instant no task was created at.
		setClock(t, at.Add(time.Hour))
		mustRun(t, "done", pred)
		wantHandedOn(t, "", pred)
	})

	t.Run("a removed successor", func(t *testing.T) {
		initStore(t)
		setClock(t, at)
		pred := addSeries(t, "x")
		next := mintedBy(t, "done", pred)[0]
		wantHandedOn(t, next, pred)

		mustRun(t, "rm", next, "--yes")
		wantHandedOn(t, "", pred)
	})

	t.Run("a successor whose first line was edited away", func(t *testing.T) {
		initStore(t)
		setClock(t, at)
		pred := addSeries(t, "x")
		next := mintedBy(t, "done", pred)[0]
		wantHandedOn(t, next, pred)

		mustRun(t, "edit", next, "--body", "# x\n\nprevious: [["+pred+"]]\n")
		wantHandedOn(t, "", pred)
	})
}

// The four ways a predecessor and its successor can sit across the two stores.
// `show --archived` looks in the archive and then in the hot store, where the
// open occurrence of a series always is; the hot read never opens the archive,
// so the one combination it cannot name is a successor archived ahead of its
// predecessor.
func TestShowHandedOnToAcrossTheArchive(t *testing.T) {
	// A chain a -> b -> c with c open, then the named ids archived.
	chain := func(t *testing.T, archive func(a, b string) []string) (a, b, c string) {
		t.Helper()
		initStore(t)
		a = addSeries(t, "chore")
		b = mintedBy(t, "done", a)[0]
		c = mintedBy(t, "done", b)[0]
		if ids := archive(a, b); len(ids) > 0 {
			mustRun(t, append(append([]string{"archive"}, ids...), "--yes")...)
		}
		return a, b, c
	}

	t.Run("predecessor archived, successor hot", func(t *testing.T) {
		_, b, c := chain(t, func(_, b string) []string { return []string{b} })
		wantHandedOn(t, c, b, "--archived")
		human := mustRun(t, "show", b, "--archived")
		if line := "repeat:   handed on to " + c + "  [inbox]  chore\n"; !strings.Contains(human, line) {
			t.Errorf("show --archived has no %q:\n%s", line, human)
		}
	})

	t.Run("both archived", func(t *testing.T) {
		a, b, c := chain(t, func(a, b string) []string { return []string{a, b} })
		wantHandedOn(t, b, a, "--archived")
		wantHandedOn(t, c, b, "--archived")
		human := mustRun(t, "show", a, "--archived")
		if line := "repeat:   handed on to " + b + "  [done]  chore\n"; !strings.Contains(human, line) {
			t.Errorf("show --archived has no %q:\n%s", line, human)
		}
		if _, present := handedOn(t, a, "--archived", "--no-body"); present {
			t.Errorf("show --archived --no-body carries handed_on_to; --no-body omits it")
		}
	})

	t.Run("neither archived", func(t *testing.T) {
		a, b, c := chain(t, func(_, _ string) []string { return nil })
		wantHandedOn(t, b, a)
		wantHandedOn(t, c, b)
	})

	t.Run("successor archived ahead of its predecessor", func(t *testing.T) {
		a, b, c := chain(t, func(_, b string) []string { return []string{b} })
		wantHandedOn(t, "", a) // the limit: the hot read does not open the archive
		wantHandedOn(t, c, b, "--archived")
	})
}
