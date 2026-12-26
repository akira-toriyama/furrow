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

// What furrow says on a board that a hand edit, a bad merge or a lost file has
// broken (t-mh2d): the answer names the file at fault, and the command it asks
// for works.

// onBoard is a path inside the board under test.
func onBoard(p ...string) string {
	return filepath.Join(append([]string{os.Getenv(app.EnvDir)}, p...)...)
}

// rewriteShard edits a shard as a hand would, key by key, and writes it to dst
// (its own path when dst is "").
func rewriteShard(t *testing.T, path, dst string, fn func(shard map[string]any)) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	fn(m)
	if b, err = json.MarshalIndent(m, "", "  "); err != nil {
		t.Fatal(err)
	}
	if dst == "" {
		dst = path
	}
	putFile(t, dst, string(b)+"\n")
}

func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func moveFile(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// archivedTask adds a done task and archives it.
func archivedTask(t *testing.T, args ...string) string {
	t.Helper()
	id := addTask(t, append(args, "--lane", "done")...)
	mustRun(t, "archive", id, "--yes")
	return id
}

// An epic shard that lacks a list reads as one that has it empty, as a task
// shard does: the schema of every epic read promises an array and an object.
func TestEpicShardWithoutItsListsReadsThemEmpty(t *testing.T) {
	initStore(t)
	e := addEpic(t, "E")
	rewriteShard(t, onBoard("epics", e+".json"), "", func(m map[string]any) {
		delete(m, "labels")
		delete(m, "deps")
		delete(m, "meta")
	})
	for _, args := range [][]string{{"epic", "ls", "--ndjson"}, {"epic", "show", e, "--json"}} {
		var row map[string]json.RawMessage
		if err := json.Unmarshal([]byte(mustRun(t, args...)), &row); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{"labels": "[]", "deps": "[]", "meta": "{}"} {
			if got := string(row[key]); got != want {
				t.Errorf("%v: %s = %s, want %s", args, key, got, want)
			}
		}
	}
}

// A meta.json that is gone, or that declares no version, gets the answer of one
// that does not parse, from every command and for either store. It used to send
// the operator to an older furrow, whose `upgrade` refused the board as well.
func TestLostMetaIsRestoredFromGitNotUpgraded(t *testing.T) {
	for _, store := range []string{"", "archive"} {
		for name, text := range map[string]string{"gone": "", "without a version": "{}\n", "garbled": "{"} {
			t.Run(name+" "+store, func(t *testing.T) {
				initStore(t)
				addTask(t, "live")
				archivedTask(t, "retired")
				meta := onBoard(store, "meta.json")
				if text == "" {
					if err := os.Remove(meta); err != nil {
						t.Fatal(err)
					}
				} else {
					putFile(t, meta, text)
				}
				prefix := "meta.json is "
				if store != "" {
					prefix = "archive store: meta.json is "
				}
				reads := [][]string{{"lint"}, {"upgrade"}, {"upgrade", "--yes"}, {"ls", "--archived"}}
				if store == "" {
					reads = [][]string{{"lint"}, {"upgrade"}, {"upgrade", "--yes"}, {"ls"}, {"add", "x"}}
				}
				for _, args := range reads {
					fe, _ := runErr(t, args...)
					if fe == nil || fe.Kind != core.KindInternal || !strings.HasPrefix(fe.Msg, prefix) || !strings.HasSuffix(fe.Msg, "restore it from git") {
						t.Errorf("%v = %+v, want kind internal: %q … restore it from git", args, fe, prefix)
					}
				}
				var board struct {
					State    string `json:"schema_state"`
					Writable bool   `json:"writable"`
				}
				if err := json.Unmarshal([]byte(mustRun(t, "board", "--json")), &board); err != nil {
					t.Fatal(err)
				}
				if board.State != app.SchemaUnreadable || board.Writable != (store != "") {
					t.Errorf("board = %+v, want %s, writable only while the board's own meta.json stands", board, app.SchemaUnreadable)
				}
				out, _ := run(t, "doctor", "--json")
				if !strings.Contains(out, `"board-unreadable"`) || !strings.Contains(out, "restore it from git") || strings.Contains(out, "furrow upgrade") {
					t.Errorf("doctor should ask for meta.json back from git, and for no upgrade:\n%s", out)
				}
			})
		}
	}
}

// A board whose only record is an epic is a board too: with its meta.json gone
// it is asked back from git, as a board of tasks is. The store counted task
// shards alone to tell a lost meta.json from a store nothing was written to,
// so this board read as new, every command answered, and the next write
// declared this binary's layout over the one the epic was written in.
func TestLostMetaOfABoardOfEpicsAloneIsRestoredFromGit(t *testing.T) {
	initStore(t)
	mustRun(t, "epic", "add", "the only record")
	if tasks, _ := os.ReadDir(onBoard("tasks")); len(tasks) != 0 {
		t.Fatalf("the board must hold no task shard, has %d", len(tasks))
	}
	meta := onBoard("meta.json")
	if err := os.Remove(meta); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"epic", "ls"}, {"ls"}, {"lint"}, {"add", "x", "--unfiled"}, {"epic", "add", "y"}, {"upgrade", "--yes"}} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Kind != core.KindInternal || !strings.HasPrefix(fe.Msg, "meta.json is ") || !strings.HasSuffix(fe.Msg, "restore it from git") {
			t.Errorf("%v = %+v, want kind internal: meta.json is … restore it from git", args, fe)
		}
		if _, err := os.Stat(meta); !os.IsNotExist(err) {
			t.Fatalf("%v wrote a meta.json over a board whose layout is unknown", args)
		}
	}
	var board struct {
		State    string `json:"schema_state"`
		Writable bool   `json:"writable"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "board", "--json")), &board); err != nil {
		t.Fatal(err)
	}
	if board.State != app.SchemaUnreadable || board.Writable {
		t.Errorf("board = %+v, want %s and not writable", board, app.SchemaUnreadable)
	}
	out, _ := run(t, "doctor", "--json")
	if !strings.Contains(out, `"board-unreadable"`) || !strings.Contains(out, "restore it from git") || strings.Contains(out, "furrow upgrade") {
		t.Errorf("doctor should ask for meta.json back from git, and for no upgrade:\n%s", out)
	}
}

// While archive/ alone is below the upgrade floor, the furrow release that the
// plain refusal names refuses the board: `.furrow/` is on a layout it does not
// know. The remedy is that release on archive/ by itself.
func TestArchiveAloneBelowTheFloorIsRaisedByItself(t *testing.T) {
	initStore(t)
	addTask(t, "live")
	archivedTask(t, "retired")
	putFile(t, onBoard("archive", "meta.json"), "{\"schema_version\": 12}\n")
	for _, args := range [][]string{{"upgrade"}, {"upgrade", "--yes"}, {"lint"}, {"ls", "--archived"}} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Kind != core.KindSchemaTooOld || !strings.HasPrefix(fe.Msg, "archive store: ") || !strings.Contains(fe.Msg, "FURROW_DIR="+core.ShellQuote(onBoard("archive"))+" furrow upgrade --yes` with a furrow v11 release") {
			t.Errorf("%v = %+v, want the v11 upgrade of archive/ alone", args, fe)
		}
	}
	// With the board at the floor too, that release knows both layouts.
	setBoardSchema(t, "13")
	if fe, _ := runErr(t, "upgrade"); fe == nil || fe.Kind != core.KindSchemaTooOld || strings.Contains(fe.Msg, "FURROW_DIR") {
		t.Errorf("upgrade of a board at the floor over an older archive/ = %+v, want the plain remedy", fe)
	}
}

