package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// v13Board points FURROW_DIR at a copy of the board a v13 furrow wrote
// (internal/app/testdata/board-v13), and returns the store directory.
func v13Board(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), app.DirName)
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "app", "testdata", "board-v13"))); err != nil {
		t.Fatal(err)
	}
	t.Setenv(app.EnvDir, dir)
	return dir
}

// boardBytes is every file of the store, for "nothing was written". The stdin
// a refused command kept is the checkout's own, not the board's.
func boardBytes(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.Contains(p, string(filepath.Separator)+".git"+string(filepath.Separator)) {
			return err
		}
		if kept, _ := filepath.Match(filepath.Join(dir, ".local", "stdin-*"), p); kept || p == filepath.Join(dir, ".local", ".gitignore") {
			return nil
		}
		data, err := os.ReadFile(p)
		b.WriteString(p + "\n" + string(data) + "\n")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// A furrow reads and writes only a board on its own layout. On a board one
// layout behind, every command that would open a shard refuses with
// schema-upgrade-required — reads as well as writes, since this binary carries
// no reader for a layout it does not write. Every top-level command is either
// refused here or named as one that answers, so a new command fails this until
// it is classified.
func TestEveryCommandRefusesOrAnswersOnAnOutdatedBoard(t *testing.T) {
	dir := v13Board(t)
	file := filepath.Join(t.TempDir(), "file.md")
	if err := os.WriteFile(file, []byte("## Backlog\n### imported\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const task, other, epic = "t-frzn1", "t-frzn2", "e-frzn1"
	// claim and release ask for a name before they open the board; with one
	// set, the board's layout is what refuses them.
	t.Setenv(app.EnvAs, "thread-7")

	answers := map[string]string{
		"board":    "reports the state; the last command that works when board and binary disagree",
		"boards":   "lists the configured boards; opens none",
		"doctor":   "reports schema-outdated; opens no shard",
		"upgrade":  "the conversion itself (Store.ForUpgrade)",
		"sync":     "pulls and pushes; that is how another machine's upgrade arrives (its own test below)",
		"init":     "creates a store; there is no board to be behind",
		"config":   "edits config.toml; never opens the store",
		"schema":   "prints this binary's schemas",
		"version":  "prints this binary's version",
		"vocab":    "prints this binary's vocabularies",
		"commands": "the README generator",
	}
	refused := map[string][]struct {
		stdin string
		args  []string
	}{
		"add":       {{"", []string{"add", "x"}}, {"a\n", []string{"add", "--stdin"}}, {`{"title":"a"}` + "\n", []string{"add", "--batch", "-"}}},
		"ls":        {{"", []string{"ls"}}, {"", []string{"ls", "--json"}}, {"", []string{"ls", "--tree"}}},
		"show":      {{"", []string{"show", task}}, {"", []string{"show", epic}}},
		"next":      {{"", []string{"next"}}},
		"brief":     {{"", []string{"brief"}}, {"", []string{"brief", "--json"}}},
		"revisit":   {{"", []string{"revisit"}}, {"", []string{"revisit", "--epics"}}},
		"search":    {{"", []string{"search", "frozen"}}},
		"stats":     {{"", []string{"stats"}}},
		"lint":      {{"", []string{"lint"}}},
		"claim":     {{"", []string{"claim", task}}},
		"release":   {{"", []string{"release", task}}},
		"edit":      {{"", []string{"edit", task, "--body-file", file}}},
		"note":      {{"", []string{"note", task, "hello"}}},
		"reconcile": {{"", []string{"reconcile", task}}},
		"attach":    {{"", []string{"attach", task, file}}},
		"done":      {{"", []string{"done", task}}},
		"move":      {{"", []string{"move", task, "ready"}}},
		"set":       {{"", []string{"set", task, "--lane", "ready"}}},
		"check":     {{"", []string{"check", task, "1"}}},
		"apply":     {{"SetLane-task: https://github.com/o/r/blob/main/.furrow/bodies/" + task + ".md done\n", []string{"apply", "--on", "merge", "--source", "o/r#1"}}},
		"archive":   {{"", []string{"archive"}}},
		"unarchive": {{"", []string{"unarchive", task}}},
		"rm":        {{"", []string{"rm", task}}},
		"tidy":      {{"", []string{"tidy"}}, {"", []string{"tidy", "--unknown-keys"}}},
		"epic": {
			{"", []string{"epic", "ls"}}, {"", []string{"epic", "show", epic}}, {"", []string{"epic", "search", "frozen"}},
			{"", []string{"epic", "add", "epic"}},
			{"", []string{"epic", "set", epic, "--title", "x"}}, {"", []string{"epic", "move", epic, "active"}},
			{"", []string{"epic", "move", epic, "someday"}}, {"", []string{"epic", "done", epic}},
			{"", []string{"epic", "move", epic, "someday"}}, {"", []string{"epic", "rm", epic}},
		},
	}
	for _, c := range newRootCmd().Commands() {
		name := c.Name()
		_, a := answers[name]
		_, r := refused[name]
		if a == r && name != "help" && name != "completion" {
			t.Errorf("%s is not classified for an outdated board (or is classified twice): list it as refused, with an invocation, or as one that answers, with the reason", name)
		}
	}

	before := boardBytes(t, dir)
	for name, calls := range refused {
		for _, c := range calls {
			fe, stdout, _ := execCLI(t, c.stdin, c.args...)
			if fe == nil || fe.Kind != core.KindSchemaUpgradeRequired || exitOf(fe) != 2 {
				t.Errorf("%s: %v on a v13 board = %+v, want schema-upgrade-required exit 2 (stdout %q)", name, c.args, fe, stdout)
				continue
			}
			if !strings.Contains(fe.Msg, "furrow upgrade") {
				t.Errorf("%v: the refusal must name the command that fixes it: %q", c.args, fe.Msg)
			}
			d, ok := fe.Details.(map[string]any)
			if !ok || d["board_schema"] != 13 || d["binary_schema"] != core.SchemaVersion {
				t.Errorf("%v: details = %#v, want board_schema=13 binary_schema=%d", c.args, fe.Details, core.SchemaVersion)
			}
			if stdout != "" {
				t.Errorf("%v: a refused command printed to stdout: %q", c.args, stdout)
			}
		}
	}
	if after := boardBytes(t, dir); after != before {
		t.Error("a refused command changed the board")
	}

	// The three that say what is wrong, and what to run.
	out := mustRun(t, "board")
	if !strings.Contains(out, "OUTDATED") || !strings.Contains(out, "furrow upgrade") {
		t.Errorf("board must name the state and the fix:\n%s", out)
	}
	var b map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "board", "--json")), &b); err != nil {
		t.Fatal(err)
	}
	if b["schema_state"] != "outdated" || b["writable"] != false || b["schema_version"] != float64(13) {
		t.Errorf("board --json = %v, want schema_state=outdated writable=false schema_version=13", b)
	}
	if fe, dout := runErr(t, "doctor"); fe == nil || fe.Kind != "doctor-unhealthy" || !strings.Contains(dout, "schema-outdated") || !strings.Contains(dout, "furrow upgrade") {
		t.Errorf("doctor on a v13 board = %+v, want doctor-unhealthy naming schema-outdated and the fix:\n%s", fe, dout)
	}
	if out := mustRun(t, "upgrade"); !strings.Contains(out, "v13 -> v14") {
		t.Errorf("the upgrade preview must still read the board:\n%s", out)
	}
	if after := boardBytes(t, dir); after != before {
		t.Error("board, doctor or the upgrade preview changed the board")
	}

	// One command later every read answers.
	mustRun(t, "upgrade", "--yes")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "ls", "--all", "--all-repos", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("ls after the upgrade printed no rows")
	}
	for _, row := range rows {
		if lane, _ := row["lane"].(string); lane == "" {
			t.Errorf("row %v has no lane after the upgrade", row["id"])
		}
	}
	if fe, _ := runErr(t, "lint"); fe != nil && fe.Msg != "lint found errors" {
		t.Errorf("lint after the upgrade = %+v, want it to read the board (its findings are the fixture's)", fe)
	}
}

