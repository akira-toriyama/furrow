package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// nextIDs is `next --json`'s ids, in order.
func nextIDs(t *testing.T, args ...string) []string {
	t.Helper()
	var rows []struct {
		ID string `json:"id"`
	}
	out := mustRun(t, append([]string{"--json", "next"}, args...)...)
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("next %v: %v\n%s", args, err, out)
	}
	ids := make([]string, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	return ids
}

// briefDelegated is what a test reads of `brief --json`: the delegated band,
// and each due row's outside_next.
type briefDelegated struct {
	Delegated []struct {
		ID           string   `json:"id"`
		Repos        []string `json:"repos"`
		AssigneeRepo string   `json:"assignee_repo"`
		Epic         string   `json:"epic"`
		EpicTitle    string   `json:"epic_title"`
		Actionable   bool     `json:"actionable"`
	} `json:"delegated"`
	Due struct {
		Overdue []struct {
			ID          string `json:"id"`
			OutsideNext string `json:"outside_next"`
		} `json:"overdue"`
	} `json:"due_now"`
}

func readBriefDelegated(t *testing.T) (briefDelegated, string) {
	t.Helper()
	out := mustRun(t, "--json", "brief")
	var v briefDelegated
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("brief --json: %v\n%s", err, out)
	}
	return v, out
}