// `epic set` tells what became of each flag v12 removed.
func TestEpicSetNamesWhatReplacedPinned(t *testing.T) {
	initStore(t)
	e := addEpic(t, "E")
	for _, flag := range []string{"--pinned", "--pinned=false"} {
		if fe, _ := runErr(t, "epic", "set", e, flag); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "it was removed: ") || !strings.Contains(fe.Msg, "`furrow epic move <epic> active`") {
			t.Errorf("epic set %s = %+v, want what replaced it", flag, fe)
		}
	}
}

// A batch that names archived ids hands back commands that can be pasted.
func TestBatchMissNamesTheArchivedIDsInItsCommands(t *testing.T) {
	initStore(t)
	live, one, two := addTask(t, "live"), archivedTask(t, "one"), archivedTask(t, "two")
	for _, args := range [][]string{{"move", live, one, two, "ready"}, {"done", live, one, two}, {"rm", one, two}} {
		fe, _ := runErr(t, args...)
		want := "`furrow unarchive " + one + " " + two + "`, or read with `furrow show " + one + " " + two + " --archived`"
		if fe == nil || fe.Kind != core.KindNotFound || !strings.Contains(fe.Msg, want) {
			t.Errorf("%v = %+v, want %s", args, fe, want)
		}
	}
}

