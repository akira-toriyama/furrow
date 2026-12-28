package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// epicReposIn finds the epic id in any --json output and returns its two repo
// sets. ok is false when the output holds no such epic object.
func epicReposIn(t *testing.T, out, id string) (repos, slotRepos []string, ok bool) {
	t.Helper()
	var doc any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("parse: %v\n%s", err, out)
	}
	strs := func(v any) []string {
		list, isList := v.([]any)
		if !isList {
			return nil
		}
		s := make([]string, len(list))
		for i, e := range list {
			s[i], _ = e.(string)
		}
		return s
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if _, epic := x["goal"]; epic && x["id"] == id {
				repos, slotRepos, ok = strs(x["repos"]), strs(x["slot_repos"]), true
				return
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(doc)
	return repos, slotRepos, ok
}

// Every read that prints an epic in --json carries its two repo sets under
// the same two keys: `repos`, every repo it belongs to, and `slot_repos`, the
// repos it is using. The epic here is finished with me/r1 and works on in
// me/r2.
func TestEveryEpicReadCarriesReposAndSlotRepos(t *testing.T) {
	initExclusiveStore(t)
	closed := addEpic(t, "a closed dep")
	mustRun(t, "epic", "done", closed)
	e := addEpic(t, "otter plan")
	mustRun(t, "epic", "set", e, "--add-dep", closed)
	mustRun(t, "done", addTask(t, "finished", "-e", e, "-r", "me/r1", "--lane", "ready"))
	addTask(t, "open", "-e", e, "-r", "me/r2", "--lane", "ready")

	check := func(args ...string) {
		t.Helper()
		out := mustRun(t, append([]string{"--json"}, args...)...)
		repos, slots, ok := epicReposIn(t, out, e)
		if !ok {
			t.Errorf("%v: no epic %s in the output:\n%s", args, e, out)
			return
		}
		if !slices.Equal(repos, []string{"me/r1", "me/r2"}) || !slices.Equal(slots, []string{"me/r2"}) {
			t.Errorf("%v: repos = %v, slot_repos = %v; want [me/r1 me/r2] and [me/r2]", args, repos, slots)
		}
	}
	check("epic", "ls", "--all-repos")
	check("epic", "show", e)
	check("epic", "show", e, "--no-body")
	check("show", e)
	check("epic", "search", "otter", "--all-repos")
	check("ls", "--tree", "--all", "--all-repos")
	check("revisit", "--epics", "--all-repos") // epic-dep-done: its one dep is closed
	mustRun(t, "epic", "move", e, "active")
	check("brief", "--all-repos")

	// -r asks where an epic BELONGS: the repo it is finished with still lists it.
	for repo, want := range map[string]bool{"me/r1": true, "me/r2": true, "me/r3": false} {
		out, _ := run(t, "epic", "ls", "-r", repo)
		if got := strings.Contains(out, e); got != want {
			t.Errorf("epic ls -r %s lists %s: %v, want %v:\n%s", repo, e, got, want, out)
		}
	}

	// The human view prints the second line only where the two sets differ.
	show := mustRun(t, "epic", "show", e, "--no-body")
	if !strings.Contains(show, "\nrepos:    me/r1, me/r2\n") || !strings.Contains(show, "\nslot repos: me/r2\n") {
		t.Errorf("epic show must print both sets:\n%s", show)
	}
	plain := addEpicIn(t, "one repo", "me/r3")
	if show := mustRun(t, "epic", "show", plain, "--no-body"); !strings.Contains(show, "\nrepos:    me/r3\n") || strings.Contains(show, "slot repos") {
		t.Errorf("an epic using every repo it belongs to prints one line:\n%s", show)
	}
	// Finished, it takes no slot, and it still says which repo it belongs to.
	finished := addEpic(t, "all done")
	mustRun(t, "done", addTask(t, "the work", "-e", finished, "-r", "me/r3", "--lane", "ready"))
	if show := mustRun(t, "epic", "show", finished, "--no-body"); !strings.Contains(show, "\nrepos:    me/r3\nslot repos: (none)\n") {
		t.Errorf("a finished epic prints its repo and no slot:\n%s", show)
	}
	// An epic with no task has neither, as [] rather than null.
	empty := addEpic(t, "no task yet")
	out := mustRun(t, "--json", "epic", "show", empty, "--no-body")
	if !strings.Contains(out, `"repos": []`) || !strings.Contains(out, `"slot_repos": []`) {
		t.Errorf("an epic with no task carries two empty lists:\n%s", out)
	}
}

// The active lane takes one epic per repo, counted by the tasks that are not
// finished: the second epic is refused with the holder named, and let in once
// the holder's task there is done.
func TestEpicMoveIsRefusedWhileTheHoldersTaskIsUnfinished(t *testing.T) {
	initExclusiveStore(t)
	holder := addEpic(t, "holder")
	work := addTask(t, "the work", "-e", holder, "-r", "me/r1", "--lane", "ready")
	mustRun(t, "epic", "move", holder, "active")
	next := addEpicIn(t, "next", "me/r1")

	fe, _ := runErr(t, "epic", "move", next, "active")
	if fe == nil || fe.Kind != "epic-active-clash" || !strings.Contains(fe.Msg, holder) {
		t.Fatalf("a second epic for me/r1 = %+v, want epic-active-clash naming %s", fe, holder)
	}
	mustRun(t, "done", work)
	mustRun(t, "epic", "move", next, "active")
}

// An epic with no task, and one whose tasks are all drafts, enter the active
// lane: they use no repo, so they take no slot.
func TestEpicMoveTakesAnEpicThatUsesNoRepo(t *testing.T) {
	initExclusiveStore(t)
	using := addEpicIn(t, "using", "me/r1")
	empty := addEpic(t, "no task")
	drafts := addEpic(t, "drafts")
	addTask(t, "a draft", "-e", drafts, "--draft")
	mustRun(t, "epic", "move", using, empty, drafts, "active")
	if out := mustRun(t, "--json", "epic", "ls", "--all-repos", "--lane", "active"); strings.Count(out, `"lane": "active"`) != 3 {
		t.Errorf("want the three epics active:\n%s", out)
	}
}

// The first task of a new epic. On a board with a default_repo, `epic add`,
// the move to the active lane and a plain `add` put the task in the epic and
// in next — the epic uses no repo until that task, so no repo matches it, and
// the board's only active epic is the one answer. Beside a second active epic
// furrow does not guess.
func TestAPlainAddFilesTheFirstTaskOfTheOnlyActiveEpic(t *testing.T) {
	addedEpic := func(t *testing.T, id string) string {
		t.Helper()
		var task struct {
			Epic string `json:"epic"`
		}
		if out := mustRun(t, "--json", "show", id, "--no-body"); json.Unmarshal([]byte(out), &task) != nil {
			t.Fatalf("show %s:\n%s", id, out)
		}
		return task.Epic
	}

	t.Run("the only active epic", func(t *testing.T) {
		initExclusiveStore(t)
		mustRun(t, "config", "set", "default_repo", "me/demo")
		e := addEpic(t, "plan")
		mustRun(t, "epic", "move", e, "active")
		first := addTask(t, "first", "--lane", "ready")
		if got := addedEpic(t, first); got != e {
			t.Fatalf("the first task is filed under %q, want %s", got, e)
		}
		if next := mustRun(t, "next"); !strings.Contains(next, first) {
			t.Errorf("next must hand out the epic's first task:\n%s", next)
		}
		// From here the epic uses me/demo, and a plain add matches it by repo.
		if got := addedEpic(t, addTask(t, "second", "--lane", "ready")); got != e {
			t.Errorf("the second task is filed under %q, want %s", got, e)
		}
	})

	t.Run("beside another active epic", func(t *testing.T) {
		initExclusiveStore(t)
		mustRun(t, "config", "set", "default_repo", "me/demo")
		other := addEpicIn(t, "elsewhere", "me/other")
		mustRun(t, "epic", "move", other, "active")
		e := addEpic(t, "plan")
		mustRun(t, "epic", "move", e, "active")
		first := addTask(t, "first", "--lane", "ready")
		if got := addedEpic(t, first); got != "" {
			t.Fatalf("the task is filed under %q, want no epic: two are active", got)
		}
		if next, _ := run(t, "next"); strings.Contains(next, first) {
			t.Errorf("no active epic uses me/demo, so next hands out nothing:\n%s", next)
		}
	})
}

// While no active epic uses the repo, next's note says of the epic in the way
// what `revisit --epics` says, and asks for its close only when revisit does: an
// epic with a shelved member is stuck, not finished.
func TestNextSaysOfAnActiveEpicWhatRevisitSays(t *testing.T) {
	for _, c := range []struct {
		name  string
		lanes []string
		code  string
	}{
		{"only shelved", []string{"icebox"}, core.RevisitEpicStuck},
		{"done and shelved", []string{"done", "icebox"}, core.RevisitEpicStuck},
		{"all dropped", []string{"bin", "bin"}, core.RevisitEpicAllDone},
		{"all done", []string{"done", "done"}, core.RevisitEpicAllDone},
	} {
		t.Run(c.name, func(t *testing.T) {
			initStore(t)
			mustRun(t, "config", "set", "lanes.order", "inbox,backlog,ready,in-progress,waiting,done,icebox,bin")
			mustRun(t, "config", "set", "lanes.terminal", "done,icebox,waiting,bin")
			e := addEpic(t, "otter plan")
			for _, lane := range c.lanes {
				id := addTask(t, "a member", "-e", e, "-r", "me/r1", "--lane", "ready")
				mustRun(t, "move", id, lane)
			}
			mustRun(t, "epic", "move", e, "active")

			var rows []revisitBoxRow
			out := mustRun(t, "--json", "revisit", "--epics", "-r", "me/r1")
			if err := json.Unmarshal([]byte(out), &rows); err != nil {
				t.Fatalf("parse: %v\n%s", err, out)
			}
			if len(rows) != 1 || rows[0].ID != e || len(rows[0].Revisit) != 1 || rows[0].Revisit[0].Code != c.code {
				t.Fatalf("revisit --epics = %+v, want %s with %s alone", rows, e, c.code)
			}

			_, stderr := mustSplit(t, "next", "-r", "me/r1")
			allDone, is := c.code == core.RevisitEpicAllDone, "stuck"
			if allDone {
				is = "finished"
			}
			if want := e + ` "otter plan" is ` + is + " — " + rows[0].Revisit[0].Detail; !strings.Contains(stderr, want) {
				t.Errorf("next must say what revisit does, %q:\n%s", want, stderr)
			}
			if got := strings.Contains(stderr, "furrow epic done"); got != allDone {
				t.Errorf("next names the close: %v, want %v:\n%s", got, allDone, stderr)
			}
			if got := strings.Contains(stderr, "under another epic"); got == allDone {
				t.Errorf("next asks for another epic: %v, want %v:\n%s", got, !allDone, stderr)
			}
		})
	}
}

// An active epic whose every task is done uses no repo and still belongs to
// its repo. `brief -r` keeps it in the header, next says which epic is in the
// way instead of asking for another, and the close proposes for the repo: the
// declared successor, else the epic that was active there before.
func TestAFinishedActiveEpicIsStillItsReposToClose(t *testing.T) {
	finished := func(t *testing.T, title string) string {
		t.Helper()
		e := addEpic(t, title)
		mustRun(t, "done", addTask(t, "the work", "-e", e, "-r", "me/r1", "--lane", "ready"))
		mustRun(t, "epic", "move", e, "active")
		return e
	}

	t.Run("the previous epic", func(t *testing.T) {
		initExclusiveStore(t)
		before := addEpicIn(t, "before", "me/r1")
		mustRun(t, "epic", "move", before, "active")
		mustRun(t, "epic", "move", before, "someday")
		e := finished(t, "finished")

		if brief := mustRun(t, "brief", "-r", "me/r1"); !strings.Contains(brief, e) || !strings.Contains(brief, "1 epic-all-done") {
			t.Errorf("brief -r me/r1 must show the active epic and that it is all done:\n%s", brief)
		}
		_, stderr := mustSplit(t, "next", "-r", "me/r1")
		if want := "note: no active epic has open work in me/r1, so next is deliberately empty"; !strings.Contains(stderr, want) ||
			!strings.Contains(stderr, e+" \"finished\" is finished — its one member is done — consider closing it (`furrow epic done "+e+"`)") {
			t.Errorf("next must name the epic in the way, not ask for another:\n%s", stderr)
		}
		addTask(t, "a draft", "-e", e, "--lane", "ready")
		if _, stderr := mustSplit(t, "next", "-r", "me/r1"); strings.Contains(stderr, "furrow epic done") {
			t.Errorf("next must not ask to close %s while it holds an open draft:\n%s", e, stderr)
		}
		got := mustRun(t, "epic", "done", e)
		if !strings.Contains(got, "previous: "+before) {
			t.Errorf("the close must name %s, the epic active in me/r1 before:\n%s", before, got)
		}
	})

	// With work left in another repo the epic is not finished, and this repo's
	// slot is free: next asks for work under a second epic, which the active lane
	// takes.
	t.Run("not while it is at work in another repo", func(t *testing.T) {
		initExclusiveStore(t)
		e := finished(t, "finished in me/r1")
		addTask(t, "parked elsewhere", "-e", e, "-r", "me/r2", "--lane", "waiting")

		_, stderr := mustSplit(t, "next", "-r", "me/r1")
		if want := "note: no active epic has open work in me/r1, so next is deliberately empty"; !strings.Contains(stderr, want) ||
			!strings.Contains(stderr, "or add the repo's next task under another epic (`furrow add \"<title>\" -e <epic> -r me/r1`)") || strings.Contains(stderr, "furrow epic done") {
			t.Errorf("next must ask for an epic for me/r1, and not for the close of %s:\n%s", e, stderr)
		}
		second := addEpicIn(t, "second", "me/r1")
		if _, stderr := mustSplit(t, "next", "-r", "me/r1"); !strings.Contains(stderr, "or pick another epic with `furrow epic ls -r me/r1`") {
			t.Errorf("next must offer %s, which has work in me/r1:\n%s", second, stderr)
		}
		mustRun(t, "epic", "move", second, "active")
	})

	t.Run("the declared successor", func(t *testing.T) {
		initExclusiveStore(t)
		after := addEpicIn(t, "after", "me/r1")
		e := addEpic(t, "finished")
		mustRun(t, "epic", "set", e, "--successor", after)
		mustRun(t, "done", addTask(t, "the work", "-e", e, "-r", "me/r1", "--lane", "ready"))
		mustRun(t, "epic", "move", e, "active")

		got := mustRun(t, "epic", "done", e)
		if !strings.Contains(got, "successor: "+after) || strings.Contains(got, "previous:") {
			t.Errorf("the close must propose %s for me/r1 and leave no previous line:\n%s", after, got)
		}
	})
}
