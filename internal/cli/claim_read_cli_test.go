package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// claimedBoard is an epic with three ready tasks, the middle one claimed by
// thread-7 at a fixed instant; the clock is the test's to move.
func claimedBoard(t *testing.T) (box, held string, at time.Time) {
	t.Helper()
	initStore(t)
	at = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	testClock = instantClock{at}
	t.Cleanup(func() { testClock = nil })
	mustRun(t, "epic", "add", "epic", "-r", "acme/app")
	var epics []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "ls")), &epics); err != nil || len(epics) != 1 {
		t.Fatalf("epic ls: %v", err)
	}
	box = epics[0].ID
	mustRun(t, "epic", "move", box, "active")
	addTask(t, "first", "--lane", "ready", "-e", box, "-r", "acme/app")
	held = addTask(t, "second", "--lane", "ready", "-e", box, "-r", "acme/app")
	addTask(t, "third", "--lane", "ready", "-e", box, "-r", "acme/app")
	as(t, "thread-7")
	mustRun(t, "claim", held)
	as(t, "")
	return box, held, at
}

// claimRows are the lines of a human read that carry a claim tag.
func claimRows(stdout string) []string {
	var rows []string
	for _, line := range strings.Split(stdout, "\n") {
		if strings.Contains(line, "claimed by ") {
			rows = append(rows, line)
		}
	}
	return rows
}

// Every human read that prints a task as a row tags the one somebody holds,
// with the holder's name, and no other row.
func TestCLIReadsTagTheClaimedRow(t *testing.T) {
	box, held, _ := claimedBoard(t)
	for _, args := range [][]string{
		{"ls"}, {"ls", "--tree"}, {"next"}, {"brief"}, {"epic", "show", box}, {"revisit"},
	} {
		rows := claimRows(mustRun(t, args...))
		if len(rows) != 1 || !strings.Contains(rows[0], held) || !strings.Contains(rows[0]+"  ", "  claimed by thread-7  ") {
			t.Errorf("%v tagged %v, want the one row of %s carrying `claimed by thread-7`", args, rows, held)
		}
	}
}

// `show` says who holds the task and for how long: whole hours while there is
// one, minutes under that, and the deadline in the board's calendar — a zone
// this test declares, so the line cannot pass by printing the machine's.
func TestCLIShowPrintsTheClaimLine(t *testing.T) {
	_, held, at := claimedBoard(t)
	mustRun(t, "config", "set", "due.timezone", "Asia/Kolkata")
	for _, tc := range []struct {
		after time.Duration
		left  string
	}{
		{0, "24h left"},
		{90 * time.Minute, "22h left"},
		{core.ClaimTTL - time.Hour, "1h left"},
		{core.ClaimTTL - 59*time.Minute, "59m left"},
		{core.ClaimTTL - time.Minute, "1m left"},
		{core.ClaimTTL - 30*time.Second, "under a minute left"},
	} {
		testClock = instantClock{at.Add(tc.after)}
		stdout := mustRun(t, "show", held, "--no-body")
		want := "claim:    thread-7, " + tc.left + " (until 2026-12-16 14:30 +05:30)\n"
		if !strings.Contains(stdout, want) {
			t.Errorf("%v after the claim, show printed:\n%s\nwant the line %q", tc.after, stdout, want)
		}
	}
	testClock = instantClock{at.Add(core.ClaimTTL)}
	if stdout := mustRun(t, "show", held, "--no-body"); strings.Contains(stdout, "claim") {
		t.Errorf("at the deadline nobody holds the task, show printed:\n%s", stdout)
	}
}

// A claim that ran out, and one on a closed task, are on no row and in no
// selection: the reads agree with the JSON that nobody holds those.
func TestCLIReadsDropAClaimThatDoesNotHold(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, held string, at time.Time){
		"ran out": func(t *testing.T, held string, at time.Time) { testClock = instantClock{at.Add(core.ClaimTTL)} },
		"closed":  func(t *testing.T, held string, at time.Time) { mustRun(t, "done", held) },
	} {
		t.Run(name, func(t *testing.T) {
			box, held, at := claimedBoard(t)
			end(t, held, at)
			for _, args := range [][]string{
				{"ls", "--all"}, {"ls", "--tree", "--all"}, {"next"}, {"brief"}, {"epic", "show", box}, {"show", held},
			} {
				if stdout := mustRun(t, args...); strings.Contains(stdout, "claim") {
					t.Errorf("%v still shows a claim:\n%s", args, stdout)
				}
			}
			if got := mustRun(t, "--json", "ls", "--all", "-q", "has:claim"); strings.TrimSpace(got) != "[]" {
				t.Errorf("has:claim selected: %s", got)
			}
		})
	}
}

