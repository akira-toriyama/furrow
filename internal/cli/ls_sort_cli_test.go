package cli

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// lsIDs runs `ls --json ...` and returns the ids in output order.
func lsIDs(t *testing.T, args ...string) []string {
	t.Helper()
	full := append([]string{"--json", "ls"}, args...)
	out, code := run(t, full...)
	if code != 0 {
		t.Fatalf("ls exit=%d:\n%s", code, out)
	}
	return jsonIDs(t, out)
}

func TestLsSortByValue(t *testing.T) {
	initStore(t)
	lo := addTask(t, "lo", "--value", "1")
	hi := addTask(t, "hi", "--value", "5")
	mid := addTask(t, "mid", "--value", "3")
	un := addTask(t, "unset") // no value

	got := lsIDs(t, "--sort", "value")
	want := []string{hi, mid, lo, un}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("--sort value = %v, want %v", got, want)
	}

	// --reverse flips ranked order but keeps the unset task last.
	got = lsIDs(t, "--sort", "value", "--reverse")
	want = []string{lo, mid, hi, un}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("--sort value --reverse = %v, want %v", got, want)
	}
}

func TestLsSortValueTopN(t *testing.T) {
	initStore(t)
	addTask(t, "lo", "--value", "1")
	hi := addTask(t, "hi", "--value", "5")
	mid := addTask(t, "mid", "--value", "3")

	// -n with --sort takes the top N of the SORTED set, not canonical first-N.
	got := lsIDs(t, "--sort", "value", "-n", "2")
	if len(got) != 2 || got[0] != hi || got[1] != mid {
		t.Errorf("--sort value -n2 should be top 2 [hi,mid], got %v", got)
	}
}

func TestLsUnknownSortExit2(t *testing.T) {
	initStore(t)
	addTask(t, "x")

	fe, _ := runErr(t, "--json", "ls", "--sort", "bogus")
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("unknown --sort should exit 2, got %+v", fe)
	}
	if len(fe.Candidates) == 0 {
		t.Errorf("unknown --sort should carry valid fields in candidates")
	}
}

func TestLsInvalidDateExit2(t *testing.T) {
	initStore(t)
	addTask(t, "x")

	_, code := run(t, "ls", "-q", "updated:>=not-a-date")
	if code != int(core.CodeValidation) {
		t.Fatalf("an invalid date in -q updated: should exit 2, got %d", code)
	}
}

func TestLsUpdatedWindowAcceptsDates(t *testing.T) {
	initStore(t)
	addTask(t, "x")

	// A well-formed date window is accepted (exit 0); all tasks share the fixed
	// test clock, so this asserts parsing/plumbing, not the boundary itself
	// (covered at the app layer with seeded timestamps).
	_, code := run(t, "ls", "-q", "updated:>=2000-01-01 updated:<=2100-12-31")
	if code != 0 {
		t.Fatalf("a valid date window should exit 0, got %d", code)
	}
	out, code := run(t, "--json", "ls", "-q", "updated:>=2099-01-01")
	if code != 0 {
		t.Fatalf("empty date window should exit 0, got %d:\n%s", code, out)
	}
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("a window matching nothing should print [], got:\n%s", out)
	}
}

// `ls --sort closed` orders by the close stamp. `--sort updated` was the only
// way to ask for "the most recently closed", and a note on a closed task moves
// it to the front of that order; four readers of four re-sorted `--json` by
// `closed` with jq instead. The sort orders and nothing else: on its own it
// still lists the open tasks, each with no `closed`.
func TestLsSortByClosed(t *testing.T) {
	initStore(t)
	t.Cleanup(func() { testClock = nil })
	first := addTask(t, "closed first")
	second := addTask(t, "closed second")
	third := addTask(t, "closed third")
	open := addTask(t, "still open", "--lane", "ready")
	iced := addTask(t, "parked", "--lane", "icebox")
	for i, id := range []string{first, second, third} {
		testClock = shiftedClock{time.Duration(i+1) * time.Hour}
		mustRun(t, "done", id)
	}
	testClock = shiftedClock{9 * time.Hour}
	mustRun(t, "note", first, "a word after the close")

	same := func(label string, got []string, want ...string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s = %v, want %v", label, got, want)
		}
	}
	same("--lane done --sort closed", lsIDs(t, "--lane", "done", "--sort", "closed"), third, second, first)
	same("--lane done --sort closed -n2", lsIDs(t, "--lane", "done", "--sort", "closed", "-n", "2"), third, second)
	same("--lane done --sort closed --reverse", lsIDs(t, "--lane", "done", "--sort", "closed", "--reverse"), first, second, third)
	// What the new key is for: the note moved `updated`, not `closed`.
	same("--lane done --sort updated", lsIDs(t, "--lane", "done", "--sort", "updated"), first, third, second)

	// A task with no close stamp is last either way; among those, id order.
	unclosed := []string{open, iced}
	slices.Sort(unclosed)
	same("--all --sort closed", lsIDs(t, "--all", "--sort", "closed"), append([]string{third, second, first}, unclosed...)...)
	same("--all --sort closed --reverse", lsIDs(t, "--all", "--sort", "closed", "--reverse"), append([]string{first, second, third}, unclosed...)...)

	// The sort names no closed task: the open-only default holds.
	stdout, stderr := mustSplit(t, "--json", "ls", "--sort", "closed")
	same("--sort closed alone", jsonIDs(t, stdout), unclosed...)
	if !strings.Contains(stderr, "3 closed task(s) hidden") {
		t.Errorf("--sort closed alone should say what the default hid, stderr:\n%s", stderr)
	}

	help := flatHelp(t, "ls")
	for _, want := range []string{
		"by updated|created|closed|start|due|value|effort",
		"as does a task with no `start` or `due`, or with no `closed` (an open one, or one parked outside the done lane)",
		"--sort only orders: `--sort closed` on its own still lists the open tasks",
		"furrow ls --lane done --sort closed -n5 # the five most recently closed",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("furrow ls --help lacks %q", want)
		}
	}
}

// `ls --sort due` orders as `--sort start` does: the latest first, --reverse the
// soonest, and a task with no due date last either way. `start` was a field and
// `due` was not, so "what is due next" took jq (t-yp8r).
func TestLsSortByDue(t *testing.T) {
	initStore(t)
	late := addTask(t, "late", "--due", "2027-03-01")
	undated := addTask(t, "undated", "--start", "2027-01-01")
	soon := addTask(t, "soon", "--due", "2027-01-15")
	mid := addTask(t, "mid", "--due", "2027-02-01T09:00:00Z")
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"--sort", "due"}, []string{late, mid, soon, undated}},
		{[]string{"--sort", "due", "--reverse"}, []string{soon, mid, late, undated}},
		{[]string{"--sort", "due", "--reverse", "-n", "1"}, []string{soon}},
	} {
		if got := lsIDs(t, c.args...); !slices.Equal(got, c.want) {
			t.Errorf("ls %v = %v, want %v", c.args, got, c.want)
		}
	}
}