// `furrow sync` on a board behind this binary still moves git: a machine
// whose checkout is stale gets the upgrade another machine pushed by syncing,
// with no shard read on the way. Its summary lines, which do read the board,
// say why they are missing.
func TestSyncOnAnOutdatedBoardStillPullsTheUpgrade(t *testing.T) {
	git := gittest.GitOrSkip(t)
	gitT := func(dir string, args ...string) { gittest.RunGit(t, git, dir, args...) }
	origin := t.TempDir()
	gitT(origin, "init", "-q", "--bare", "-b", "main")
	clone := func(name string) string {
		c := filepath.Join(t.TempDir(), name)
		gitT(filepath.Dir(c), "clone", "-q", origin, c)
		gitT(c, "config", "user.name", "t")
		gitT(c, "config", "user.email", "t@e")
		return c
	}
	first := clone("first")
	if err := os.CopyFS(filepath.Join(first, app.DirName), os.DirFS(filepath.Join("..", "app", "testdata", "board-v13"))); err != nil {
		t.Fatal(err)
	}
	gitT(first, "add", "-A")
	gitT(first, "commit", "-q", "-m", "a v13 board")
	gitT(first, "push", "-q", "-u", "origin", "main")
	second := clone("second")

	// The first machine upgrades and publishes.
	t.Setenv(app.EnvDir, filepath.Join(first, app.DirName))
	mustRun(t, "upgrade", "--yes")
	mustRun(t, "sync")

	// The second is still on v13: its reads refuse, its sync answers.
	t.Setenv(app.EnvDir, filepath.Join(second, app.DirName))
	if fe, _ := runErr(t, "ls"); fe == nil || fe.Kind != core.KindSchemaUpgradeRequired {
		t.Fatalf("ls on the stale checkout = %+v, want schema-upgrade-required", fe)
	}
	stdout, stderr := mustSplit(t, "sync")
	if !strings.Contains(stdout, "pulled=true") {
		t.Errorf("sync on the stale checkout must pull:\n%s\n%s", stdout, stderr)
	}
	if strings.Contains(stderr, "READ-ONLY") {
		t.Errorf("no note may promise that reads answer: %q", stderr)
	}
	mustRun(t, "ls")
}