// A claim is shown, not acted on: `next` hands out the same tasks in the same
// order before and after one of them is claimed.
//
// bite-exempt: pins unchanged behaviour — this change adds the claim to what
// `next` prints and must leave what it picks alone, which the base tree
// already did.
func TestCLINextKeepsItsOrderAcrossAClaim(t *testing.T) {
	initStore(t)
	ids := func() string {
		var rows []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(mustRun(t, "--json", "next")), &rows); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return strings.Join(out, " ")
	}
	addTask(t, "first", "--lane", "ready")
	second := addTask(t, "second", "--lane", "ready")
	addTask(t, "third", "--lane", "ready")
	before := ids()
	as(t, "thread-7")
	mustRun(t, "claim", second)
	if after := ids(); after != before || !strings.Contains(after, second) {
		t.Errorf("next changed across the claim:\nbefore %s\nafter  %s", before, after)
	}
}

// The two query words reach the CLI and its vocabulary.
func TestCLIQuerySelectsByClaim(t *testing.T) {
	_, held, _ := claimedBoard(t)
	for _, q := range []string{"has:claim", "claim:thread-7"} {
		var rows []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(mustRun(t, "--json", "ls", "-q", q)), &rows); err != nil || len(rows) != 1 || rows[0].ID != held {
			t.Errorf("ls -q %s = %+v (%v), want only %s", q, rows, err, held)
		}
	}
	if got := mustRun(t, "--json", "ls", "-q", "claim:someone-else"); strings.TrimSpace(got) != "[]" {
		t.Errorf("claim:someone-else selected: %s", got)
	}
	for _, vocab := range []string{"query-qualifiers", "query-presence"} {
		if !strings.Contains("\n"+mustRun(t, "vocab", vocab), "\nclaim\n") {
			t.Errorf("vocab %s does not list claim", vocab)
		}
	}
}

// brief's delegated band is where a checkout meets the tasks another repo
// handed it, so its row says when one of them is already taken.
func TestCLIBriefTagsAClaimedDelegatedRow(t *testing.T) {
	initStore(t)
	testClock = instantClock{time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	t.Cleanup(func() { testClock = nil })
	homeBox := addEpic(t, "home plan", "--repo", "o/home")
	mustRun(t, "epic", "move", homeBox, "active")
	handed := addTask(t, "handed", "--lane", "ready", "-r", "o/home", "-e", homeBox)
	mustRun(t, "set", handed, "--assignee-repo", "o/worker")
	as(t, "thread-7")
	mustRun(t, "claim", handed)
	as(t, "")
	mustRun(t, "config", "set", "default_repo", "o/worker")

	out := mustRun(t, "brief")
	_, band, found := strings.Cut(out, "delegated (1):\n")
	if !found {
		t.Fatalf("brief has no delegated band:\n%s", out)
	}
	row, _, _ := strings.Cut(band, "\n")
	if !strings.Contains(row, handed) || !strings.HasSuffix(row, "  claimed by thread-7") {
		t.Errorf("the delegated row = %q, want %s ending `claimed by thread-7`", row, handed)
	}
}

// brief tags a held task in every band that prints it: the blocked band and
// the due band's overdue and today rows here, the next band in
// TestCLIReadsTagTheClaimedRow.
func TestCLIBriefTagsAClaimInEveryBand(t *testing.T) {
	box, held, _ := claimedBoard(t)
	add := func(title string, extra ...string) string {
		return addTask(t, append([]string{title, "--lane", "ready", "-e", box, "-r", "acme/app"}, extra...)...)
	}
	waits := add("waits")
	mustRun(t, "set", waits, "--add-dep", held)
	late := add("late", "--due", dayOffset(t, -2))
	today := add("today", "--due", dayOffset(t, 0))
	as(t, "thread-7")
	for _, id := range []string{waits, late, today} {
		mustRun(t, "claim", id)
	}
	as(t, "")

	out := mustRun(t, "brief")
	for _, c := range []struct {
		id   string
		rows int
		what string
	}{
		{waits, 1, "the blocked band"},
		{late, 1, "the due band's overdue row; the next band is capped above it"},
		{today, 1, "the due band's today row"},
	} {
		n := 0
		for _, line := range strings.Split(out, "\n") {
			// A row is the line that opens with the task; the blocked row's
			// trail names other ids.
			if f := strings.Fields(line); len(f) < 2 || f[1] != c.id {
				continue
			}
			n++
			if !strings.Contains(line+"  ", "  claimed by thread-7  ") {
				t.Errorf("brief's row of %s carries no claim tag: %q", c.id, line)
			}
		}
		if n != c.rows {
			t.Errorf("brief prints %s on %d row(s), want %d (%s):\n%s", c.id, n, c.rows, c.what, out)
		}
	}
}

// The preview of a -q write lists the tasks it would touch as rows, and the
// one somebody holds says so before the write is confirmed.
func TestCLIWritePreviewTagsTheClaimedRow(t *testing.T) {
	_, held, _ := claimedBoard(t)
	rows := claimRows(mustRun(t, "set", "-q", "lane:ready", "--lane", "backlog"))
	if len(rows) != 1 || !strings.Contains(rows[0], held) || !strings.HasSuffix(rows[0], "  claimed by thread-7") {
		t.Errorf("the preview tagged %v, want the one row of %s ending `claimed by thread-7`", rows, held)
	}
}
