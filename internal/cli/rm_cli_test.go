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

// rm previews by default, deletes shard + body with --yes, and its --json is
// the {dry_run, force, tasks, references} report on both.
func TestRmPreviewThenYes(t *testing.T) {
	initStore(t)
	id := addTask(t, "filed too early")
	dir := os.Getenv(app.EnvDir)

	out, code := run(t, "rm", id)
	if code != 0 || !strings.Contains(out, "would remove 1 task(s)") || !strings.Contains(out, "re-run with --yes") {
		t.Fatalf("preview: exit %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "tasks", id+".json")); err != nil {
		t.Fatalf("preview deleted the shard: %v", err)
	}

	out, code = run(t, "rm", id, "--yes", "--json")
	if code != 0 {
		t.Fatalf("rm --yes: exit %d\n%s", code, out)
	}
	var rep struct {
		DryRun     bool        `json:"dry_run"`
		Force      bool        `json:"force"`
		Tasks      []core.Task `json:"tasks"`
		References struct {
			Deps  []any `json:"deps"`
			Links []any `json:"links"`
		} `json:"references"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse report: %v\n%s", err, out)
	}
	if rep.DryRun || rep.Force || len(rep.Tasks) != 1 || rep.Tasks[0].ID != id || rep.References.Deps == nil || rep.References.Links == nil {
		t.Errorf("report = %+v", rep)
	}
	for _, p := range []string{filepath.Join("tasks", id+".json"), filepath.Join("bodies", id+".md")} {
		if _, err := os.Stat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Errorf("%s survived rm --yes (err %v)", p, err)
		}
	}
	fe, _ := runErr(t, "show", id)
	if fe == nil || fe.Kind != core.KindNotFound {
		t.Errorf("show after rm: %v", fe)
	}
}

// A referenced target is exit 2 kind referenced with details.references;
// --force severs and the human output lists what it severed.
func TestRmReferencedAndForce(t *testing.T) {
	initStore(t)
	target := addTask(t, "target")
	waits := addTask(t, "waits", "--dep", target)

	fe, _ := runErr(t, "rm", target, "--yes")
	if fe == nil || fe.Kind != core.KindReferenced || fe.Code != core.CodeValidation {
		t.Fatalf("want referenced exit 2, got %v", fe)
	}
	d, _ := fe.Details.(map[string]any)
	if d == nil || d["references"] == nil {
		t.Errorf("details = %v", fe.Details)
	}

	out, code := run(t, "rm", target, "--force", "--yes")
	if code != 0 || !strings.Contains(out, "removed 1 task(s)") || !strings.Contains(out, "dep      "+waits+" -> "+target) {
		t.Fatalf("rm --force: exit %d\n%s", code, out)
	}
	out, _ = run(t, "show", waits, "--json")
	if !strings.Contains(out, `"deps": []`) {
		t.Errorf("dep edge survived:\n%s", out)
	}
}

// An archived id is not removable from the hot board: the miss says so and
// points at unarchive.
func TestRmArchivedIdSaysSo(t *testing.T) {
	initStore(t)
	id := archiveOne(t, "retired")
	fe, _ := runErr(t, "rm", id, "--yes")
	if fe == nil || fe.Kind != core.KindNotFound {
		t.Fatalf("want not-found, got %v", fe)
	}
	d, _ := fe.Details.(map[string]any)
	if d == nil || d["archived"] == nil || !strings.Contains(fe.Msg, "unarchive") {
		t.Errorf("no archived enrichment: %v / %s", fe.Details, fe.Msg)
	}
	if _, code := run(t, "show", id, "--archived"); code != 0 {
		t.Error("the archived task was touched")
	}
}

// epic rm: refused on members, --force unfiles them and deletes the shard +
// body; the report carries the epic as it was.
func TestEpicRmForce(t *testing.T) {
	initStore(t)
	box := addEpic(t, "epic")
	member := addTask(t, "member", "-e", box)
	dir := os.Getenv(app.EnvDir)

	fe, _ := runErr(t, "epic", "rm", box, "--yes")
	if fe == nil || fe.Kind != core.KindReferenced {
		t.Fatalf("want referenced, got %v", fe)
	}
	out, code := run(t, "epic", "rm", box, "--force", "--yes", "--json")
	if code != 0 {
		t.Fatalf("epic rm: exit %d\n%s", code, out)
	}
	var rep struct {
		DryRun     bool        `json:"dry_run"`
		Epics      []core.Epic `json:"epics"`
		References struct {
			Members []struct {
				Task string `json:"task"`
				Epic string `json:"epic"`
			} `json:"members"`
		} `json:"references"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("parse: %v\n%s", err, out)
	}
	if rep.DryRun || len(rep.Epics) != 1 || rep.Epics[0].ID != box || len(rep.References.Members) != 1 || rep.References.Members[0].Task != member {
		t.Errorf("report = %+v", rep)
	}
	for _, p := range []string{filepath.Join("epics", box+".json"), filepath.Join("bodies", box+".md")} {
		if _, err := os.Stat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Errorf("%s survived epic rm (err %v)", p, err)
		}
	}
	out, _ = run(t, "show", member, "--json", "--no-body")
	if strings.Contains(out, box) {
		t.Errorf("member still filed:\n%s", out)
	}
	if fe, _ := runErr(t, "epic", "show", box); fe == nil || fe.Kind != core.KindEpicNotFound {
		t.Errorf("epic show after rm: %v", fe)
	}
}

