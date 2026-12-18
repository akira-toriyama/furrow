package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// A task filed under an epic that shares no repo with it: the write that put
// it there says so in a note, `furrow lint` reports it as the warn
// epic-other-repo, and either way out the message names clears both.
func TestCLIEpicOtherRepoIsSaidAtTheWriteAndByLint(t *testing.T) {
	initStore(t)
	epicID := func(title, repo string) string {
		t.Helper()
		var e struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "add", title, "--repo", repo)), &e); err != nil || e.ID == "" {
			t.Fatalf("epic add %s: %v", title, err)
		}
		return e.ID
	}
	glyph := epicID("glyph work", "o/glyph")
	zmk := epicID("zmk work", "o/zmk")
	warns := func() string {
		t.Helper()
		out, _ := run(t, "lint", "--code", "epic-other-repo")
		return out
	}
	const note = "(lint: epic-other-repo)"

	// add: another repo's task, filed into glyph's epic.
	out, se := mustSplit(t, "--json", "add", "a zmk task", "-e", glyph, "-r", "o/zmk", "--lane", "backlog")
	var task struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &task); err != nil || task.ID == "" {
		t.Fatalf("add --json stdout is not the task: %v\n%s", err, out)
	}
	want := "note: " + task.ID + ": epic " + glyph + " is of o/glyph and this task of o/zmk — no repo in common: re-file the task (`furrow set " + task.ID + " -e <epic>`), or add its repo to the epic (`furrow epic set " + glyph + " --add-repo <repo>`) " + note
	if !strings.Contains(se, want) {
		t.Errorf("add stderr = %q\nwant the note %q", se, want)
	}
	if got := warns(); !strings.Contains(got, "epic-other-repo") || !strings.Contains(got, task.ID) {
		t.Errorf("lint must report epic-other-repo on %s:\n%s", task.ID, got)
	}
	if _, code := run(t, "lint"); code != 0 {
		t.Errorf("lint exit = %d: epic-other-repo is a warn and must not fail lint", code)
	}

	// A write that changes neither side says nothing.
	if _, se := mustSplit(t, "set", task.ID, "--value", "3"); strings.Contains(se, note) {
		t.Errorf("a set that touched neither the epic nor the repos repeated the note: %q", se)
	}

	// The first way out: re-file under an epic of its repo.
	if _, se := mustSplit(t, "set", task.ID, "-e", zmk); strings.Contains(se, note) {
		t.Errorf("re-filed under its own repo's epic, set still notes: %q", se)
	}
	if got := warns(); strings.Contains(got, task.ID) {
		t.Errorf("lint still reports %s after the re-file:\n%s", task.ID, got)
	}

	// set: moved back, the note comes from set.
	if _, se := mustSplit(t, "set", task.ID, "-e", glyph); !strings.Contains(se, note) || !strings.Contains(se, task.ID) {
		t.Errorf("set -e into another repo's epic: stderr %q, want the note", se)
	}
	// The second way out: the epic names the task's repo too.
	mustRun(t, "epic", "set", glyph, "--add-repo", "o/zmk")
	if got := warns(); strings.Contains(got, task.ID) {
		t.Errorf("lint still reports %s after the epic gained its repo:\n%s", task.ID, got)
	}

	// A delegation into the epic's repo is that repo's work: no finding.
	out, se = mustSplit(t, "--json", "add", "a wish worked by zmk", "-e", zmk, "-r", "o/kiln", "--assignee-repo", "o/zmk", "--lane", "backlog")
	if strings.Contains(se, note) {
		t.Errorf("a task delegated to the epic's repo was noted: %q", se)
	}
	// Dropping the assignee leaves a kiln task in zmk's epic.
	if err := json.Unmarshal([]byte(out), &task); err != nil {
		t.Fatal(err)
	}
	if _, se := mustSplit(t, "set", task.ID, "--clear-assignee-repo"); !strings.Contains(se, note) {
		t.Errorf("set --clear-assignee-repo left a kiln task in zmk's epic: stderr %q, want the note", se)
	}

	// A board that ignores the code hears neither lint nor the note.
	writeConfig(t, "[lint]\nignore_codes = [\"epic-other-repo\"]\n")
	if _, se := mustSplit(t, "add", "ignored", "-e", zmk, "-r", "o/kiln", "--assignee-repo", "o/kiln", "--lane", "backlog"); strings.Contains(se, note) {
		t.Errorf("the board ignores epic-other-repo, and add still notes: %q", se)
	}
	if got := warns(); strings.Contains(got, "no repo in common") {
		t.Errorf("the board ignores epic-other-repo, and lint still reports it:\n%s", got)
	}
}
