package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
)

// t-3acv: `show` printed `deps: t-xvh65` and `epic: e-k3m9` — ids alone, with
// no lane and no title — so the one read that gives a WHOLE task was the only
// place a dep's state could not be seen, and six drill runs plus an independent
// refutation agent each retyped a second read to get it. The reverse edge
// prints in the same row shape, which is the point: one edge is drawn one way
// from either end.
func TestCLIShowResolvesDepsAndEpicToLaneAndTitle(t *testing.T) {
	initStore(t)
	box := addEpic(t, "demo epic")
	upstream := addTask(t, "upstream A", "-r", "o/r", "--lane", "icebox")
	settled := addTask(t, "settled B", "-r", "o/r")
	subject := addTask(t, "downstream C", "-r", "o/r", "-e", box)

	if out, code := run(t, "set", subject, "--add-dep", upstream, "--add-dep", settled); code != 0 {
		t.Fatalf("dep exit %d:\n%s", code, out)
	}
	if out, code := run(t, "set", settled, "--lane", "done"); code != 0 {
		t.Fatalf("set done exit %d:\n%s", code, out)
	}

	human, code := run(t, "show", subject)
	if code != 0 {
		t.Fatalf("show exit %d:\n%s", code, human)
	}
	for _, want := range []string{
		// The tally is the checklist's (t-c7kw): the derived N/M a reader would
		// otherwise count by eye, and here it IS the question — all deps done
		// means the task can move.
		"deps:     1/2 done\n",
		"  " + upstream + "  [icebox]  upstream A\n",
		"  " + settled + "  [done]  settled B\n",
		"epic:     " + box + "  demo epic\n",
	} {
		if !strings.Contains(human, want) {
			t.Errorf("show must print %q:\n%s", want, human)
		}
	}

	// The reverse edge prints in the same row shape, from the other end: the
	// subject under the dep's `blocks:`.
	other, code := run(t, "show", upstream)
	if code != 0 {
		t.Fatalf("show exit %d:\n%s", code, other)
	}
	if want := "blocks:   1\n  " + subject + "  [inbox]  downstream C  ← unblocks on this close\n"; !strings.Contains(other, want) {
		t.Errorf("show <dep> must print the task waiting on it as %q:\n%s", want, other)
	}
}

// A task with no deps prints no deps block at all, and an unfiled task no epic
// line — the gates are unchanged, so the addition costs a bare task nothing.
func TestCLIShowOmitsDepsAndEpicWhenThereAreNone(t *testing.T) {
	initStore(t)
	bare := addTask(t, "bare", "-r", "o/r")

	human, code := run(t, "show", bare)
	if code != 0 {
		t.Fatalf("show exit %d:\n%s", code, human)
	}
	if strings.Contains(human, "deps:") {
		t.Errorf("a task with no deps must print no deps line:\n%s", human)
	}
	if strings.Contains(human, "epic:") {
		t.Errorf("an unfiled task must print no epic line:\n%s", human)
	}
}

// A CLOSED epic is annotated and an open one is not — dueDetail's rule, spending
// the width on the abnormal state. An open epic is what every filed task is
// supposed to have, so saying so on every read would be noise.
func TestCLIShowAnnotatesOnlyAClosedEpic(t *testing.T) {
	initStore(t)
	box := addEpic(t, "retired epic")
	filed := addTask(t, "member", "-r", "o/r", "-e", box)

	human, _ := run(t, "show", filed)
	if !strings.Contains(human, "epic:     "+box+"  retired epic\n") {
		t.Errorf("an open epic carries no state annotation:\n%s", human)
	}

	if out, code := run(t, "epic", "done", box); code != 0 {
		t.Fatalf("epic done exit %d:\n%s", code, out)
	}
	human, _ = run(t, "show", filed)
	if !strings.Contains(human, "epic:     "+box+"  retired epic  (closed)\n") {
		t.Errorf("a closed epic must say so — an open member of one is a defect lint owns:\n%s", human)
	}
}

