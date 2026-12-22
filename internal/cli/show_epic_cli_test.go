package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// `show <epic-id>` renders the EPIC view — byte-for-byte the one `epic show`
// prints, since both go through the same renderer. That is the point of the
// routing: an id names its own entity kind, so a reader holding one never has
// to know which command to reach for.
func TestCLIShowEpicMatchesEpicShow(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an epic", "--goal", "curry is served", "-r", "o/r")
	task := addTask(t, "a member", "-e", epic)

	viaShow, code := run(t, "show", epic)
	if code != 0 {
		t.Fatalf("show <epic-id> exit = %d:\n%s", code, viaShow)
	}
	viaEpicShow, code := run(t, "epic", "show", epic)
	if code != 0 {
		t.Fatalf("epic show exit = %d:\n%s", code, viaEpicShow)
	}
	if viaShow != viaEpicShow {
		t.Errorf("show and epic show diverged:\n--- show ---\n%s\n--- epic show ---\n%s", viaShow, viaEpicShow)
	}
	if !strings.Contains(viaShow, task) {
		t.Errorf("the epic view should list its member %s:\n%s", task, viaShow)
	}

	// --json is the epic object (progress/tasks/goal), not a task view — and
	// the very bytes `epic show --json` prints, in every machine form.
	for _, args := range [][]string{{"--json"}, {"--ndjson"}, {"--json", "--no-body"}, {"--no-body"}} {
		a, _ := run(t, append([]string{"show", epic}, args...)...)
		b, _ := run(t, append([]string{"epic", "show", epic}, args...)...)
		if a != b || a == "" {
			t.Errorf("show %v and epic show %v diverged:\n--- show ---\n%s\n--- epic show ---\n%s", args, args, a, b)
		}
	}
	out, code := run(t, "--json", "show", epic)
	if code != 0 {
		t.Fatalf("show --json exit = %d:\n%s", code, out)
	}
	var box struct {
		ID       string `json:"id"`
		Goal     string `json:"goal"`
		Progress struct {
			Total int `json:"total"`
		} `json:"progress"`
		Tasks []map[string]any `json:"tasks"`
		Body  string           `json:"body"`
		Lane  string           `json:"lane"` // the epic's own, one of [epic.lanes]
	}
	if err := json.Unmarshal([]byte(out), &box); err != nil {
		t.Fatalf("parse show --json: %v\n%s", err, out)
	}
	if box.ID != epic || box.Goal != "curry is served" || box.Progress.Total != 1 || len(box.Tasks) != 1 {
		t.Errorf("not the epic view: %+v\n%s", box, out)
	}
	if box.Lane != "someday" {
		t.Errorf("lane = %q, want the lane new epics enter, not its member's", box.Lane)
	}

	// --no-body OMITS the key, exactly as it does for a task — an empty string
	// is indistinguishable from an epic whose body really is empty.
	out, _ = run(t, "--json", "show", epic, "--no-body")
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["body"]; ok {
		t.Errorf("--no-body must omit body on an epic entry:\n%s", out)
	}
	if _, ok := raw["progress"]; !ok {
		t.Errorf("--no-body dropped more than the body:\n%s", out)
	}
	// `epic show` keeps emitting the key, empty body or not: the FLAG decides
	// whether it exists, never the content.
	out, _ = run(t, "--json", "epic", "show", epic)
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["body"]; !ok {
		t.Errorf("epic show must keep body:\n%s", out)
	}
}

