package cli

import (
	"strings"
	"testing"
)

// `ls -q id:a,b,c` is how several tasks are read at once, and it dropped an id
// that names no task with nothing on stderr: one row and exit 0 for two ids
// (t-yp8r). The read stays exit 0, and a note names the value.
func TestAQueryNamesTheIDsNoTaskHas(t *testing.T) {
	initStore(t)
	live := addTask(t, "live", "--lane", "ready")
	old := addTask(t, "old", "--lane", "ready")
	mustRun(t, "done", old)
	mustRun(t, "archive", old, "--yes")

	stdout, stderr := mustSplit(t, "ls", "-q", "id:"+live+",t-nope,"+old+",t-nope", "--ndjson")
	if strings.Count(stdout, "\n") != 1 || !strings.Contains(stdout, live) {
		t.Errorf("the ids that match are still listed:\n%s", stdout)
	}
	want := "note: no task on the board has an id that begins with t-nope or " + old + " (-q id:); " +
		old + " is archived — `furrow ls --archived --all-repos -q id:" + old + "` lists what is there\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if got := mustRun(t, "ls", "--archived", "--all-repos", "-q", "id:"+old); !strings.Contains(got, old) {
		t.Errorf("the read the note prints must list the task:\n%s", got)
	}

	// The other way round, and no word about a value that finds something.
	if _, stderr := mustSplit(t, "ls", "--archived", "-q", "id:"+old+","+live); stderr != "note: no archived task has an id that begins with "+live+
		" (-q id:); "+live+" is on the board — `furrow ls --all-repos -q id:"+live+"` lists what is there\n" {
		t.Errorf("--archived: stderr = %q", stderr)
	}
	if _, stderr := mustSplit(t, "ls", "-q", "id:t-,"+live[:4]); stderr != "" {
		t.Errorf("a prefix that matches is no miss: stderr = %q", stderr)
	}
}

// Every read that takes -q says it, and so does a write that selects by it. A
// mistyped `-id:` is the costly one: the task it was to spare is in the write.
func TestEveryQueryNamesTheIDsNoTaskHas(t *testing.T) {
	initStore(t)
	id := addTask(t, "zebra", "--lane", "ready")
	for _, args := range [][]string{
		{"ls", "--tree", "-q", "id:t-nope"},
		{"next", "-q", "id:t-nope"},
		{"revisit", "-q", "id:t-nope"},
		{"stats", "-q", "id:t-nope"},
		{"stats", "--since", "2020-01-01", "-q", "id:t-nope"},
		{"search", "zebra", "-q", "id:t-nope"},
		{"search", "zebra", "--archived", "-q", "id:t-nope"},
		{"done", "-q", "lane:ready -id:t-nope"},
		{"move", "-q", "id:t-nope", "backlog"},
		{"set", "-q", "id:t-nope", "--value", "3"},
	} {
		if _, stderr := mustSplit(t, args...); strings.Count(stderr, "begins with t-nope (-q id:)\n") != 1 {
			t.Errorf("%v: stderr = %q, want one note naming t-nope", args, stderr)
		}
	}

	// stats' window reads the archive beside the board, so an archived id is
	// in it.
	mustRun(t, "done", id)
	mustRun(t, "archive", id, "--yes")
	if _, stderr := mustSplit(t, "stats", "--since", "2020-01-01", "-q", "id:"+id); stderr != "" {
		t.Errorf("a windowed stats read an archived task and noted it as a miss: %q", stderr)
	}
}

// An id the repo scope hides is a task of the board: `ls` counts it in the note
// on the scope, and this one does not call it missing.
func TestAnIDOutsideTheScopeIsNotCalledMissing(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "default_repo", "o/here")
	there := addTask(t, "there", "-r", "o/there")
	want := "note: 1 task(s) outside o/here hidden — furrow ls -q id:" + there + " --all-repos\n"
	if _, stderr := mustSplit(t, "ls", "-r", "o/here", "-q", "id:"+there); stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}