// `show --json` gained the two keys `ls --json` has always carried, computed by
// the same app helper. The inverse of t-pqme: there the machine readers were
// already served and only the human rows moved; here `show --json` named a
// task's deps as bare ids and nothing else, so "can this move?" had no answer on
// the JSON side of the one read that gives a whole task.
func TestCLIShowJSONCarriesTheDerivedFactsLsAlreadyHad(t *testing.T) {
	initStore(t)
	upstream := addTask(t, "upstream", "-r", "o/r", "--lane", "icebox")
	subject := addTask(t, "downstream", "-r", "o/r", "--lane", "ready", "--dep", upstream)

	type facts struct {
		ID         string   `json:"id"`
		Actionable bool     `json:"actionable"`
		BlockedBy  []string `json:"blocked_by"`
	}
	// Every --json shape of `show` carries them: with a body, without one, and
	// with backlinks. A shape that dropped them would be the divergence this
	// change exists to close.
	for _, args := range [][]string{
		{"--json", "show", subject},
		{"--json", "show", subject, "--no-body"},
		{"--json", "show", subject, "--backlinks"},
		{"--json", "show", subject, "--no-body", "--backlinks"},
	} {
		out, code := run(t, args...)
		if code != 0 {
			t.Fatalf("%v exit %d:\n%s", args, code, out)
		}
		var got facts
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("parse %v: %v\n%s", args, err, out)
		}
		if got.Actionable {
			t.Errorf("%v: a task waiting on an icebox dep is not actionable:\n%s", args, out)
		}
		if len(got.BlockedBy) != 1 || got.BlockedBy[0] != upstream {
			t.Errorf("%v: blocked_by must name the undone dep, got %v:\n%s", args, got.BlockedBy, out)
		}
	}

	// And it must AGREE with `ls --json` on the same task — one helper, so the
	// two reads cannot drift.
	lsOut, _ := run(t, "--json", "ls", "-q", "id:"+subject)
	var rows []facts
	if err := json.Unmarshal([]byte(lsOut), &rows); err != nil {
		t.Fatalf("parse ls --json: %v\n%s", err, lsOut)
	}
	if len(rows) != 1 || rows[0].Actionable || len(rows[0].BlockedBy) != 1 {
		t.Fatalf("ls --json disagrees with show --json:\n%s", lsOut)
	}

	// A task with no deps carries blocked_by [] — never null, the house rule
	// every other view's derived-facts slice already follows.
	clean := addTask(t, "clean", "-r", "o/r", "--lane", "ready")
	out, _ := run(t, "--json", "show", clean, "--no-body")
	if !strings.Contains(out, `"blocked_by": []`) {
		t.Errorf("blocked_by must be [] not null:\n%s", out)
	}
	if !strings.Contains(out, `"actionable": true`) {
		t.Errorf("a ready task with no deps is actionable:\n%s", out)
	}
}

// A dep the hot store cannot resolve prints as `[?]`: the edge is
// reported rather than dropped, and lint's dep-missing is what calls it a
// defect. `--add-dep` refuses to CREATE one, `archive` refuses to strand one and
// `unarchive` refuses to restore a dependent without it (t-kw28), so the
// reachable way in is a hand-edited shard once the target retired alone.
func TestCLIShowReportsADanglingDepRatherThanDroppingIt(t *testing.T) {
	initStore(t)
	subject := addTask(t, "downstream", "-r", "o/r")
	real := addTask(t, "upstream", "-r", "o/r")
	if out, code := run(t, "set", real, "--lane", "done"); code != 0 {
		t.Fatalf("set done exit %d:\n%s", code, out)
	}
	if out, code := run(t, "archive", real, "--yes"); code != 0 {
		t.Fatalf("archive exit %d:\n%s", code, out)
	}
	addDanglingDep(t, subject, real)

	human, code := run(t, "show", subject)
	if code != 0 {
		t.Fatalf("show exit %d:\n%s", code, human)
	}
	if !strings.Contains(human, "  "+real+"  [?]  \n") {
		t.Errorf("a dep naming nothing in the hot store prints as [?]:\n%s", human)
	}
}

