package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// rowOf returns the output line that names id, "" when none does.
func rowOf(out, id string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, id) {
			return line
		}
	}
	return ""
}

// equalStrings compares two id lists as sets: deps are stored sorted, and ids
// are random, so the order a test handed them in says nothing.
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// showEdges is the dependency neighbourhood `show --json` carries: the stored
// `deps`, and the two derived keys beside it.
type showEdges struct {
	ID        string   `json:"id"`
	Deps      []string `json:"deps"`
	BlockedBy []string `json:"blocked_by"`
	Blocks    []string `json:"blocks"`
}

func edgesOf(t *testing.T, id string, flags ...string) showEdges {
	t.Helper()
	out := mustRun(t, append([]string{"--json", "show", id}, flags...)...)
	var e showEdges
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatalf("parse show --json: %v\n%s", err, out)
	}
	if e.Blocks == nil || e.BlockedBy == nil {
		t.Fatalf("show --json must carry blocks and blocked_by as arrays, never null:\n%s", out)
	}
	return e
}

// t-h47w, the task's measure: `show` reads the edges both ways, `set` writes
// them, and the two commands that did only this are gone.
func TestShowReadsTheEdgesBothWaysAndSetWritesThem(t *testing.T) {
	initStore(t)
	a := addTask(t, "waits", "-r", "o/r")
	b := addTask(t, "is waited on", "-r", "o/r")

	env := setOne(t, a, "--add-dep", b)
	if !equalStrings(env.After.Deps, []string{b}) || !equalStrings(env.Changed, []string{"deps"}) {
		t.Fatalf("--add-dep: after.deps = %v, changed = %v", env.After.Deps, env.Changed)
	}
	if got := edgesOf(t, b); !equalStrings(got.Blocks, []string{a}) || len(got.Deps) != 0 {
		t.Errorf("show <b>: blocks = %v, deps = %v; want [%s] and none", got.Blocks, got.Deps, a)
	}
	if got := edgesOf(t, a); !equalStrings(got.Deps, []string{b}) || !equalStrings(got.BlockedBy, []string{b}) || len(got.Blocks) != 0 {
		t.Errorf("show <a>: %+v", got)
	}

	setOne(t, a, "--rm-dep", b)
	if got := edgesOf(t, b); len(got.Blocks) != 0 {
		t.Errorf("after --rm-dep, show <b> blocks = %v, want []", got.Blocks)
	}

	for _, gone := range [][]string{{"dep", a, b}, {"dep", a}, {"dep", "add", a, b}, {"dep", "rm", a, b}} {
		fe, _ := runErr(t, gone...)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindUnknownSubcommand {
			t.Errorf("`furrow %s` want exit 2 kind unknown-subcommand, got %+v", strings.Join(gone, " "), fe)
		}
	}
}

// `blocks` rides every shape of `show --json`, [] when nothing waits: the lean
// read is the one an agent decides from.
func TestShowJSONCarriesBlocksInEveryShape(t *testing.T) {
	initStore(t)
	lone := addTask(t, "lonely", "-r", "o/r")
	for _, flags := range [][]string{nil, {"--no-body"}, {"--backlinks"}, {"--no-body", "--backlinks"}} {
		out := mustRun(t, append([]string{"--json", "show", lone}, flags...)...)
		if !strings.Contains(out, `"blocks": []`) {
			t.Errorf("show %v --json must carry \"blocks\": []:\n%s", flags, out)
		}
	}
	// And a task with no edge prints neither block.
	if human := mustRun(t, "show", lone); strings.Contains(human, "blocks:") || strings.Contains(human, "deps:") {
		t.Errorf("a task with no edges prints no deps or blocks block:\n%s", human)
	}
}