// While archive/ cannot be read, a miss on an archived id still says that it is
// archived, and says what stops the read. "names no task" was a false answer.
func TestMissSaysArchivedWhileArchiveCannotBeRead(t *testing.T) {
	for name, brk := range map[string]func(id string){
		"older layout": func(string) { putFile(t, onBoard("archive", "meta.json"), "{\"schema_version\": 13}\n") },
		"broken shard": func(id string) { putFile(t, onBoard("archive", "tasks", id+".json"), "{") },
	} {
		initStore(t)
		live, gone := addTask(t, "live"), archivedTask(t, "gone")
		e := addEpic(t, "E")
		brk(gone)
		why, _ := runErr(t, "ls", "--archived")
		if why == nil {
			t.Fatalf("%s: ls --archived passed", name)
		}
		for _, args := range [][]string{{"show", gone}, {"move", gone, "ready"}, {"done", live, gone}, {"set", gone, "--title", "x"}, {"epic", "show", gone}, {"epic", "set", gone, "--title", "x"}, {"epic", "move", e, gone, "active"}} {
			fe, _ := runErr(t, args...)
			if fe == nil || !strings.Contains(fe.Msg, "archived") || !strings.Contains(fe.Msg, why.Msg) {
				t.Errorf("%s: %v = %+v, want it to say archived, and %q", name, args, fe, why.Msg)
			}
		}
		if fe, _ := runErr(t, "show", "t-nope0"); fe == nil || strings.Contains(fe.Msg, "archive") {
			t.Errorf("%s: show of an id nobody holds = %+v, want a plain miss", name, fe)
		}
		if fe, _ := runErr(t, "ls", "-q", "blocks:"+gone); fe == nil || !strings.Contains(fe.Msg, "the archive holds "+gone) {
			t.Errorf("%s: -q blocks:<archived> = %+v, want it to say the archive holds it", name, fe)
		}
	}
}

// `rm` counts the deps of archived tasks as `epic rm` counts archived members:
// refused, or severed in archive/, so that an `unarchive` brings back no dep on
// a deleted task.
func TestRmCountsTheDepsOfArchivedTasks(t *testing.T) {
	initStore(t)
	dep := addTask(t, "dep")
	waiter := archivedTask(t, "waiter", "--dep", dep)
	for _, args := range [][]string{{"rm", dep}, {"rm", dep, "--yes"}} {
		fe, _ := runErr(t, args...)
		if fe == nil {
			t.Fatalf("%v passed, though an archived task waits on it", args)
		}
		details, _ := json.Marshal(fe.Details)
		if fe.Kind != core.KindReferenced || !strings.Contains(fe.Msg, "1 archived dep edge(s) from "+waiter) || !strings.Contains(string(details), `{"from":"`+waiter+`","to":"`+dep+`","in_archive":true}`) {
			t.Errorf("%v = %+v (%s), want referenced, naming the archived task", args, fe, details)
		}
	}
	if out := mustRun(t, "rm", dep, "--force", "--yes"); !strings.Contains(out, waiter+" -> "+dep+"  (archived)") {
		t.Errorf("rm --force should list the edge it severed in archive/:\n%s", out)
	}
	mustRun(t, "unarchive", waiter)
	if out, code := run(t, "lint"); code != 0 {
		t.Errorf("lint after the unarchive exits %d:\n%s", code, out)
	}
}