// A board whose meta.json cannot be read fails the read with the meta error
// itself (exit 3): there is no version to compare, so no layout refusal fronts
// it (t-rns9).
func TestUnreadableMetaFailsTheReadWithItsOwnError(t *testing.T) {
	initStore(t)
	addTask(t, "written while readable")
	if err := os.WriteFile(filepath.Join(os.Getenv(app.EnvDir), "meta.json"), []byte("{ not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fe, _, _ := execCLI(t, "", "ls")
	if fe == nil || fe.Code != core.CodeInternal {
		t.Fatalf("ls on a garbled meta.json must fail with exit 3, got %+v", fe)
	}
	if !strings.Contains(fe.Msg, "meta.json is unreadable") {
		t.Errorf("the read's own error must be what the reader sees: %q", fe.Msg)
	}
}

// v11 spells the field one way. The old spellings are not aliases: each is
// refused where it is typed, with the vocabulary that would have worked.
func TestTheOldStatusSpellingsAreRefused(t *testing.T) {
	initStore(t)
	id := addTask(t, "target", "--lane", "ready")

	for _, args := range [][]string{
		{"ls", "-s", "ready"}, {"ls", "--status", "ready"},
		{"add", "x", "-s", "ready"}, {"add", "x", "--status", "ready"},
		{"set", id, "-s", "backlog"}, {"set", id, "--status", "backlog"},
		{"search", "x", "--status", "ready"}, {"stats", "--status", "ready"},
	} {
		fe, stdout := runErr(t, args...)
		if fe == nil || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "unknown") {
			t.Errorf("%v = %+v, want an unknown-flag validation error", args, fe)
		}
		if stdout != "" {
			t.Errorf("%v printed to stdout: %q", args, stdout)
		}
	}

	fe, _ := runErr(t, "ls", "-q", "status:ready")
	if fe == nil || fe.Kind != "query-unknown-field" {
		t.Fatalf("ls -q status:ready = %+v, want query-unknown-field", fe)
	}
	if c, _ := json.Marshal(fe.Candidates); !strings.Contains(string(c), `"lane"`) || strings.Contains(string(c), `"status"`) {
		t.Errorf("candidates = %s, want `lane` and no `status`", c)
	}

	fe, _ = runErrIn(t, `{"title":"a","status":"ready"}`+"\n", "add", "--batch", "-")
	if fe == nil || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "unknown field(s) status") {
		t.Fatalf("add --batch with `status` = %+v, want the unknown-field refusal", fe)
	}

	// The one spelling, everywhere it is typed or printed.
	var rows []map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "ls", "--lane", "ready", "-q", "lane:ready", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["lane"] != "ready" {
		t.Fatalf("ls --lane ready -q lane:ready --json = %v, want the one ready row with `lane`", rows)
	}
	if _, old := rows[0]["status"]; old {
		t.Error("a row still carries `status`")
	}
	var added struct {
		Added []map[string]any `json:"added"`
	}
	out, code := runIn(t, `{"title":"b","lane":"backlog"}`+"\n", "add", "--batch", "-", "--json")
	if code != 0 {
		t.Fatalf("add --batch with `lane`: exit %d\n%s", code, out)
	}
	if !strings.Contains(out, `"lane": "backlog"`) && !strings.Contains(out, `"lane":"backlog"`) {
		_ = json.Unmarshal([]byte(out), &added)
		t.Errorf("add --batch --json = %s, want the task in lane backlog", out)
	}
	if out := mustRun(t, "ls"); !strings.Contains(out, "LANE") || strings.Contains(out, "STATUS") {
		t.Errorf("the table header must say LANE:\n%s", out)
	}
}