// An archived task's dep that is still on the board is named from there, and is
// done when it is done there. Answered from the archive alone it was `[?]` and
// in blocked_by for ever, and a reader of the JSON took a finished task for a
// stuck one (t-ayjw). Every archived read says the same: show, ls, its tree and
// -q is:blocked.
func TestCLIShowArchivedAgreesWithLsArchived(t *testing.T) {
	initStore(t)
	hotDep := addTask(t, "still hot", "-r", "o/r")
	retired := addTask(t, "retired", "-r", "o/r")
	if out, code := run(t, "set", retired, "--add-dep", hotDep); code != 0 {
		t.Fatalf("dep exit %d:\n%s", code, out)
	}
	if out, code := run(t, "set", retired, "--lane", "done"); code != 0 {
		t.Fatalf("set done exit %d:\n%s", code, out)
	}
	if out, code := run(t, "archive", retired, "--yes"); code != 0 {
		t.Fatalf("archive exit %d:\n%s", code, out)
	}
	// While the dep is open, it is what the task still waits on.
	if got := mustRun(t, "ls", "--archived", "-q", "is:blocked", "--json"); !strings.Contains(got, retired) {
		t.Errorf("a dep open on the board blocks the archived task:\n%s", got)
	}
	if got := mustRun(t, "show", retired, "--archived"); !strings.Contains(got, "deps:     0/1 done\n  "+hotDep+"  [inbox]  still hot\n") {
		t.Errorf("the open dep is named with its lane on the board:\n%s", got)
	}

	if out, code := run(t, "set", hotDep, "--lane", "done"); code != 0 {
		t.Fatalf("set dep done exit %d:\n%s", code, out)
	}
	if got := mustRun(t, "ls", "--archived", "-q", "is:blocked", "--json"); strings.Contains(got, retired) {
		t.Errorf("a dep done on the board blocks nothing:\n%s", got)
	}
	type facts struct {
		ID         string   `json:"id"`
		Actionable bool     `json:"actionable"`
		BlockedBy  []string `json:"blocked_by"`
	}
	lsOut, code := run(t, "--json", "ls", "--archived")
	if code != 0 {
		t.Fatalf("ls --archived exit %d:\n%s", code, lsOut)
	}
	var rows []facts
	if err := json.Unmarshal([]byte(lsOut), &rows); err != nil {
		t.Fatalf("parse ls --archived: %v\n%s", err, lsOut)
	}
	var want *facts
	for i := range rows {
		if rows[i].ID == retired {
			want = &rows[i]
		}
	}
	if want == nil {
		t.Fatalf("the archived task must appear in ls --archived:\n%s", lsOut)
	}

	showOut, code := run(t, "--json", "show", retired, "--archived", "--no-body")
	if code != 0 {
		t.Fatalf("show --archived exit %d:\n%s", code, showOut)
	}
	var got facts
	if err := json.Unmarshal([]byte(showOut), &got); err != nil {
		t.Fatalf("parse show --archived: %v\n%s", err, showOut)
	}
	if got.Actionable != want.Actionable || !slices.Equal(got.BlockedBy, want.BlockedBy) {
		t.Errorf("show --archived and ls --archived disagree about %s: show %+v vs ls %+v", retired, got, *want)
	}

	var tree []struct {
		Tasks []facts `json:"tasks"`
	}
	treeOut := mustRun(t, "ls", "--archived", "--tree", "--json")
	if err := json.Unmarshal([]byte(treeOut), &tree); err != nil {
		t.Fatalf("parse ls --archived --tree: %v\n%s", err, treeOut)
	}
	if len(tree) != 1 || len(tree[0].Tasks) != 1 || !slices.Equal(tree[0].Tasks[0].BlockedBy, want.BlockedBy) {
		t.Errorf("the tree's row and the flat one disagree about %s: %+v vs %+v", retired, tree, *want)
	}
	if len(got.BlockedBy) != 0 {
		t.Errorf("blocked_by = %v, want [] once the dep is done on the board", got.BlockedBy)
	}

	// And the human block's tally is the same answer, not a second one.
	human, _ := run(t, "show", retired, "--archived")
	if !strings.Contains(human, "deps:     1/1 done\n  "+hotDep+"  [done]  still hot\n") {
		t.Errorf("the dep is named and counted as the board has it:\n%s", human)
	}
	// A live id is still NOT findable through --archived.
	if _, code := run(t, "show", hotDep, "--archived"); code == 0 {
		t.Errorf("--archived must not hand back a live task")
	}

	// `[?]` is left for an id that neither store holds.
	// `rm --force` would sever the edge, so the shard goes by hand.
	if err := os.Remove(filepath.Join(os.Getenv(app.EnvDir), "tasks", hotDep+".json")); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, "show", retired, "--archived"); !strings.Contains(got, "deps:     0/1 done\n  "+hotDep+"  [?]") {
		t.Errorf("a dep no store holds reads [?]:\n%s", got)
	}
}