// The measurement in t-zcas, as a test. o/home owns a task in its own active
// epic and hands it to o/worker. In o/worker's checkout brief lists it in the
// delegated band — with where it belongs and the epic it is filed under, both
// another repo's — and next hands it out after o/worker's own focus. In
// o/home's checkout it has left next, and brief says who works it.
func TestCLIADelegatedTaskIsReadInItsAssigneeRepo(t *testing.T) {
	freezeClock(t)
	initStore(t)
	homeBox := addEpic(t, "home plan")
	workerBox := addEpic(t, "worker plan")
	mustRun(t, "epic", "move", homeBox, "active")
	mustRun(t, "epic", "move", workerBox, "active")
	late := dayOffset(t, -2)
	handed := addTask(t, "handed", "--lane", "ready", "-r", "o/home", "-e", homeBox, "--due", late)
	queued := addTask(t, "handed, queued", "--lane", "backlog", "-r", "o/home", "-e", homeBox)
	focus := addTask(t, "worker focus", "--lane", "ready", "-r", "o/worker", "-e", workerBox)
	stays := addTask(t, "home focus", "--lane", "ready", "-r", "o/home", "-e", homeBox)
	mustRun(t, "set", handed, queued, "--assignee-repo", "o/worker")

	t.Run("the assignee's checkout", func(t *testing.T) {
		mustRun(t, "config", "set", "default_repo", "o/worker")
		if got, want := nextIDs(t), []string{focus, handed}; !slices.Equal(got, want) {
			t.Errorf("next in o/worker = %v, want %v (the focus, then the handed task)", got, want)
		}

		out := mustRun(t, "brief")
		at := func(s string) int {
			t.Helper()
			i := strings.Index(out, s)
			if i < 0 {
				t.Fatalf("brief has no %q:\n%s", s, out)
			}
			return i
		}
		if next, band, blocked := at("next ("), at("delegated (2):"), at("blocked ("); next >= band || band >= blocked {
			t.Fatalf("the delegated band sits between next and blocked:\n%s", out)
		}
		tag := "  (o/home)  epic " + homeBox + " home plan"
		var rows []string
		for _, l := range strings.Split(out[at("delegated (2):"):at("blocked (")], "\n")[1:] {
			if strings.TrimSpace(l) != "" {
				rows = append(rows, l)
			}
		}
		if len(rows) != 2 {
			t.Fatalf("the delegated band has %d rows, want 2:\n%s", len(rows), out)
		}
		for i, c := range []struct{ id, glyph string }{{queued, "·"}, {handed, "★"}} {
			if r := rows[i]; !strings.Contains(r, c.glyph+" "+c.id) || !strings.HasSuffix(r, tag) {
				t.Errorf("delegated row %d = %q, want %s %s … %s", i, r, c.glyph, c.id, tag)
			}
		}

		v, raw := readBriefDelegated(t)
		if len(v.Delegated) != 2 || v.Delegated[0].ID != queued || v.Delegated[1].ID != handed {
			t.Fatalf("brief --json delegated = %+v, want %s then %s\n%s", v.Delegated, queued, handed, raw)
		}
		d := v.Delegated[1]
		if !slices.Equal(d.Repos, []string{"o/home"}) || d.AssigneeRepo != "o/worker" || d.Epic != homeBox || d.EpicTitle != "home plan" || !d.Actionable {
			t.Errorf("delegated row = %+v, want repos [o/home], assignee o/worker, epic %s \"home plan\", actionable", d, homeBox)
		}
		if v.Delegated[0].Actionable {
			t.Errorf("the backlog row is not actionable: %+v", v.Delegated[0])
		}
		// The due row is one next hands out here, so nothing keeps it out.
		if len(v.Due.Overdue) != 1 || v.Due.Overdue[0].OutsideNext != "" {
			t.Errorf("due_now.overdue = %+v, want the handed task with no outside_next", v.Due.Overdue)
		}
	})

	t.Run("the checkout of the repo it belongs to", func(t *testing.T) {
		mustRun(t, "config", "set", "default_repo", "o/home")
		if got, want := nextIDs(t), []string{stays}; !slices.Equal(got, want) {
			t.Errorf("next in o/home = %v, want %v (%s is o/worker's to pick up)", got, want, handed)
		}
		// The shorter next says what it left to the other checkout.
		const left = "note: 1 actionable task(s) of o/home left to another repo's next"
		if _, stderr, _ := runSplit(t, "next"); !strings.Contains(stderr, left) {
			t.Errorf("next in o/home must count the task the assignee rule left out:\n%s", stderr)
		}
		mustRun(t, "config", "set", "default_repo", "o/worker")
		if _, stderr, _ := runSplit(t, "next"); strings.Contains(stderr, "left to another repo's next") {
			t.Errorf("next in o/worker leaves nothing to another repo:\n%s", stderr)
		}
		mustRun(t, "config", "set", "default_repo", "o/home")

		out := mustRun(t, "brief")
		if strings.Contains(out, "delegated (") {
			t.Errorf("nothing was handed to o/home, so brief prints no delegated band:\n%s", out)
		}
		if r := dueRow(t)(out, handed); !strings.HasSuffix(r, "outside next: assignee-repo o/worker") {
			t.Errorf("the due row names who works the task:\n%s", r)
		}

		v, raw := readBriefDelegated(t)
		if v.Delegated == nil || len(v.Delegated) != 0 || !strings.Contains(raw, `"delegated": []`) {
			t.Errorf("brief --json carries delegated as [] when nothing was handed here:\n%s", raw)
		}
		if len(v.Due.Overdue) != 1 || v.Due.Overdue[0].OutsideNext != "assignee-repo o/worker" {
			t.Errorf("due_now.overdue = %+v, want outside_next \"assignee-repo o/worker\"", v.Due.Overdue)
		}
		// ls keeps asking where a task belongs.
		if out := mustRun(t, "ls"); !strings.Contains(out, handed) {
			t.Errorf("ls in o/home still lists the task that belongs to it:\n%s", out)
		}
	})

	t.Run("the whole board", func(t *testing.T) {
		mustRun(t, "config", "set", "default_repo", "o/home")
		out := mustRun(t, "--json", "brief", "--all-repos")
		if !strings.Contains(out, `"delegated": []`) {
			t.Errorf("a read of the whole board has no repo to be delegated to; the key stays an array:\n%s", out)
		}
	})
}