// rm is the ONE path that ends a recurrence: the rule is held by exactly one
// live task and only a close hands it on, so deleting that task destroys the
// series with nothing left behind to say so (lint stays clean). The preview
// must disclose it, and so must the --yes apply — an operator who passes --yes
// straight away never sees a preview. It must also stay QUIET on an ordinary
// task: a note that cries wolf teaches the reader to skip it.
func TestRmRepeatingSaysSeriesEnds(t *testing.T) {
	initStore(t)
	id := addTask(t, "water the plants", "--due", "2030-05-01", "--repeat", "daily")
	plain := addTask(t, "filed too early")

	out, code := run(t, "rm", id)
	if code != 0 {
		t.Fatalf("preview: exit %d\n%s", code, out)
	}
	for _, want := range []string{
		"repeat: " + id + " carries a series",
		"FREQ=DAILY",
		"due 2030-0",
		"removing it ends the series; no next occurrence is minted",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("preview does not say %q:\n%s", want, out)
		}
	}

	out, code = run(t, "rm", id, "--yes")
	if code != 0 {
		t.Fatalf("apply: exit %d\n%s", code, out)
	}
	for _, want := range []string{
		"repeat: " + id + " carried a series",
		"FREQ=DAILY",
		"the series ended; no next occurrence was minted",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("apply does not say %q:\n%s", want, out)
		}
	}

	for _, args := range [][]string{{"rm", plain}, {"rm", plain, "--yes"}} {
		out, code = run(t, args...)
		if code != 0 {
			t.Fatalf("%v: exit %d\n%s", args, code, out)
		}
		if strings.Contains(out, "repeat:") {
			t.Errorf("%v cried wolf on a task carrying no rule:\n%s", args, out)
		}
	}
}