// A task's pointer at the epic whose day its due follows is `follows`, with no
// alias for the name it had until v13 (`anchor`): the flags, the query
// words and the batch field are unknown under the old name, and the answers
// name the new one. The epic's own `anchor` (the day) is untouched.
func TestTheOldTaskAnchorSpellingsAreRefused(t *testing.T) {
	initStore(t)
	box := addEpicWithAnchor(t, "会場", "2026-11-21")
	id := addTask(t, "follower", "-e", box, "--due", "2026-11-07", "--follows", box)

	for _, args := range [][]string{
		{"set", id, "--anchor", box}, {"set", id, "--clear-anchor"},
		{"add", "x", "-e", box, "--due", "2026-11-07", "--anchor", box},
	} {
		fe, stdout := runErr(t, args...)
		if fe == nil || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "unknown flag") {
			t.Errorf("%v = %+v, want an unknown-flag validation error", args, fe)
		}
		if stdout != "" {
			t.Errorf("%v printed to stdout: %q", args, stdout)
		}
	}
	for _, q := range []string{"anchor:" + box, "has:anchor", "no:anchor"} {
		fe, _ := runErr(t, "ls", "-q", q)
		if fe == nil || fe.Kind != "query-unknown-field" {
			t.Errorf("ls -q %s = %+v, want query-unknown-field", q, fe)
			continue
		}
		if c, _ := json.Marshal(fe.Candidates); !strings.Contains(string(c), `"follows"`) || strings.Contains(string(c), `"anchor"`) {
			t.Errorf("ls -q %s: candidates = %s, want `follows` and no `anchor`", q, c)
		}
	}
	fe, _ := runErrIn(t, `{"title":"a","due":"2026-11-07","anchor":"`+box+`"}`+"\n", "add", "--batch", "-", "-e", box)
	if fe == nil || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "unknown field(s) anchor") || !strings.Contains(fe.Msg, "follows") {
		t.Fatalf("add --batch with `anchor` = %+v, want the unknown-field refusal that lists `follows`", fe)
	}

	// The one spelling, where it is printed: the shard, the row, the detail.
	var rows []map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "ls", "-q", "follows:"+box, "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["follows"] != box {
		t.Fatalf("ls -q follows:%s --json = %v, want the follower with `follows`", box, rows)
	}
	if _, old := rows[0]["anchor"]; old {
		t.Error("a task row still carries `anchor`")
	}
	if show := mustRun(t, "show", id, "--no-body"); !strings.Contains(show, "follows:  "+box) || strings.Contains(show, "anchor:") {
		t.Errorf("show prints the pointer as `follows:`:\n%s", show)
	}
	// The epic keeps its word: the day is the epic's `anchor`, set by --anchor.
	if show := mustRun(t, "epic", "show", box, "--no-body"); !strings.Contains(show, "anchor:   2026-11-21") {
		t.Errorf("epic show lost the epic's anchor:\n%s", show)
	}
}