// A corrupt epic shard is a STORE failure, not "this id names nothing". Both
// errors are CodeValidation, so a per-ref "any error means not-a-epic" read
// would report an epic that is on disk as missing — while `epic show`, `note`,
// `edit` and `lint` all report the unreadable shard. `show` must agree with
// them.
func TestCLIShowSurfacesCorruptEpicShard(t *testing.T) {
	initStore(t)
	healthy := addEpic(t, "healthy epic", "-r", "o/r")
	sick := addEpic(t, "sick epic", "-r", "o/r")
	shard := filepath.Join(os.Getenv("FURROW_DIR"), "epics", sick+".json")
	if err := os.WriteFile(shard, []byte("<<<<<<< HEAD\n{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fe, _ := runErr(t, "show", healthy)
	if fe == nil || int(fe.Code) != 2 {
		t.Fatalf("a corrupt epic shard should surface as exit 2, got %v", fe)
	}
	if !strings.Contains(fe.Msg, "not valid JSON") {
		t.Errorf("the error should name the corruption, got %q", fe.Msg)
	}
	// The sibling commands' verdict, which `show` must not contradict.
	if peer, _ := runErr(t, "epic", "show", healthy); peer == nil || int(peer.Code) != int(fe.Code) {
		t.Errorf("show and epic show disagree about the same board: %v vs %v", fe, peer)
	}
}

// A shard git left conflict markers in stops every command, and the refusal
// named no file: `task shard is not valid JSON: …` under the subject "task",
// on a board of hundreds. It leads with the shard's path as lint spells it
// (store-relative, `archive/` in front for the archive's) and carries the id
// the shard is filed under as its subject — for a task, an archived task and
// an epic alike.
func TestCLICorruptShardNamesItsFile(t *testing.T) {
	const markers = "<<<<<<< HEAD\n{\"id\": \"x\"}\n=======\n{\"id\": \"x\"}\n>>>>>>> theirs\n"
	corrupt := func(t *testing.T, rel string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(os.Getenv("FURROW_DIR"), filepath.FromSlash(rel)), []byte(markers), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := func(t *testing.T, rel, id, what string, args ...string) {
		t.Helper()
		fe, _ := runErr(t, args...)
		lead := rel + ": " + what + " shard is not valid JSON: "
		if fe == nil || fe.Kind != core.KindValidation || fe.Code != core.CodeValidation || fe.Subject != id ||
			!strings.HasPrefix(fe.Msg, lead) || !strings.HasSuffix(fe.Msg, " — repair that file, or restore it from git") {
			t.Errorf("%q = %+v; want validation exit 2 about %s, the message opening %q and ending in the remedy", args, fe, id, lead)
		}
	}

	t.Run("task", func(t *testing.T) {
		initStore(t)
		sick, other := addTask(t, "sick"), addTask(t, "other")
		rel := "tasks/" + sick + ".json"
		corrupt(t, rel)
		for _, args := range [][]string{{"ls"}, {"show", other}, {"set", other, "--add-label", "z"}, {"lint"}} {
			want(t, rel, sick, "task", args...)
		}
	})
	t.Run("archived task", func(t *testing.T) {
		initStore(t)
		sick := addTask(t, "sick")
		mustRun(t, "done", sick)
		mustRun(t, "archive", sick, "--yes")
		corrupt(t, "archive/tasks/"+sick+".json")
		for _, args := range [][]string{{"ls", "--archived"}, {"unarchive", sick}} {
			want(t, "archive/tasks/"+sick+".json", sick, "task", args...)
		}
	})
	t.Run("epic", func(t *testing.T) {
		initStore(t)
		sick := addEpic(t, "sick epic")
		rel := "epics/" + sick + ".json"
		corrupt(t, rel)
		for _, args := range [][]string{{"epic", "ls"}, {"epic", "show", sick}} {
			want(t, rel, sick, "epic", args...)
		}
	})
}

// --backlinks is a TASK relation ([[id]] links carry the task prefix), so an
// epic has none — and asking for it reads the epic as it is, without the key.
func TestCLIShowEpicIgnoresBacklinks(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an epic", "-r", "o/r")

	plain := mustRun(t, "--json", "show", epic)
	if out := mustRun(t, "--json", "show", epic, "--backlinks"); out != plain || strings.Contains(out, "mentioned_by") {
		t.Errorf("--backlinks on an epic should change nothing:\n%s", out)
	}
}

func TestCLIShowEpicMisses(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an epic", "-r", "o/r")

	// An epic-shaped miss says EPIC — "task not found" would send the reader to
	// the wrong store — and it is `epic show`'s own answer, field for field:
	// kind epic-not-found, exit 2, the candidates, and nothing on stdout.
	fe, out := runErr(t, "--json", "show", "e-nope0")
	if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindEpicNotFound {
		t.Fatalf("unknown epic want epic-not-found exit 2, got %v", fe)
	}
	if !strings.Contains(fe.Msg, "epic") || out != "" {
		t.Errorf("message should name the entity and stdout stay empty: %q / %q", fe.Msg, out)
	}
	peer, _ := runErr(t, "--json", "epic", "show", "e-nope0")
	if peer == nil || !reflect.DeepEqual(fe, peer) {
		t.Errorf("show and epic show disagree on the same miss:\n show      %+v\n epic show %+v", fe, peer)
	}

	// A title two epics match is the resolver's epic-ambiguous, candidates
	// included, on both entrances.
	other := addEpic(t, "an epic too", "-r", "o/r")
	fe, _ = runErr(t, "show", "an epic")
	peer, _ = runErr(t, "epic", "show", "an epic")
	if fe == nil || fe.Kind != core.KindEpicAmbiguous || !reflect.DeepEqual(fe, peer) {
		t.Errorf("an ambiguous title want epic show's epic-ambiguous, got %+v vs %+v", fe, peer)
	}
	if fe != nil && (!slices.Contains(fe.Candidates, epic) || !slices.Contains(fe.Candidates, other)) {
		t.Errorf("candidates should name both epics, got %v", fe.Candidates)
	}

	// --archived reads the task archive only: epics are never archived. The epic
	// EXISTS on the board, so neither the kind nor the exit may claim otherwise:
	// this is bad usage (drop the flag), kind validation, exit 2 — a not-found
	// kind here would send a kind-branching consumer looking for an epic that is
	// right there on the board.
	fe, _ = runErr(t, "show", epic, "--archived")
	if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation {
		t.Fatalf("an epic id under --archived want kind validation exit 2, got %+v", fe)
	}
	if !strings.Contains(fe.Msg, "is an epic") || !strings.Contains(fe.Msg, "archive") {
		t.Errorf("the message should blame the flag, not the board: %q", fe.Msg)
	}
}

// `edit <epic-id>` hands back the epic's body file — the same bodies/<id>.md the
// task path returns, created on demand.
func TestCLIEditEpicBodyPath(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "an epic", "-r", "o/r")

	out, code := run(t, "edit", epic)
	if code != 0 {
		t.Fatalf("edit <epic-id> exit = %d:\n%s", code, out)
	}
	got := strings.TrimSpace(out)
	want := filepath.Join(os.Getenv("FURROW_DIR"), "bodies", epic+".md")
	if got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
	if _, err := os.Stat(got); err != nil {
		t.Errorf("the body file should exist: %v", err)
	}

	// An unknown epic keeps the epic resolver's exit 2 + candidates.
	fe, _ := runErr(t, "edit", "e-nope0")
	if fe == nil || int(fe.Code) != 2 || len(fe.Candidates) == 0 {
		t.Errorf("unknown epic want exit 2 with candidates, got %v", fe)
	}
}