// An asset another body still shows survives rm and the report says so: the
// human output names the holder, --json carries assets.kept (t-7hhb).
func TestRmKeepsAssetAnotherBodyShows(t *testing.T) {
	initStore(t)
	owner := addTask(t, "owner")
	reader := addTask(t, "reader")
	src := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(src, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := run(t, "attach", owner, src, "--json")
	if code != 0 {
		t.Fatalf("attach: %s", out)
	}
	var att struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal([]byte(out), &att); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, "note", reader, "![shot]("+att.Ref+")"); code != 0 {
		t.Fatalf("note: %s", out)
	}
	out, code = run(t, "rm", owner, "--yes")
	if code != 0 || !strings.Contains(out, "asset kept in the board's files: bodies/"+att.Ref+" — still held by "+reader) {
		t.Fatalf("rm must say what it kept and for whom: exit %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv(app.EnvDir), "bodies", att.Ref)); err != nil {
		t.Fatalf("the reader's file must survive: %v", err)
	}
	out, code = run(t, "rm", reader, "--json")
	var rep struct {
		Assets struct {
			Deleted []string `json:"deleted"`
			Kept    []any    `json:"kept"`
		} `json:"assets"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil || code != 0 {
		t.Fatalf("preview: exit %d %v\n%s", code, err, out)
	}
	if len(rep.Assets.Deleted) != 1 || len(rep.Assets.Kept) != 0 {
		t.Errorf("the last holder's preview must show the file going: %+v", rep.Assets)
	}
}

// A follower's anchor is the second pointer from task to epic, so it alone makes
// `epic rm` refuse — and the human output has to NAME what --force severed.
// printReferences rendered four of the five reference kinds when v11 added the
// fifth, so the severed followers were visible only in --json and in the
// refusal message: a reader of the apply could not learn that a due had stopped
// following the epic.
func TestEpicRmNamesSeveredFollowers(t *testing.T) {
	initStore(t)
	box := addEpicWithAnchor(t, "epic", "2026-11-21")
	dated := addTask(t, "dated", "--due", "2026-11-14", "--follows", box)

	fe, _ := runErr(t, "epic", "rm", box, "--yes")
	if fe == nil || fe.Kind != core.KindReferenced {
		t.Fatalf("an epic whose only pointer is a follower must refuse: got %v", fe)
	}
	if !strings.Contains(fe.Msg, dated) {
		t.Errorf("refusal does not name the follower %s:\n%s", dated, fe.Msg)
	}

	// the preview names it too, before anything is written
	prev, code := run(t, "epic", "rm", box, "--force")
	if code != 0 {
		t.Fatalf("epic rm --force preview: exit %d\n%s", code, prev)
	}
	if !strings.Contains(prev, "follower ") || !strings.Contains(prev, dated) {
		t.Errorf("preview does not name the follower it would sever:\n%s", prev)
	}

	out, code := run(t, "epic", "rm", box, "--force", "--yes")
	if code != 0 {
		t.Fatalf("epic rm --force --yes: exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "follower ") || !strings.Contains(out, dated) {
		t.Errorf("apply does not name the follower it severed:\n%s", out)
	}

	// severed means the pointer is dropped and the due stays put
	shown, _ := run(t, "show", dated, "--json", "--no-body")
	if strings.Contains(shown, box) {
		t.Errorf("the follows pointer survived epic rm --force:\n%s", shown)
	}
	var row struct {
		Due string `json:"due"`
	}
	if err := json.Unmarshal([]byte(shown), &row); err != nil {
		t.Fatalf("show --json: %v\n%s", err, shown)
	}
	if !endOfLocalDay(t, row.Due, 2026, 11, 14) {
		t.Errorf("severing moved the due:\n%s", shown)
	}
}

// An archived task still names its epic, so `epic rm` counts it: the epic was
// deleted without a word, and `unarchive` then brought back a task filed under
// nothing, which `lint` passed too. --force severs it where it lies.
func TestEpicRmCountsArchivedMembers(t *testing.T) {
	initStore(t)
	box := addEpicWithAnchor(t, "epic", "2026-11-21")
	gone := addTask(t, "gone", "-e", box, "--due", "2026-11-14", "--follows", box)
	mustRun(t, "done", gone)
	mustRun(t, "archive", gone, "--yes")

	fe, _ := runErr(t, "epic", "rm", box, "--yes")
	if fe == nil || fe.Kind != core.KindReferenced || !strings.Contains(fe.Msg, "1 archived member(s): "+gone) {
		t.Fatalf("epic rm over an archived member = %+v; want referenced, naming %s", fe, gone)
	}
	live := addTask(t, "live", "-e", box)
	fe, _ = runErr(t, "epic", "rm", box)
	if fe == nil || !strings.Contains(fe.Msg, "1 member(s): "+live) || !strings.Contains(fe.Msg, "1 archived member(s): "+gone) {
		t.Fatalf("the refusal must count the two stores apart: %+v", fe)
	}

	prev := mustRun(t, "epic", "rm", box, "--force")
	for _, want := range []string{"members: 1 on the board, 1 in archive/", live + " in " + box + " (unfiled)", gone + " in " + box + " (unfiled, archived)", gone + " of " + box + " (follows dropped, archived)"} {
		if !strings.Contains(prev, want) {
			t.Errorf("the preview must say %q:\n%s", want, prev)
		}
	}
	if out := mustRun(t, "show", gone, "--archived", "--json", "--no-body"); !strings.Contains(out, box) {
		t.Fatalf("a preview wrote to archive/:\n%s", out)
	}

	was := updatedOf(t, mustRun(t, "show", gone, "--archived", "--json", "--no-body"))
	var rep struct {
		References struct {
			Members []app.MemberRef `json:"members"`
		} `json:"references"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "epic", "rm", box, "--force", "--yes", "--json")), &rep); err != nil {
		t.Fatal(err)
	}
	want := []app.MemberRef{{Task: live, Epic: box}, {Task: gone, Epic: box, InArchive: true}}
	if !slices.Equal(rep.References.Members, want) {
		t.Errorf("members = %+v, want %+v", rep.References.Members, want)
	}
	mustRun(t, "unarchive", gone)
	back := mustRun(t, "show", gone, "--json", "--no-body")
	if strings.Contains(back, box) {
		t.Errorf("the restored task still names the deleted epic:\n%s", back)
	}
	if now := updatedOf(t, back); now != was {
		t.Errorf("severing advanced updated: %s -> %s", was, now)
	}
}

func updatedOf(t *testing.T, row string) string {
	t.Helper()
	var r struct {
		Updated string `json:"updated"`
	}
	if err := json.Unmarshal([]byte(row), &r); err != nil {
		t.Fatalf("%v\n%s", err, row)
	}
	return r.Updated
}
