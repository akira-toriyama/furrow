package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// setBoardSchema hand-writes meta.json — the board declaring a layout other than
// the one this binary writes.
func setBoardSchema(t *testing.T, v string) string {
	t.Helper()
	meta := filepath.Join(os.Getenv(app.EnvDir), "meta.json")
	if err := os.WriteFile(meta, []byte("{\n  \"schema_version\": "+v+"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return meta
}

// End-to-end version gate: `furrow ls` against a board whose meta.json declares
// a future layout exits 3 (internal — the fix is a newer binary, not new args).
func TestLsRefusesNewerBoard(t *testing.T) {
	initStore(t)
	setBoardSchema(t, "99")

	fe, _ := runErr(t, "ls")
	if fe == nil || fe.Code != core.CodeInternal {
		t.Fatalf("ls on a v99 board: err = %v, want exit %d", fe, core.CodeInternal)
	}
	if fe.Kind != core.KindSchemaTooNew {
		t.Errorf("kind = %q, want schema-too-new (agents branch on the kind)", fe.Kind)
	}

	// Mutations are gated the same way (Load happens before any write).
	if fe, _ := runErr(t, "add", "nope"); fe == nil || fe.Code != core.CodeInternal {
		t.Errorf("add on a v99 board: err = %v, want exit %d", fe, core.CodeInternal)
	}
}

// The 2026-07-13 contract, end to end: no write raises a board one layout
// BEHIND this binary — it refuses with exit 2 (the board is stale; an explicit
// command fixes it), not exit 3 (the binary is stale). The two are
// distinguishable by exit code alone, and both carry the two versions. Since
// v13 a read refuses the same way (the whole surface:
// TestEveryCommandRefusesOrAnswersOnAnOutdatedBoard), and `board` answers.
func TestAnOutdatedBoardRefusesWritesAndReads(t *testing.T) {
	initStore(t)
	if _, code := run(t, "add", "before the bump", "--lane", "ready"); code != 0 {
		t.Fatalf("seed add: exit %d", code)
	}
	meta := setBoardSchema(t, "13")
	before, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}

	if out, code := run(t, "board"); code != 0 {
		t.Errorf("board on an outdated board: exit = %d, want 0 — it reports, never fails\n%s", code, out)
	}
	for _, args := range [][]string{{"ls"}, {"next"}, {"lint"}, {"add", "after the bump"}} {
		fe, _ := runErr(t, args...)
		if fe == nil {
			t.Fatalf("%v on an outdated board must refuse — a write used to silently migrate it", args)
		}
		if fe.Kind != core.KindSchemaUpgradeRequired || fe.Code != core.CodeValidation {
			t.Errorf("%v: err = {kind:%q exit:%d}, want {schema-upgrade-required 2}", args, fe.Kind, fe.Code)
		}
		d, ok := fe.Details.(map[string]any)
		if !ok || d["board_schema"] != 13 || d["binary_schema"] != core.SchemaVersion {
			t.Errorf("%v: details = %#v, want board_schema=13 binary_schema=%d", args, fe.Details, core.SchemaVersion)
		}
	}

	after, err := os.ReadFile(meta)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("meta.json = %q, want it untouched (%q) — no write may raise a board's layout", after, before)
	}
}

// `furrow board --json` is CI's pre-flight: it must answer even on a board no
// other command can open, so the fleet gets a one-line diagnosis instead of N
// mysterious "task not found"s.
func TestBoardJSONDiagnosesAnyBoard(t *testing.T) {
	initStore(t)
	for _, tt := range []struct {
		meta      string
		wantState string
		wantVer   float64
	}{
		{"99", "too-new", 99},
		{"3", "outdated", 3},
	} {
		setBoardSchema(t, tt.meta)
		out, code := run(t, "board", "--json")
		if code != 0 {
			t.Fatalf("board --json on a v%s board: exit = %d, want 0 (it is the last thing that still works)", tt.meta, code)
		}
		var b map[string]any
		if err := json.Unmarshal([]byte(out), &b); err != nil {
			t.Fatal(err)
		}
		if b["schema_state"] != tt.wantState || b["schema_version"] != tt.wantVer || b["writable"] != false {
			t.Errorf("board = %v, want schema_state=%s schema_version=%v writable=false", b, tt.wantState, tt.wantVer)
		}
	}
}

