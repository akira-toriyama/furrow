package cli

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// archiveOne creates a task, moves it to done, and archives it by id; returns
// the id (now living only in .furrow/archive/).
func archiveOne(t *testing.T, title string) string {
	t.Helper()
	id := addTask(t, title)
	if _, code := run(t, "done", id); code != 0 {
		t.Fatalf("done failed for %s", id)
	}
	if _, code := run(t, "archive", id, "--yes"); code != 0 {
		t.Fatalf("archive failed for %s", id)
	}
	return id
}

func TestShowArchivedReadsRetiredTask(t *testing.T) {
	initStore(t)
	id := archiveOne(t, "retired task")

	out, code := run(t, "--json", "show", id, "--archived")
	if code != 0 {
		t.Fatalf("show --archived should find the task, exit=%d:\n%s", code, out)
	}
	if !strings.Contains(out, id) || !strings.Contains(out, "retired task") {
		t.Errorf("show --archived should return the archived task:\n%s", out)
	}
}

func TestShowPlainMissHintsArchived(t *testing.T) {
	initStore(t)
	id := archiveOne(t, "retired task")

	fe, out := runErr(t, "--json", "show", id)
	if fe == nil || fe.Code != core.CodeNotFound || fe.Subject != id {
		t.Fatalf("a plain show of an archived id should miss, got %+v", fe)
	}
	if out != "" {
		t.Errorf("a miss prints nothing on stdout, got:\n%s", out)
	}
	// The same details every id-keyed command's miss on an archived id carries.
	if got := detailIDs(fe, "archived"); len(got) != 1 || got[0] != id {
		t.Errorf("a miss on an archived id should list it in details.archived, got %#v", fe.Details)
	}
	if !strings.Contains(fe.Msg, "furrow show "+id+" --archived") {
		t.Errorf("the message should name the --archived read, got %q", fe.Msg)
	}
}

func TestShowGenuineMissHasNoArchivedKey(t *testing.T) {
	initStore(t)
	addTask(t, "live one")

	fe, _ := runErr(t, "--json", "show", "t-zzzz9")
	if fe == nil || fe.Code != core.CodeNotFound {
		t.Fatalf("unknown id should miss, got %+v", fe)
	}
	if fe.Details != nil || strings.Contains(fe.Msg, "archived") {
		t.Errorf("a genuine miss must NOT mention the archive, got %+v", fe)
	}
}

// --archived reads the archive ALONE: a live id misses there, and the miss says
// which store was read.
func TestShowArchivedMissesALiveTask(t *testing.T) {
	initStore(t)
	live := addTask(t, "live one")

	fe, out := runErr(t, "--json", "show", live, "--archived")
	if fe == nil || fe.Code != core.CodeNotFound || fe.Kind != core.KindNotFound || fe.Subject != live {
		t.Fatalf("a live id under --archived should miss, got %+v", fe)
	}
	if out != "" || !strings.Contains(fe.Msg, "is not in the archive") || !strings.Contains(fe.Msg, "`furrow show "+live+"`") {
		t.Errorf("the miss should name the archive and the read that finds the task, and print nothing, got %q / %q", fe.Msg, out)
	}
	// A typo is not a live task, and is not called one.
	if fe, _ := runErr(t, "show", "t-zzzz9", "--archived"); fe == nil || fe.Kind != core.KindNotFound || strings.Contains(fe.Msg, "live") {
		t.Errorf("an unknown id under --archived is a plain miss, got %+v", fe)
	}
}

func TestLsArchivedListsRetired(t *testing.T) {
	initStore(t)
	id := archiveOne(t, "retired task")
	live := addTask(t, "live task")

	out, code := run(t, "--json", "ls", "--all-repos")
	if code != 0 {
		t.Fatalf("ls exit=%d:\n%s", code, out)
	}
	if strings.Contains(out, id) {
		t.Errorf("hot ls must not include the archived task:\n%s", out)
	}
	if !strings.Contains(out, live) {
		t.Errorf("hot ls should include the live task:\n%s", out)
	}

	out, code = run(t, "--json", "ls", "--archived", "--all-repos")
	if code != 0 {
		t.Fatalf("ls --archived exit=%d:\n%s", code, out)
	}
	if !strings.Contains(out, id) {
		t.Errorf("ls --archived should include the archived task:\n%s", out)
	}
	if strings.Contains(out, live) {
		t.Errorf("ls --archived must not include the live task:\n%s", out)
	}
}

func TestLsArchivedEmptyWhenNothingArchived(t *testing.T) {
	initStore(t)
	addTask(t, "live only")

	out, code := run(t, "--json", "ls", "--archived", "--all-repos")
	if code != 0 {
		t.Fatalf("ls --archived on a never-archived board should exit 0, got %d:\n%s", code, out)
	}
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("nothing archived should be [], got:\n%s", out)
	}
}

func TestShowArchivedRejectsBacklinks(t *testing.T) {
	initStore(t)
	id := archiveOne(t, "retired task")

	// --archived and --backlinks are mutually exclusive (backlinks scans the hot
	// bodies, which can't reference an archived id in the hot index).
	_, code := run(t, "show", id, "--archived", "--backlinks")
	if code != int(core.CodeValidation) {
		t.Fatalf("--archived with --backlinks should exit 2, got %d", code)
	}
}