// The upgrade preview is the one count of a board behind this binary, and
// `upgrade --help` says so: per store, tasks_rewritten is every task shard, and
// on a board a v13 furrow wrote epics_rewritten is every epic shard. Eight
// readers of eight derived the count from the preview; the help now states it.
func TestUpgradePreviewCountsWhatAnOutdatedBoardHolds(t *testing.T) {
	dir := v13Board(t)
	// An archive store on the same layout, holding one of the six tasks.
	arc := filepath.Join(dir, "archive")
	for _, sub := range []string{"tasks", "bodies"} {
		if err := os.MkdirAll(filepath.Join(arc, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, mv := range [][2]string{
		{filepath.Join("tasks", "t-frzn4.json"), filepath.Join("archive", "tasks", "t-frzn4.json")},
		{filepath.Join("bodies", "t-frzn4.md"), filepath.Join("archive", "bodies", "t-frzn4.md")},
	} {
		if err := os.Rename(filepath.Join(dir, mv[0]), filepath.Join(dir, mv[1])); err != nil {
			t.Fatal(err)
		}
	}
	meta, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(arc, "meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	shards := func(parts ...string) int {
		t.Helper()
		got, err := filepath.Glob(filepath.Join(append(append([]string{dir}, parts...), "*.json")...))
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}

	if _, code := run(t, "ls", "--all"); code != 2 {
		t.Fatalf("precondition: ls on the outdated board exit = %d, want the refusal (2)", code)
	}
	var rep struct {
		Pending bool `json:"pending"`
		Stores  []struct {
			Path  string `json:"path"`
			Tasks int    `json:"tasks_rewritten"`
			Epics int    `json:"epics_rewritten"`
		} `json:"stores"`
	}
	out := mustRun(t, "--json", "upgrade")
	if err := json.Unmarshal([]byte(out), &rep); err != nil || !rep.Pending || len(rep.Stores) != 2 {
		t.Fatalf("upgrade preview: want the board and its archive store, pending (%v):\n%s", err, out)
	}
	hot, archived := rep.Stores[0], rep.Stores[1]
	if hot.Path != dir || hot.Tasks != shards("tasks") || hot.Tasks != 5 || hot.Epics != shards("epics") || hot.Epics != 5 {
		t.Errorf("board store = %+v, want its 5 task shards and 5 epics", hot)
	}
	if archived.Path != arc || archived.Tasks != shards("archive", "tasks") || archived.Tasks != 1 || archived.Epics != 0 {
		t.Errorf("archive store = %+v, want its 1 task shard and no epic", archived)
	}

	help := flatHelp(t, "upgrade")
	for _, want := range []string{
		"the preview is also the one count of what such a board holds",
		"in a store below this layout every task shard is rewritten",
		"tasks_rewritten and epics_rewritten are that store's tasks and epics",
		"The board and its archive store are counted apart",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("furrow upgrade --help lacks %q", want)
		}
	}
}