// lintRows is lint's findings of one code, as `<id> <message>`.
func lintRows(t *testing.T, code string) []string {
	t.Helper()
	out, _ := run(t, "lint", "--code", code, "--json")
	var ps []core.Problem
	if err := json.Unmarshal([]byte(out), &ps); err != nil {
		t.Fatalf("lint --json: %v\n%s", err, out)
	}
	var rows []string
	for _, p := range ps {
		if p.Severity != core.SevError {
			t.Errorf("%s is %s, want error", code, p.Severity)
		}
		rows = append(rows, p.ID+" "+p.Msg)
	}
	return rows
}

// lint names, by file, an epic shard whose name is no epic's id, as it names
// a task's (shard-misnamed). The next epic write files a shard under its id;
// what it refuses is an id held twice or none, each with its own finding. Two
// shards that hold each other's id are no finding: each is read under its
// id, and the next write puts both right.
func TestLintNamesAnEpicShardThatIsNoEpicsID(t *testing.T) {
	for name, c := range map[string]struct {
		brk     func(a, b string)
		want    func(a, b string) []string // the files' stems, in order
		refused bool                       // does `epic add` refuse the board
	}{
		"sound": {func(a, b string) {}, func(a, b string) []string { return nil }, false},
		"copy": {
			func(a, _ string) {
				rewriteShard(t, onBoard("epics", a+".json"), onBoard("epics", "e-99999.json"), func(map[string]any) {})
			},
			func(a, b string) []string { return []string{"e-99999"} }, true,
		},
		"renamed": {
			func(a, _ string) { moveFile(t, onBoard("epics", a+".json"), onBoard("epics", "e-99999.json")) },
			func(a, b string) []string { return []string{"e-99999"} }, false,
		},
		"no id": {
			func(a, _ string) {
				rewriteShard(t, onBoard("epics", a+".json"), "", func(m map[string]any) { delete(m, "id") })
			},
			func(a, b string) []string { return []string{a} }, true,
		},
		"swapped": {
			func(a, b string) {
				moveFile(t, onBoard("epics", a+".json"), onBoard("x"))
				moveFile(t, onBoard("epics", b+".json"), onBoard("epics", a+".json"))
				moveFile(t, onBoard("x"), onBoard("epics", b+".json"))
			},
			func(a, b string) []string { return nil }, false,
		},
	} {
		initStore(t)
		a, b := addEpic(t, "A"), addEpic(t, "B")
		c.brk(a, b)
		want := c.want(a, b)
		rows := lintRows(t, "shard-misnamed")
		if len(rows) != len(want) {
			t.Fatalf("%s: shard-misnamed = %q, want %q", name, rows, want)
		}
		for i, stem := range want {
			if rows[i] != stem+" epic shard epics/"+stem+".json's filename does not match the id it carries" {
				t.Errorf("%s: finding %q, want the file of %s", name, rows[i], stem)
			}
		}
		if fe, _ := runErr(t, "epic", "add", "another"); (fe != nil) != c.refused {
			t.Errorf("%s: `epic add` answers %+v, want refused %t", name, fe, c.refused)
		}
		if c.refused {
			continue
		}
		if rows := lintRows(t, "shard-misnamed"); len(rows) != 0 {
			t.Errorf("%s: shard-misnamed after an epic write = %q", name, rows)
		}
		for _, id := range []string{a, b} {
			if out, _ := run(t, "epic", "show", id, "--json"); !strings.Contains(out, `"id": "`+id+`"`) {
				t.Errorf("%s: epic show %s after the write:\n%s", name, id, out)
			}
			if _, err := os.Stat(onBoard("epics", id+".json")); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}

	initStore(t)
	putFile(t, onBoard("archive", "meta.json"), "{\"schema_version\": 14}\n")
	e := addEpic(t, "filed in archive/")
	if err := os.MkdirAll(onBoard("archive", "epics"), 0o755); err != nil {
		t.Fatal(err)
	}
	moveFile(t, onBoard("epics", e+".json"), onBoard("archive", "epics", "e-99999.json"))
	if rows := lintRows(t, "shard-misnamed"); len(rows) != 1 || rows[0] != "e-99999 epic shard archive/epics/e-99999.json's filename does not match the id it carries" {
		t.Errorf("archive/: shard-misnamed = %q, want the file under archive/", rows)
	}
}

// An epic shard of archive/ that does not parse is named by its place there: its
// path in its own store is that of a file on the board.
func TestABrokenEpicShardInArchiveIsNamedThere(t *testing.T) {
	initStore(t)
	archivedTask(t, "retired")
	putFile(t, onBoard("archive", "epics", "e-99999.json"), "{")
	for _, args := range [][]string{{"lint"}, {"tidy", "--unknown-keys"}} {
		if fe, _ := runErr(t, args...); fe == nil || !strings.HasPrefix(fe.Msg, "archive/epics/e-99999.json: ") {
			t.Errorf("%v = %+v, want archive/epics/e-99999.json named", args, fe)
		}
	}
}

// The two id rules of the board hold in archive/, whose moves and saves refuse
// the same shards. tasks/.json, the file of a task with no id, is not even
// misnamed, so nothing named it.
func TestLintChecksTheIDsInArchive(t *testing.T) {
	initStore(t)
	one, two := archivedTask(t, "one"), archivedTask(t, "two")
	if rows := append(lintRows(t, "empty-id"), lintRows(t, "id-pattern")...); len(rows) != 0 {
		t.Fatalf("a sound archive/ raises %q", rows)
	}
	rewriteShard(t, onBoard("archive", "tasks", one+".json"), onBoard("archive", "tasks", ".json"), func(m map[string]any) { delete(m, "id") })
	rewriteShard(t, onBoard("archive", "tasks", two+".json"), "", func(m map[string]any) { m["id"] = "../x" })
	if rows := lintRows(t, "empty-id"); len(rows) != 1 || !strings.Contains(rows[0], "archive/") || !strings.Contains(rows[0], "tasks/.json") {
		t.Errorf("empty-id = %q, want one that names archive/ and tasks/.json", rows)
	}
	if rows := lintRows(t, "id-pattern"); len(rows) != 1 || !strings.Contains(rows[0], "archive/") || !strings.Contains(rows[0], `"../x"`) {
		t.Errorf("id-pattern = %q, want one that names archive/ and the id", rows)
	}
}

// A preview refuses what its --yes refuses, in the same words, and writes
// nothing: every previewing command over the boards on which a write is refused
// for a reason its own arguments do not show.
func TestAPreviewRefusesWhatYesRefuses(t *testing.T) {
	initStore(t)
	epic, day := addEpic(t, "epic"), addEpic(t, "day", "--anchor", "2027-01-10")
	retired := archivedTask(t, "retired", "-e", epic)
	done := addTask(t, "done", "--lane", "done")
	live := addTask(t, "live")
	waits := addTask(t, "waits", "--dep", live, "--dep", done)
	other := addTask(t, "finished", "--lane", "done")
	// The sweep passes over a task closed in the second it runs.
	rewriteShard(t, onBoard("tasks", other+".json"), "", func(m map[string]any) { m["closed"] = "2020-01-01T00:00:00Z" })
	follower := addTask(t, "follower", "--due", "2027-01-05", "--follows", day)
	archivedTask(t, "waited", "--dep", follower)
	for _, p := range [][]string{{"tasks", waits}, {"archive", "tasks", retired}} {
		rewriteShard(t, onBoard(p...)+".json", "", func(m map[string]any) { m["zzz"] = 1 })
	}
	sound := onBoard()

	boardWrites := map[string][]string{
		"rm":                {"rm", live, "--force"},
		"tidy --done-deps":  {"tidy", "--done-deps"},
		"set -q":            {"set", "-q", "lane:inbox", "--value", "3"},
		"move -q":           {"move", "-q", "lane:inbox", "ready"},
		"done -q":           {"done", "-q", "lane:inbox"},
		"epic set --anchor": {"epic", "set", day, "--anchor", "2027-02-01"},
	}
	archiveWrites := map[string][]string{
		"rm of an archived dep": {"rm", follower, "--force"},
		"epic rm":               {"epic", "rm", epic, "--force"},
		"archive <id>":          {"archive", other},
		"archive sweep":         {"archive", "--older-than", "0"},
		"tidy --unknown-keys":   {"tidy", "--unknown-keys"},
	}
	dup := func(p ...string) func() {
		return func() {
			dir := append(slices.Clone(p[:len(p)-1]), "t-c0py1.json")
			rewriteShard(t, onBoard(p...)+".json", onBoard(dir...), func(map[string]any) {})
		}
	}
	noID := func(p ...string) func() {
		return func() {
			rewriteShard(t, onBoard(p...)+".json", "", func(m map[string]any) { delete(m, "id") })
		}
	}
	for name, c := range map[string]struct {
		brk func()
		on  []map[string][]string
	}{
		"two shards of one id":            {dup("tasks", waits), []map[string][]string{boardWrites, archiveWrites}},
		"a shard with no id":              {noID("tasks", waits), []map[string][]string{boardWrites, archiveWrites}},
		"two shards of one id in archive": {dup("archive", "tasks", retired), []map[string][]string{archiveWrites}},
		"a shard with no id in archive":   {noID("archive", "tasks", retired), []map[string][]string{archiveWrites}},
		"archive/ on an older layout": {func() { putFile(t, onBoard("archive", "meta.json"), "{\"schema_version\": 13}\n") },
			[]map[string][]string{archiveWrites}},
		"another task under the id in archive/": {func() {
			rewriteShard(t, onBoard("archive", "tasks", retired+".json"), onBoard("archive", "tasks", other+".json"), func(m map[string]any) {
				m["id"], m["created"] = other, "2020-01-01T00:00:00Z"
			})
		}, []map[string][]string{{"archive <id>": archiveWrites["archive <id>"], "archive sweep": archiveWrites["archive sweep"]}}},
		"an epic shard under another name": {func() {
			rewriteShard(t, onBoard("epics", day+".json"), onBoard("epics", "e-99999.json"), func(map[string]any) {})
		}, []map[string][]string{{"epic set --anchor": boardWrites["epic set --anchor"], "epic rm": archiveWrites["epic rm"]}}},
	} {
		dir := filepath.Join(t.TempDir(), app.DirName)
		if err := os.CopyFS(dir, os.DirFS(sound)); err != nil {
			t.Fatal(err)
		}
		t.Setenv(app.EnvDir, dir)
		c.brk()
		before := boardBytes(t, dir)
		for _, cmds := range c.on {
			for cmd, args := range cmds {
				preview, out := runErr(t, args...)
				applied, _ := runErr(t, append(slices.Clone(args), "--yes")...)
				if applied == nil {
					t.Fatalf("%s, %s: --yes passed, so this board refuses nothing", name, cmd)
				}
				if preview == nil || preview.Kind != applied.Kind || preview.Msg != applied.Msg {
					t.Errorf("%s, %s: the preview answers %+v\n%s\nand --yes %+v", name, cmd, preview, out, applied)
				}
				if after := boardBytes(t, dir); after != before {
					t.Fatalf("%s, %s: a refused command wrote to the board", name, cmd)
				}
			}
		}
	}
}
