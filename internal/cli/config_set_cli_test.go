package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

func readBoardConfig(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(os.Getenv(app.EnvDir), "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestConfigSetBoardKey covers t-13mm's board half: the resolved board's
// config.toml gains exactly the one edit, the loader honors it, and the
// envelope reports {file, key, before, after, changed}.
func TestConfigSetBoardKey(t *testing.T) {
	initStore(t)
	before := readBoardConfig(t)

	out, code := run(t, "--json", "config", "set", "lanes.default", "ready")
	if code != 0 {
		t.Fatalf("config set exit = %d:\n%s", code, out)
	}
	var env struct {
		File    string   `json:"file"`
		Key     string   `json:"key"`
		Before  any      `json:"before"`
		After   any      `json:"after"`
		Changed []string `json:"changed"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse envelope: %v\n%s", err, out)
	}
	if env.Key != "lanes.default" || env.Before != "inbox" || env.After != "ready" || len(env.Changed) != 1 {
		t.Errorf("envelope = %+v, want inbox→ready changed", env)
	}

	after := readBoardConfig(t)
	if !strings.Contains(after, `default = "ready"`) {
		t.Errorf("config.toml must carry the new value:\n%s", after)
	}
	// Surgical: the template's comment mass survives — the docs differ by the
	// one value only.
	if strings.Count(before, "#") != strings.Count(after, "#") {
		t.Error("comments must survive a set")
	}

	id := addTask(t, "post-set task")
	o, _ := run(t, "--json", "show", id, "--no-body")
	if !strings.Contains(o, `"lane": "ready"`) {
		t.Errorf("the set default lane must take effect:\n%s", o)
	}

	out, code = run(t, "--json", "config", "set", "lanes.default", "ready")
	if code != 0 {
		t.Fatalf("no-op set exit = %d:\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Changed) != 0 {
		t.Errorf("a no-op set must report changed [], got %+v", env.Changed)
	}
}

// TestConfigSetRefusals: the writer is strict — unknown key exits 2 with the
// vocabulary, a value the reader would clamp exits 2 unwritten, a bad type
// exits 2.
func TestConfigSetRefusals(t *testing.T) {
	initStore(t)
	before := readBoardConfig(t)

	fe, _ := runErr(t, "config", "set", "lanes.defalt", "ready")
	if fe == nil || fe.Code != core.CodeValidation || len(fe.Candidates) == 0 {
		t.Errorf("unknown key must be exit 2 with candidates, got %+v", fe)
	}
	found := false
	for _, c := range fe.Candidates {
		if c == "lanes.default" {
			found = true
		}
	}
	if !found {
		t.Errorf("candidates must carry the vocabulary, got %v", fe.Candidates)
	}

	// priority.step 0 is out of range — the reader would clamp it with a
	// warning, so the writer refuses it outright.
	if fe, _ := runErr(t, "config", "set", "priority.step", "0"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("a clamp-bound value must be refused, got %+v", fe)
	}
	// Past the largest priority a write takes, both keys alike.
	for _, key := range []string{"priority.step", "priority.default"} {
		if fe, _ := runErr(t, "config", "set", key, "9223372036854775807"); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "must be <= 1000000000") {
			t.Errorf("%s past the range must be refused with the bound, got %+v", key, fe)
		}
	}
	if fe, _ := runErr(t, "config", "set", "lint.epic_required", "yes"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("a non-bool for a bool key must be exit 2, got %+v", fe)
	}
	if readBoardConfig(t) != before {
		t.Error("a refused set must write nothing")
	}
}

// TestConfigSetList: a comma-split list, and the user-entry vocabulary on a miss.
func TestConfigSetList(t *testing.T) {
	initStore(t)
	if out, code := run(t, "config", "set", "next.lanes", "backlog,ready"); code != 0 {
		t.Fatalf("list set exit = %d:\n%s", code, out)
	}
	if !strings.Contains(readBoardConfig(t), `lanes = ["backlog", "ready"]`) {
		t.Errorf("list value must render as a TOML array:\n%s", readBoardConfig(t))
	}
}

// TestConfigSetUserEntry: --user edits the picked [[board]] entry; --board
// resolves by substring with candidates on ambiguity; --board without --user
// is exit 2.
func TestConfigSetUserEntry(t *testing.T) {
	initStore(t)
	doc := "# my boards\n\n[[board]]\npath = \"~/proj/.furrow\"\nscopes = [\"~/proj\"]\n\n[[board]]\npath = \"~/work/.furrow\"\nscopes = [\"~/work\"]\n"
	userCfg := testutil.UserConfig(t, doc)

	out, code := run(t, "--json", "config", "set", "--user", "--board", "work", "autocommit", "true")
	if code != 0 {
		t.Fatalf("user set exit = %d:\n%s", code, out)
	}
	got, _ := os.ReadFile(userCfg)
	if !strings.Contains(string(got), "scopes = [\"~/work\"]\nautocommit = true\n") {
		t.Errorf("the work entry must gain the key:\n%s", got)
	}
	if strings.Contains(strings.SplitN(string(got), "[[board]]", 3)[1], "autocommit") {
		t.Errorf("the proj entry must be untouched:\n%s", got)
	}

	// Ambiguity: both paths contain ".furrow".
	fe, _ := runErr(t, "config", "set", "--user", "--board", ".furrow", "autocommit", "true")
	if fe == nil || fe.Code != core.CodeValidation || len(fe.Candidates) != 2 {
		t.Errorf("an ambiguous --board must be exit 2 with both candidates, got %+v", fe)
	}
	if fe, _ := runErr(t, "config", "set", "--user", "autocommit", "true"); fe == nil || len(fe.Candidates) != 2 {
		t.Errorf("a multi-entry file needs --board, got %+v", fe)
	}
	if fe, _ := runErr(t, "config", "set", "--board", "work", "autocommit", "true"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("--board without --user must be exit 2, got %+v", fe)
	}
	// User-entry vocabulary, not the board's: lanes.default is not an entry key.
	if fe, _ := runErr(t, "config", "set", "--user", "--board", "work", "lanes.default", "x"); fe == nil || len(fe.Candidates) == 0 {
		t.Errorf("an unknown user-entry key must carry ITS vocabulary, got %+v", fe)
	}
}

// An empty list member is refused: "ready,,in-progress" used to drop the
// empty and report "unchanged" when the rest already matched.
func TestConfigSetRefusesAnEmptyListMember(t *testing.T) {
	initStore(t)
	if fe, _ := runErr(t, "config", "set", "next.lanes", "ready,,in-progress"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("an empty list member must be exit 2, got %+v", fe)
	}
}

// A padded header is edited in place, as TOML the reader parses — exit 0,
// never "report this". (A key TOML cannot spell bare is the editor's own
// test, TestSetQuotesANonBareKeyAndFindsItAgain: no settable key has a
// free-form name a caller could make non-bare.)
func TestConfigSetEditsUnderAPaddedHeader(t *testing.T) {
	initStore(t)
	padded := strings.Replace(readBoardConfig(t), "[lanes]", "[ lanes ]", 1)
	if err := os.WriteFile(filepath.Join(os.Getenv(app.EnvDir), "config.toml"), []byte(padded), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, "config", "set", "lanes.default", "ready"); code != 0 {
		t.Fatalf("set under a padded header exit = %d:\n%s", code, out)
	}
	if cfg := readBoardConfig(t); strings.Count(cfg, "lanes ]") != 1 || strings.Contains(cfg, "\n[lanes]") {
		t.Errorf("the padded header must be edited in place, not duplicated:\n%s", cfg)
	}
	if o, code := run(t, "--json", "ls"); code != 0 {
		t.Errorf("the board must still read after those writes: %d\n%s", code, o)
	}
}

// TestConfigSetRevisitWatchLanes: the strict writer takes a parked lane and
// refuses what the reader would clamp away — a lane revisit already reads, and
// the done lane.
func TestConfigSetRevisitWatchLanes(t *testing.T) {
	initStore(t)
	if out, code := run(t, "config", "set", "revisit.watch_lanes", "waiting"); code != 0 {
		t.Fatalf("set exit = %d:\n%s", code, out)
	}
	if !strings.Contains(readBoardConfig(t), "\nwatch_lanes = [\"waiting\"]\n") {
		t.Errorf("the list must land in [revisit]:\n%s", readBoardConfig(t))
	}
	before := readBoardConfig(t)
	for _, lane := range []string{"done", "backlog", "nope"} {
		if fe, _ := runErr(t, "config", "set", "revisit.watch_lanes", lane); fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("watch_lanes = %q must be refused, got %+v", lane, fe)
		}
	}
	// The same guard from the other side: a lane cannot stop being terminal
	// while watch_lanes still names it.
	if fe, _ := runErr(t, "config", "set", "lanes.terminal", "done,icebox"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("un-parking a watched lane must be refused, got %+v", fe)
	}
	if readBoardConfig(t) != before {
		t.Error("a refused set must write nothing")
	}
}

// `config set` knows the lint codes: one that names no check used to be written
// at exit 0 and warned about by the next lint. The refusal is `lint --code`'s,
// candidates included, and a real code is written as before.
func TestConfigSetRefusesAnUnknownLintCode(t *testing.T) {
	initStore(t)
	before := readBoardConfig(t)
	want, _ := runErr(t, "lint", "--code", "nosuch")
	for _, kv := range [][2]string{
		{"lint.severity.nosuch", "error"},
		{"lint.ignore_codes", "nosuch"},
		{"lint.ignore_codes", "reconcile-gap,nosuch"},
	} {
		fe, _ := runErr(t, "config", "set", kv[0], kv[1])
		if fe == nil || fe.Code != core.CodeValidation || !reflect.DeepEqual(fe.Candidates, want.Candidates) || len(fe.Candidates) == 0 {
			t.Errorf("config set %s %s must be exit 2 with the lint codes as candidates, got %+v", kv[0], kv[1], fe)
			continue
		}
		if fe.Subject != "config" || !strings.HasPrefix(fe.Msg, kv[0]+": ") || !strings.HasSuffix(fe.Msg, want.Msg) {
			t.Errorf("config set %s %s: subject %q, message %q; want the key, then %q", kv[0], kv[1], fe.Subject, fe.Msg, want.Msg)
		}
	}
	if readBoardConfig(t) != before {
		t.Error("a refused set must write nothing")
	}
	mustRun(t, "config", "set", "lint.severity.due-overdue", "error")
	mustRun(t, "config", "set", "lint.ignore_codes", "reconcile-gap,epic-no-active")
	mustRun(t, "config", "set", "lint.ignore_codes", "") // and back to none
	if ps, _ := lintProblems(t); len(ps) != 0 {
		t.Errorf("lint after legal sets: %+v", ps)
	}
}