// `furrow upgrade` is the only raiser, and it previews first (the `archive`
// guard) — a flag day is never one keystroke away.
func TestUpgradeCLIPreviewsThenApplies(t *testing.T) {
	initStore(t)
	meta := setBoardSchema(t, "13")

	out, code := run(t, "upgrade")
	if code != 0 {
		t.Fatalf("upgrade preview: exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "FLAG DAY") || !strings.Contains(out, "--yes") {
		t.Errorf("the preview must state the flag day and how to apply it:\n%s", out)
	}
	if b, _ := os.ReadFile(meta); !strings.Contains(string(b), "\"schema_version\": 13") {
		t.Errorf("the preview wrote to the board: %s", b)
	}

	out, code = run(t, "upgrade", "--yes", "--json")
	if code != 0 {
		t.Fatalf("upgrade --yes: exit %d\n%s", code, out)
	}
	var rep map[string]any
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if rep["pending"] != false || rep["applied"] != true || rep["from_schema"] != float64(13) || rep["to_schema"] != float64(core.SchemaVersion) {
		t.Errorf("report = %v, want applied:true, nothing pending, from_schema 13 to the current layout", rep)
	}
	if _, code := run(t, "add", "now allowed"); code != 0 {
		t.Errorf("after the upgrade, writes must work: exit %d", code)
	}

	// Idempotent — safe to run any time.
	out, code = run(t, "upgrade", "--json")
	if code != 0 {
		t.Fatalf("upgrade on a current board: exit %d", code)
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if rep["pending"] != false || rep["applied"] != false {
		t.Errorf("a current board = %v, want pending:false applied:false", rep)
	}
}

// setStandalone marks the active board standalone by hand-writing its
// config.toml — the same one-line edit the docs tell a single-machine operator
// to make. Clamp-don't-reject fills every other key with its default.
func setStandalone(t *testing.T) {
	t.Helper()
	cfg := filepath.Join(os.Getenv(app.EnvDir), "config.toml")
	if err := os.WriteFile(cfg, []byte("mode = \"standalone\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// On a standalone board `furrow upgrade` drops the shared-board flag-day
// checklist and the `furrow sync` publish line: a single-machine board has no
// pinned CI to coordinate and no remote to publish to, so that guidance only
// misdirects. The gate itself is unchanged — the wording is all that differs.
func TestStandaloneUpgradeDropsFlagDay(t *testing.T) {
	initStore(t)
	setStandalone(t)
	setBoardSchema(t, "13")

	out, code := run(t, "upgrade")
	if code != 0 {
		t.Fatalf("standalone upgrade preview: exit %d\n%s", code, out)
	}
	if strings.Contains(out, "FLAG DAY") || strings.Contains(out, "sync-task-lane.yml") {
		t.Errorf("a standalone board has no flag day / CI pins to coordinate:\n%s", out)
	}
	if !strings.Contains(out, "standalone board") || !strings.Contains(out, "--yes") {
		t.Errorf("standalone preview must say it is standalone and how to apply:\n%s", out)
	}

	out, code = run(t, "upgrade", "--yes")
	if code != 0 {
		t.Fatalf("standalone upgrade --yes: exit %d\n%s", code, out)
	}
	if strings.Contains(out, "furrow sync") {
		t.Errorf("a standalone board has nothing to publish:\n%s", out)
	}
	if !strings.Contains(out, "upgraded") {
		t.Errorf("completion must confirm the upgrade:\n%s", out)
	}
}

// The write-block error (schema-upgrade-required) is now CI-agnostic: it no
// longer carries the sync-task-lane.yml / flag-day narrative that misled a
// standalone operator (who has no CI to coordinate). It simply points at `furrow
// upgrade`, which is where the board-type guidance — shared flag day vs
// standalone — now lives (see TestStandaloneUpgradeDropsFlagDay). This holds
// regardless of board type; only `furrow upgrade`'s own output differs.
func TestSchemaBlockIsCIAgnostic(t *testing.T) {
	initStore(t)
	setBoardSchema(t, "13")

	fe, _ := runErr(t, "add", "nope")
	if fe == nil || fe.Kind != core.KindSchemaUpgradeRequired {
		t.Fatalf("want schema-upgrade-required, got %+v", fe)
	}
	if !strings.Contains(fe.Msg, "furrow upgrade") {
		t.Errorf("the block must point at the fix (`furrow upgrade`): %q", fe.Msg)
	}
	if strings.Contains(fe.Msg, "sync-task-lane.yml") || strings.Contains(fe.Msg, "flag day") {
		t.Errorf("the block must not carry CI / flag-day prose (it misled standalone boards): %q", fe.Msg)
	}
}

// `furrow upgrade` starts from core.UpgradeFloor: a board below it gets its own
// kind, because the remedy is neither of the two the gate already has — not
// "run `furrow upgrade`" (that is the command refusing) and not "update furrow"
// (this one is new enough). It is an OLDER furrow, run first, and the message
// names which. The preview refuses too, and the board is not touched.
func TestUpgradeCLIRefusesABoardBelowTheFloor(t *testing.T) {
	initStore(t)
	mustRun(t, "add", "a task")
	setBoardSchema(t, "12")
	before := boardBytes(t, os.Getenv(app.EnvDir))

	for _, args := range [][]string{{"upgrade"}, {"upgrade", "--yes"}, {"upgrade", "--yes", "--json"}} {
		fe, out := runErr(t, args...)
		if fe == nil {
			t.Fatalf("%v on a v12 board succeeded:\n%s", args, out)
		}
		if fe.Kind != core.KindSchemaTooOld || exitOf(fe) != 2 {
			t.Errorf("%v: kind %q exit %d, want schema-too-old exit 2", args, fe.Kind, exitOf(fe))
		}
		if !strings.Contains(fe.Msg, "only from v13") || !strings.Contains(fe.Msg, "furrow v11 release") {
			t.Errorf("%v: message = %q, want the floor (v13) and the furrow that reaches it (v11)", args, fe.Msg)
		}
		if out != "" {
			t.Errorf("%v: a refused upgrade printed to stdout: %q", args, out)
		}
	}
	if after := boardBytes(t, os.Getenv(app.EnvDir)); after != before {
		t.Errorf("a refused upgrade wrote to the board:\n%s\n--- want ---\n%s", after, before)
	}
	// A read of such a board gives the same answer as the upgrade it would
	// otherwise be told to run, and `board` still reports it.
	if fe, _ := runErr(t, "ls", "--json"); fe == nil || fe.Kind != core.KindSchemaTooOld || !strings.Contains(fe.Msg, "furrow v11 release") {
		t.Errorf("ls on a board below the floor = %+v, want schema-too-old naming the furrow that reaches the floor", fe)
	}
	if _, code := run(t, "board"); code != 0 {
		t.Errorf("board on a board below the floor: exit %d, want 0", code)
	}
}

// `board` and `doctor` say what every refused command says, word for word. Their
// own sentence told a board below the floor to run the `furrow upgrade` that
// refuses it, and called a board whose archive/ alone was behind unreadable
// while `ls` and `add` answered (t-mh2d).
func TestBoardAndDoctorSayWhatTheRefusalSays(t *testing.T) {
	for name, c := range map[string]struct {
		version  string
		archive  bool
		refused  []string
		writable bool
	}{
		"behind":              {"13", false, []string{"ls"}, false},
		"below the floor":     {"12", false, []string{"ls"}, false},
		"newer":               {"99", false, []string{"ls"}, false},
		"the archive, behind": {"13", true, []string{"ls", "--archived"}, true},
		"the archive, below":  {"12", true, []string{"ls", "--archived"}, true},
		"the archive, newer":  {"99", true, []string{"ls", "--archived"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			initStore(t)
			mustRun(t, "archive", addTask(t, "aged", "--lane", "done"), "--yes")
			if c.archive {
				meta := filepath.Join(os.Getenv(app.EnvDir), "archive", "meta.json")
				if err := os.WriteFile(meta, []byte("{\n  \"schema_version\": "+c.version+"\n}\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				setBoardSchema(t, c.version)
			}

			refusal, _ := runErr(t, c.refused...)
			if refusal == nil {
				t.Fatalf("precondition: %v is refused", c.refused)
			}
			if out := mustRun(t, "board"); !strings.Contains(out, refusal.Msg) || strings.Contains(out, "the board itself is writable") != c.writable {
				t.Errorf("board must say %q, and that the board itself is writable: %t\n%s", refusal.Msg, c.writable, out)
			}
			if _, out := runErr(t, "doctor"); !strings.Contains(out, refusal.Msg) || strings.Contains(out, "the board itself reads and writes") != c.writable {
				t.Errorf("doctor must say %q, and that the board itself reads and writes: %t\n%s", refusal.Msg, c.writable, out)
			}
			var b struct {
				Writable bool `json:"writable"`
			}
			if err := json.Unmarshal([]byte(mustRun(t, "board", "--json")), &b); err != nil {
				t.Fatal(err)
			}
			if _, code := run(t, "add", "a write"); b.Writable != c.writable || (code == 0) != c.writable {
				t.Errorf("writable = %t and `add` exits %d, want writable %t and the write to agree", b.Writable, code, c.writable)
			}
		})
	}
}