// `brief --json`'s next[] rows embed show's taskView. Widening THAT type to
// carry show's derived facts silently added actionable/blocked_by to brief —
// built without the facts, so every pick read `false` and `null` although a
// next pick is actionable by construction and the house rule is [] never null.
// `show` owns showTaskView; taskView stays the shared two-field shape.
func TestCLIBriefNextRowsDidNotInheritShowsDerivedFacts(t *testing.T) {
	initStore(t)
	box := addEpic(t, "focus epic")
	if out, code := run(t, "epic", "move", box, "active"); code != 0 {
		t.Fatalf("epic move exit %d:\n%s", code, out)
	}
	addTask(t, "pick me", "-r", "o/r", "--lane", "ready", "-e", box)

	out, code := run(t, "--json", "brief")
	if code != 0 {
		t.Fatalf("brief exit %d:\n%s", code, out)
	}
	var v struct {
		Next []map[string]any `json:"next"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("parse brief --json: %v\n%s", err, out)
	}
	if len(v.Next) == 0 {
		t.Fatalf("the fixture must produce a next pick:\n%s", out)
	}
	for _, key := range []string{"actionable", "blocked_by"} {
		if _, ok := v.Next[0][key]; ok {
			t.Errorf("brief's next row must not carry %q — that is show's shape, not brief's:\n%s", key, out)
		}
	}
	if _, ok := v.Next[0]["body"]; !ok {
		t.Errorf("brief's next row must still carry body:\n%s", out)
	}
}

// `show --archived` resolves the epic title too. Epics are never archived, so the
// membership resolves against the one live epic store — without it the archived
// read printed a bare id while the hot read printed the title, which is the
// two-shapes-of-one-command split this change exists to remove.
func TestCLIShowArchivedResolvesTheEpicTitle(t *testing.T) {
	initStore(t)
	box := addEpic(t, "shipped epic")
	retired := addTask(t, "retired member", "-r", "o/r", "-e", box)
	if out, code := run(t, "set", retired, "--lane", "done"); code != 0 {
		t.Fatalf("set done exit %d:\n%s", code, out)
	}
	if out, code := run(t, "archive", retired, "--yes"); code != 0 {
		t.Fatalf("archive exit %d:\n%s", code, out)
	}

	human, code := run(t, "show", retired, "--archived")
	if code != 0 {
		t.Fatalf("show --archived exit %d:\n%s", code, human)
	}
	if !strings.Contains(human, "epic:     "+box+"  shipped epic\n") {
		t.Errorf("the archived read resolves the epic title like the hot read:\n%s", human)
	}
}

// Reading a TASK never touched epics/ before the epic title was added to the
// `epic:` line — so an unreadable epic store must not turn `show <task>`, the
// most-used read furrow has, into an exit 2. It degrades to the bare id it
// printed for nine schema versions. The reads whose ANSWER is the epic store
// still fail: `epic ls`, and `show` given an epic ref.
func TestCLIShowDegradesToABareEpicIdWhenTheBoxStoreIsUnreadable(t *testing.T) {
	initStore(t)
	box := addEpic(t, "readable epic")
	filed := addTask(t, "member", "-r", "o/r", "-e", box)

	if human, _ := run(t, "show", filed); !strings.Contains(human, "epic:     "+box+"  readable epic\n") {
		t.Fatalf("fixture: the title must resolve before the shard is corrupted:\n%s", human)
	}

	corrupt := filepath.Join(os.Getenv(app.EnvDir), "epics", "e-bad1.json")
	if err := os.WriteFile(corrupt, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	human, code := run(t, "show", filed)
	if code != 0 {
		t.Errorf("a corrupt epic shard must not fail a task read (exit %d):\n%s", code, human)
	}
	if !strings.Contains(human, "epic:     "+box+"\n") {
		t.Errorf("the epic line falls back to the bare id:\n%s", human)
	}

	// The reads the epic store IS the answer to still surface it.
	if _, code := run(t, "epic", "ls"); code == 0 {
		t.Errorf("epic ls must still report an unreadable shard")
	}
	if _, code := run(t, "show", box); code == 0 {
		t.Errorf("show given a EPIC ref must still report an unreadable shard")
	}
}

// The tally's word is the board's DONE LANE, not the literal "done". Measured
// on a board that renamed it: `deps: 1/2 done` printed above a `[shipped]` row,
// so the tally disagreed with the rows it was counting. stateGlyph reads
// Cfg.DoneLane for the same reason, and blocked_by is computed against it.
func TestCLIShowDepsTallyNamesTheBoardsDoneLane(t *testing.T) {
	initStore(t)
	// `config set` is STRICT — it refuses a write the reader would clamp — so
	// the lane is renamed in the order that keeps every other key valid at each
	// step: widen the order, move done, move terminal, then narrow the order.
	for _, kv := range [][2]string{
		{"lanes.order", "inbox,backlog,ready,in-progress,waiting,done,shipped,icebox,bin"},
		{"lanes.done", "shipped"},
		{"lanes.terminal", "shipped,icebox,waiting,bin"},
		{"lanes.order", "inbox,backlog,ready,in-progress,waiting,shipped,icebox,bin"},
	} {
		if out, code := run(t, "config", "set", kv[0], kv[1]); code != 0 {
			t.Fatalf("config set %s exit %d:\n%s", kv[0], code, out)
		}
	}
	settled := addTask(t, "settled", "-r", "o/r")
	pending := addTask(t, "pending", "-r", "o/r")
	subject := addTask(t, "subject", "-r", "o/r")
	if out, code := run(t, "set", subject, "--add-dep", settled, "--add-dep", pending); code != 0 {
		t.Fatalf("dep exit %d:\n%s", code, out)
	}
	if out, code := run(t, "set", settled, "--lane", "shipped"); code != 0 {
		t.Fatalf("set shipped exit %d:\n%s", code, out)
	}

	human, code := run(t, "show", subject)
	if code != 0 {
		t.Fatalf("show exit %d:\n%s", code, human)
	}
	if !strings.Contains(human, "deps:     1/2 shipped\n") {
		t.Errorf("the tally must name the board's done lane, not the word \"done\":\n%s", human)
	}
	if strings.Contains(human, "1/2 done") {
		t.Errorf("the tally must not hardcode \"done\" over a renamed lane:\n%s", human)
	}
}

// The claim the docs and the cobra Long both make: `show --no-body --json` is
// an `ls --json` row, key for key, plus `blocks` — the one fact only `show`
// computes. Pinned on the KEY LIST, not just the values, because that is what
// lets a caller use the lean read in place of a listing row. The new keys APPEND in every other shape, so `body` keeps the
// position it had.
func TestCLIShowNoBodyJSONIsAnLsRowPlusBlocks(t *testing.T) {
	initStore(t)
	dep := addTask(t, "dep", "-r", "o/r")
	subject := addTask(t, "subject", "-r", "o/r", "--lane", "ready", "--dep", dep)

	keysOf := func(r map[string]any) []string {
		out := make([]string, 0, len(r))
		for k := range r {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	// ls answers with rows (an array), show with the one object.
	lsKeys := func(raw string) []string {
		t.Helper()
		var rows []map[string]any
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			t.Fatalf("parse ls: %v\n%s", err, raw)
		}
		for _, r := range rows {
			if r["id"] == subject {
				return keysOf(r)
			}
		}
		t.Fatalf("no matching row:\n%s", raw)
		return nil
	}
	showKeys := func(raw string) []string {
		t.Helper()
		var obj map[string]any
		if err := json.Unmarshal([]byte(raw), &obj); err != nil || obj["id"] != subject {
			t.Fatalf("parse show: %v\n%s", err, raw)
		}
		return keysOf(obj)
	}

	lsOut, _ := run(t, "--json", "ls")
	showOut, _ := run(t, "--json", "show", subject, "--no-body")
	want := append(lsKeys(lsOut), "blocks")
	sort.Strings(want)
	if got := showKeys(showOut); !slices.Equal(got, want) {
		t.Errorf("show --no-body --json is not an ls row plus blocks:\n show %v\n want %v", got, want)
	}

	// With a body, the derived keys append: body keeps its place.
	full, _ := run(t, "--json", "show", subject)
	bodyAt := strings.Index(full, `"body"`)
	factAt := strings.Index(full, `"actionable"`)
	if bodyAt < 0 || factAt < 0 || bodyAt > factAt {
		t.Errorf("the derived keys must come after body, not displace it:\n%s", full)
	}
}