// t-wwk2, now on `show`: a blocks row answers "what moves if I close this" on
// its own — a trailing note in the text, and for a machine reader the rows
// `ls -q depends-on:<id>` returns, each with its blocked_by — instead of one
// read per dependent. Seven furrow-usage-example drill runs retyped show for
// exactly this.
func TestShowBlocksSayWhatThisCloseMoves(t *testing.T) {
	initStore(t)
	base := addTask(t, "base task", "-r", "o/r", "--lane", "ready")
	other := addTask(t, "other dep", "-r", "o/r", "--lane", "ready")
	more := addTask(t, "one more dep", "-r", "o/r", "--lane", "ready")
	last := addTask(t, "last-dep task", "-r", "o/r", "--lane", "backlog")    // base is its only open dep
	two := addTask(t, "two-deps task", "-r", "o/r", "--lane", "backlog")     // base + other
	three := addTask(t, "three-deps task", "-r", "o/r", "--lane", "backlog") // base + other + more: the plural
	parked := addTask(t, "parked task", "-r", "o/r", "--lane", "icebox")     // base, but nothing moves a parked row
	for id, deps := range map[string]string{last: base, two: base + "," + other, three: base + "," + other + "," + more, parked: base} {
		mustRun(t, "set", id, "--add-dep", deps)
	}

	out := mustRun(t, "show", base)
	if !strings.Contains(out, "blocks:   4\n") {
		t.Errorf("show must head the block with the count of tasks waiting:\n%s", out)
	}
	if row := rowOf(out, last); !strings.HasSuffix(row, "← unblocks on this close") {
		t.Errorf("last-dep row should say this close unblocks it:\n%s", out)
	}
	if row := rowOf(out, two); !strings.HasSuffix(row, "← 1 other open dep") {
		t.Errorf("two-deps row should count the other open dep:\n%s", out)
	}
	if row := rowOf(out, three); !strings.HasSuffix(row, "← 2 other open deps") {
		t.Errorf("three-deps row should count both other open deps, plural:\n%s", out)
	}
	if row := rowOf(out, parked); row == "" || strings.Contains(row, "←") {
		t.Errorf("a parked dependent is listed but carries no note (nothing moves it):\n%s", out)
	}

	if got := edgesOf(t, base).Blocks; !equalStrings(got, []string{last, two, three, parked}) {
		t.Errorf("show --json blocks = %v, want the four dependents", got)
	}
	// The machine reader's rows: the same four tasks, each with what is in
	// its way.
	var rows []struct {
		ID        string   `json:"id"`
		BlockedBy []string `json:"blocked_by"`
	}
	lsOut := mustRun(t, "--json", "ls", "--all", "-q", "depends-on:"+base)
	if err := json.Unmarshal([]byte(lsOut), &rows); err != nil {
		t.Fatalf("parse ls: %v\n%s", err, lsOut)
	}
	got := map[string][]string{}
	for _, r := range rows {
		got[r.ID] = r.BlockedBy
	}
	if len(got) != 4 || !equalStrings(got[last], []string{base}) || !equalStrings(got[two], []string{base, other}) || !equalStrings(got[parked], []string{base}) {
		t.Errorf("ls -q depends-on: rows = %v", got)
	}

	// Once the subject is done the notes read in the past tense.
	mustRun(t, "done", base)
	out = mustRun(t, "show", base)
	if row := rowOf(out, last); !strings.HasSuffix(row, "← unblocked") {
		t.Errorf("after the close the last-dep row should read unblocked:\n%s", out)
	}
	if row := rowOf(out, two); !strings.HasSuffix(row, "← 1 open dep") {
		t.Errorf("after the close the two-deps row should count what is still open:\n%s", out)
	}
	if got := edgesOf(t, base).Blocks; !slices.Contains(got, last) {
		t.Errorf("after the close blocks should still list %s: %v", last, got)
	}
	// A dependent that closed too stays in `blocks`, and --all is what makes
	// the row read list it.
	mustRun(t, "done", last)
	if got := edgesOf(t, base).Blocks; !slices.Contains(got, last) {
		t.Errorf("a closed dependent should stay in blocks: %v", got)
	}
	if lsOut := mustRun(t, "--json", "ls", "--all", "-q", "depends-on:"+base); !strings.Contains(lsOut, last) {
		t.Errorf("ls --all -q depends-on: should list the closed dependent:\n%s", lsOut)
	}
}

// --add-dep is refused as `dep` was: a missing dep, the task itself, and an
// edge that closes a cycle — and the whole write with it, whatever else it
// carried.
func TestSetAddDepRefusals(t *testing.T) {
	initStore(t)
	a := addTask(t, "a", "-r", "o/r")
	b := addTask(t, "b", "-r", "o/r")
	c := addTask(t, "c", "-r", "o/r")
	mustRun(t, "set", b, "--add-dep", a) // b waits on a
	mustRun(t, "set", c, "--add-dep", b) // c waits on b

	for name, args := range map[string][]string{
		"itself":      {"set", a, "--add-dep", a, "--value", "3"},
		"a cycle":     {"set", a, "--add-dep", c, "--value", "3"},
		"no such id":  {"set", a, "--add-dep", "t-zzzzz", "--value", "3"},
		"empty":       {"set", a, "--add-dep", "", "--value", "3"},
		"empty rm":    {"set", a, "--rm-dep", "", "--value", "3"},
		"blank entry": {"set", a, "--add-dep", b + ", ", "--value", "3"},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("%s: want exit 2, got %+v", name, fe)
		}
	}
	if got := shown(t, a); len(got.Deps) != 0 || got.Value != nil {
		t.Errorf("a refused set wrote the task: deps %v value %v", got.Deps, got.Value)
	}

	// Removals land first, so a dep in both lists ends held.
	if env := setOne(t, b, "--rm-dep", a, "--add-dep", a); !equalStrings(env.After.Deps, []string{a}) {
		t.Errorf("a dep in both lists should end held: %v", env.After.Deps)
	}
}

// A selection takes the dep flags like any other edit: one all-or-nothing
// write, and a row the edge cannot land on refuses every row.
func TestSetAddDepOverASelection(t *testing.T) {
	initStore(t)
	gate := addTask(t, "gate", "-r", "o/r")
	one := addTask(t, "one", "-r", "o/r", "-l", "wave")
	two := addTask(t, "two", "-r", "o/r", "-l", "wave")

	mustRun(t, "set", "-q", "label:wave", "--add-dep", gate, "--yes")
	for _, id := range []string{one, two} {
		if got := shown(t, id).Deps; !equalStrings(got, []string{gate}) {
			t.Errorf("%s deps = %v, want the gate", id, got)
		}
	}
	if got := edgesOf(t, gate).Blocks; !equalStrings(got, []string{one, two}) {
		t.Errorf("gate blocks = %v, want both", got)
	}

	// The selection holds the dep itself: no row may wait on itself, so none
	// is written.
	mustRun(t, "set", gate, "--add-label", "wave", "--rm-dep", gate)
	three := addTask(t, "three", "-r", "o/r")
	fe, _ := runErr(t, "set", "-q", "label:wave", "--add-dep", one+","+three, "--yes")
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("a selection that holds its own dep want exit 2, got %+v", fe)
	}
	if got := shown(t, two).Deps; !equalStrings(got, []string{gate}) {
		t.Errorf("the refused write moved a row: %v", got)
	}
}