// With nothing active in the assignee's checkout, next is the handed tasks
// alone, and the stderr note says that is what they are.
func TestCLINextWithNoFocusStillHandsOutAnAssignedTask(t *testing.T) {
	initStore(t)
	homeBox := addEpic(t, "home plan")
	mustRun(t, "epic", "move", homeBox, "active")
	handed := addTask(t, "handed", "--lane", "ready", "-r", "o/home", "-e", homeBox)
	mustRun(t, "set", handed, "--assignee-repo", "o/worker")
	mustRun(t, "config", "set", "default_repo", "o/worker")

	stdout, stderr, code := runSplit(t, "next")
	if code != 0 || !strings.Contains(stdout, handed) {
		t.Fatalf("next in o/worker (exit %d) must hand out %s:\n%s%s", code, handed, stdout, stderr)
	}
	if !strings.Contains(stderr, "no active epic for o/worker") || !strings.Contains(stderr, "these are only the tasks assigned to the repo (") {
		t.Errorf("the note must say what the rows are:\n%s", stderr)
	}
}

// `add -r` names where the task belongs, and the checkout's repo is no longer
// added to it. A task filed here for another repo is delegated to this
// checkout instead, disclosed on stderr, so it is still in this checkout's
// next; with no -r, or with the checkout's repo among them, nothing is
// delegated.
func TestCLIAddWithAnExplicitRepoDelegatesToTheCheckout(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "default_repo", "me/here")

	type added struct {
		ID           string   `json:"id"`
		Repos        []string `json:"repos"`
		AssigneeRepo string   `json:"assignee_repo"`
	}
	add := func(stdin string, args ...string) ([]added, string) {
		t.Helper()
		stdout, stderr, code := runSplitIn(t, stdin, append([]string{"--json", "add"}, args...)...)
		if code != 0 {
			t.Fatalf("add %v exit %d:\n%s%s", args, code, stdout, stderr)
		}
		var many []added
		if json.Unmarshal([]byte(stdout), &many) != nil {
			var one added
			if err := json.Unmarshal([]byte(stdout), &one); err != nil {
				t.Fatalf("add %v: %v\n%s", args, err, stdout)
			}
			many = []added{one}
		}
		return many, stderr
	}
	const note = "delegated to me/here"

	got, stderr := add("", "for another repo", "--lane", "ready", "-r", "o/other")
	other := got[0]
	if !slices.Equal(other.Repos, []string{"o/other"}) || other.AssigneeRepo != "me/here" {
		t.Errorf("add -r o/other = repos %v, assignee %q; want [o/other] and me/here", other.Repos, other.AssigneeRepo)
	}
	if !strings.Contains(stderr, "note: 1 task(s) "+note) || !strings.Contains(stderr, "--clear-assignee-repo") {
		t.Errorf("the derived assignee must be disclosed with its way out:\n%s", stderr)
	}

	got, stderr = add("", "no repo named", "--lane", "ready")
	if here := got[0]; !slices.Equal(here.Repos, []string{"me/here"}) || here.AssigneeRepo != "" {
		t.Errorf("add with no -r = repos %v, assignee %q; want [me/here] and none", here.Repos, here.AssigneeRepo)
	}
	if strings.Contains(stderr, note) {
		t.Errorf("nothing was delegated, so nothing is noted:\n%s", stderr)
	}

	got, stderr = add("", "both named", "-r", "o/other", "-r", "me/here")
	if both := got[0]; !slices.Equal(both.Repos, []string{"me/here", "o/other"}) || both.AssigneeRepo != "" {
		t.Errorf("add -r o/other -r me/here = repos %v, assignee %q; want both repos and no assignee", both.Repos, both.AssigneeRepo)
	}
	if strings.Contains(stderr, note) {
		t.Errorf("the task belongs here too, so nothing is noted:\n%s", stderr)
	}

	got, stderr = add("", "a draft", "--draft")
	if d := got[0]; len(d.Repos) != 0 || d.AssigneeRepo != "" || strings.Contains(stderr, note) {
		t.Errorf("add --draft = repos %v, assignee %q; want neither\n%s", d.Repos, d.AssigneeRepo, stderr)
	}

	// The same rule on a batch, by the shared flag and by a line's field,
	// each batch counted in one note.
	got, stderr = add(titleLines(t, "one", "two"), "--batch", "-", "-r", "o/other")
	if len(got) != 2 || got[0].AssigneeRepo != "me/here" || got[1].AssigneeRepo != "me/here" {
		t.Errorf("add --batch - -r o/other = %+v, want two tasks delegated to me/here", got)
	}
	if !strings.Contains(stderr, "note: 2 task(s) "+note) {
		t.Errorf("--batch -r: one note counting both:\n%s", stderr)
	}
	got, stderr = add(`{"title":"x","repos":["o/other"]}`+"\n"+`{"title":"y"}`+"\n", "--batch", "-")
	if len(got) != 2 || got[0].AssigneeRepo != "me/here" || !slices.Equal(got[0].Repos, []string{"o/other"}) ||
		got[1].AssigneeRepo != "" || !slices.Equal(got[1].Repos, []string{"me/here"}) {
		t.Errorf("add --batch = %+v, want the first delegated to me/here and the second belonging to it", got)
	}
	if !strings.Contains(stderr, "note: 1 task(s) "+note) {
		t.Errorf("--batch: the note counts the delegated line alone:\n%s", stderr)
	}

	// What was filed here is in this checkout's next, whichever repo it
	// belongs to; ls, which asks where a task belongs, lists only this repo's.
	if ids := nextIDs(t); !slices.Contains(ids, other.ID) {
		t.Errorf("next in me/here = %v, want the task filed here for o/other (%s) in it", ids, other.ID)
	}
	if out := mustRun(t, "ls"); strings.Contains(out, other.ID) {
		t.Errorf("ls in me/here lists what belongs to me/here; %s belongs to o/other:\n%s", other.ID, out)
	}
}

// A draft handed to this checkout's repo is in its next, so the note that
// counts drafts the repo scope hid must not count it.
func TestCLINextDoesNotCallAnAssignedDraftHidden(t *testing.T) {
	initStore(t)
	draft := addTask(t, "a draft", "--lane", "ready", "--draft")
	mustRun(t, "set", draft, "--assignee-repo", "me/here")
	mustRun(t, "config", "set", "default_repo", "me/here")

	stdout, stderr, code := runSplit(t, "next")
	if code != 0 || !strings.Contains(stdout, draft) {
		t.Fatalf("next (exit %d) must list the draft handed to me/here:\n%s%s", code, stdout, stderr)
	}
	if strings.Contains(stderr, "draft(s) hidden") {
		t.Errorf("the draft is in the read, not hidden:\n%s", stderr)
	}

	// The same under an explicit -r as under the board scope.
	other := addTask(t, "another draft", "--lane", "ready", "--draft")
	for _, args := range [][]string{{"next"}, {"next", "-r", "me/here"}} {
		_, stderr, _ = runSplit(t, args...)
		if !strings.Contains(stderr, "note: 1 draft(s) hidden") {
			t.Errorf("%v: a draft nobody works here (%s) is still counted, alone:\n%s", args, other, stderr)
		}
	}
}

// The help of the three commands states the rule each implements.
func TestHelpStatesWhoWorksATask(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		want []string
	}{
		{"next", []string{"asks which checkout WORKS a task", "is in that repo's next and in no other", "the tasks ASSIGNED to the repo", "left to another repo's next"}},
		{"brief", []string{"`delegated` = every task delegated to this read's repo", "in any OPEN lane", "next: assignee-repo <owner/repo>"}},
		{"add", []string{"-r names where it belongs INSTEAD", "`assignee_repo` is set to", "--clear-assignee-repo"}},
	} {
		help := strings.Join(strings.Fields(mustRun(t, c.cmd, "--help")), " ")
		for _, w := range c.want {
			if !strings.Contains(help, strings.Join(strings.Fields(w), " ")) {
				t.Errorf("%s --help must state %q", c.cmd, w)
			}
		}
	}
}
