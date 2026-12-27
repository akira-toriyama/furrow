package cli

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// addEpic runs `epic add --json` and returns the created epic's id.
func addEpic(t *testing.T, args ...string) string {
	t.Helper()
	out, code := run(t, append([]string{"--json", "epic", "add"}, args...)...)
	if code != 0 {
		t.Fatalf("epic add exit = %d:\n%s", code, out)
	}
	var e struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatalf("parse epic add --json: %v\n%s", err, out)
	}
	return e.ID
}

// addEpicIn adds an epic that belongs to repos and is using them. An epic's
// repos are its tasks', so this files one backlog task that names them — under
// a title no test searches for.
func addEpicIn(t *testing.T, title string, repos ...string) string {
	t.Helper()
	id := addEpic(t, title)
	mustRun(t, "add", "its work", "-e", id, "-r", strings.Join(repos, ","), "--lane", "backlog")
	return id
}

// epicWork is the task addEpicIn filed under the epic: the one to edit when a
// test changes which repos the epic uses.
func epicWork(t *testing.T, epic string) string {
	t.Helper()
	out := mustRun(t, "--json", "ls", "--all", "--all-repos", "-e", epic)
	var tasks []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &tasks); err != nil || len(tasks) != 1 {
		t.Fatalf("epic %s should hold the one task addEpicIn filed (%v):\n%s", epic, err, out)
	}
	return tasks[0].ID
}

// The dep edit rides `epic set` and its envelope: changed names "deps", and
// `epic show` reads both directions — `deps` with `deps_resolved`, and
// `blocks`, the ids of the epics waiting on this one.
func TestEpicSetDepsAndShowBothWays(t *testing.T) {
	initStore(t)
	moving := addEpic(t, "moving")
	furniture := addEpic(t, "buy furniture")

	out := mustRun(t, "--json", "epic", "set", furniture, "--add-dep", moving)
	var env struct {
		Changed []string `json:"changed"`
		After   struct {
			Deps []string `json:"deps"`
		} `json:"after"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse envelope: %v\n%s", err, out)
	}
	if len(env.Changed) != 1 || env.Changed[0] != "deps" {
		t.Errorf("changed = %v, want [deps]", env.Changed)
	}
	if len(env.After.Deps) != 1 || env.After.Deps[0] != moving {
		t.Errorf("after.deps = %v, want [%s]", env.After.Deps, moving)
	}

	var waits epicEdges
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "show", furniture)), &waits); err != nil {
		t.Fatal(err)
	}
	if len(waits.DepsResolved) != 1 || waits.DepsResolved[0].ID != moving || waits.DepsResolved[0].State != "open" || waits.DepsResolved[0].Title != "moving" {
		t.Errorf("deps_resolved must resolve id+title+state, got %+v", waits.DepsResolved)
	}
	if waits.Blocks == nil || len(waits.Blocks) != 0 {
		t.Errorf("an epic nothing waits on carries blocks [], got %v", waits.Blocks)
	}
	// `show <epic>` and --no-body are the same object, so they carry it too.
	for _, args := range [][]string{{"epic", "show", moving}, {"show", moving}, {"show", moving, "--no-body"}} {
		var blocked epicEdges
		raw := mustRun(t, append([]string{"--json"}, args...)...)
		if err := json.Unmarshal([]byte(raw), &blocked); err != nil {
			t.Fatal(err)
		}
		if len(blocked.Blocks) != 1 || blocked.Blocks[0] != furniture {
			t.Errorf("%v: blocks must name the waiting epic, got %v", args, blocked.Blocks)
		}
	}
	if human := mustRun(t, "epic", "show", moving); !strings.Contains(human, "blocks:   "+furniture+" (open)\n") {
		t.Errorf("epic show must print the epics waiting on this one:\n%s", human)
	}

	// A reference resolves like any epic reference, and an epic not waited on
	// is a no-op to remove.
	out = mustRun(t, "--json", "epic", "set", furniture, "--rm-dep", "moving")
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.After.Deps) != 0 {
		t.Errorf("--rm-dep by title left %v", env.After.Deps)
	}
	out = mustRun(t, "--json", "epic", "set", furniture, "--rm-dep", moving)
	env.Changed = nil
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Changed) != 0 {
		t.Errorf("removing a dep not held should change nothing, got %v", env.Changed)
	}

	for _, gone := range [][]string{{"epic", "dep", furniture, moving}, {"epic", "dep", furniture, "--list"}} {
		fe, _ := runErr(t, gone...)
		if fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("`furrow %s` want exit 2, got %+v", strings.Join(gone, " "), fe)
		}
	}
}

// A comma list is several deps, as `set --add-dep` reads one: it was one
// unknown epic. The write stays all-or-nothing, and an epic whose title holds a
// comma is named by its id.
func TestEpicSetDepsSplitOnAComma(t *testing.T) {
	initStore(t)
	waits, one, two, comma := addEpic(t, "waits"), addEpic(t, "alpha"), addEpic(t, "beta"), addEpic(t, "gamma, delta")
	deps := func() []string {
		t.Helper()
		var e epicEdges
		if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "show", waits)), &e); err != nil {
			t.Fatal(err)
		}
		slices.Sort(e.Deps)
		return e.Deps
	}
	want := func(ids ...string) []string { slices.Sort(ids); return ids }

	if fe, _ := runErr(t, "epic", "set", waits, "--add-dep", one+",nosuch"); fe == nil || fe.Kind != core.KindEpicNotFound || !strings.Contains(fe.Msg, `"nosuch"`) {
		t.Errorf("want epic-not-found naming the one that missed, got %+v", fe)
	}
	if got := deps(); len(got) != 0 {
		t.Errorf("a refused list wrote %v", got)
	}
	mustRun(t, "epic", "set", waits, "--add-dep", one+",beta", "--add-dep", comma)
	if got := deps(); !slices.Equal(got, want(one, two, comma)) {
		t.Errorf("--add-dep a,b --add-dep c = %v, want %v", got, want(one, two, comma))
	}
	mustRun(t, "epic", "set", waits, "--rm-dep", one+","+two)
	if got := deps(); !slices.Equal(got, want(comma)) {
		t.Errorf("--rm-dep a,b left %v, want %v", got, want(comma))
	}
}

// epicEdges is the dep neighbourhood `epic show --json` carries.
type epicEdges struct {
	Deps         []string `json:"deps"`
	DepsResolved []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		State string `json:"state"`
	} `json:"deps_resolved"`
	Blocks []string `json:"blocks"`
}

// A cycle is refused at the door (exit 2), the lint backstop being for merges;
// so are the epic itself and the epic declared to open after this one — and a
// write that drops the dep and declares the successor together is one
// coherent write.
func TestEpicSetDepRefusals(t *testing.T) {
	initStore(t)
	a := addEpic(t, "epic a")
	b := addEpic(t, "epic b")
	mustRun(t, "epic", "set", b, "--add-dep", a)

	for name, args := range map[string][]string{
		"the closing edge":  {"epic", "set", a, "--add-dep", b},
		"itself":            {"epic", "set", a, "--add-dep", a},
		"no such epic":      {"epic", "set", a, "--add-dep", "e-zzzzz"},
		"empty":             {"epic", "set", a, "--add-dep", ""},
		"its own successor": {"epic", "set", a, "--successor", b, "--add-dep", b},
		"a dep it holds":    {"epic", "set", b, "--successor", a},
	} {
		if fe, _ := runErr(t, args...); fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("%s: want exit 2, got %+v", name, fe)
		}
	}
	// The successor this very write declares counts: with no edge between
	// the two yet, only that declaration stands in the way.
	c := addEpic(t, "epic c")
	d := addEpic(t, "epic d")
	if fe, _ := runErr(t, "epic", "set", c, "--successor", d, "--add-dep", d); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "successor") {
		t.Errorf("--successor X --add-dep X in one write want exit 2 about the successor, got %+v", fe)
	}
	if out := mustRun(t, "--json", "epic", "show", c); strings.Contains(out, d) {
		t.Errorf("the refused write left a trace of %s on %s:\n%s", d, c, out)
	}

	// And it counts through the chain it starts: the epic that opens after
	// the declared successor is just as far down the line.
	far := addEpic(t, "epic far")
	mustRun(t, "epic", "set", d, "--successor", far)
	if fe, _ := runErr(t, "epic", "set", c, "--successor", d, "--add-dep", far); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "successor") {
		t.Errorf("--successor X --add-dep <the epic after X> in one write want exit 2 about the successor, got %+v", fe)
	}
	mustRun(t, "epic", "set", d, "--clear-successor")

	// A dep that itself waits on the successor is the same contradiction one
	// step removed (lint's epic-successor-dep), in one write or two.
	e := addEpic(t, "epic e")
	mustRun(t, "epic", "set", e, "--add-dep", d) // e waits on d
	for name, args := range map[string][]string{
		"one write":  {"epic", "set", c, "--successor", d, "--add-dep", e},
		"the remedy": {"epic", "set", c, "--add-dep", e},
	} {
		if name == "the remedy" {
			mustRun(t, "epic", "set", c, "--successor", d)
		}
		if fe, _ := runErr(t, args...); fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("%s: a dep that waits on the successor want exit 2, got %+v", name, fe)
		}
	}
	mustRun(t, "epic", "set", c, "--clear-successor")

	// The other way round: the epic already waits on the would-be successor
	// THROUGH another epic, and the remedy names the edge that leads there —
	// dropping the successor itself from the deps would change nothing.
	mustRun(t, "epic", "set", c, "--add-dep", e) // c waits on e waits on d
	fe, _ := runErr(t, "epic", "set", c, "--successor", d)
	if want := "furrow epic set " + c + " --rm-dep " + e; fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, want) {
		t.Fatalf("a successor the epic waits on through another: want exit 2 naming `%s`, got %+v", want, fe)
	}
	mustRun(t, "epic", "set", c, "--rm-dep", e, "--successor", d) // the remedy, with the declaration, in one write
	mustRun(t, "epic", "set", c, "--clear-successor")

	// --splice hands this epic's successor to the epic going into the chain;
	// a dep added in the same write is judged against the chain it leaves.
	s := addEpic(t, "epic s")
	n := addEpic(t, "epic n")
	mustRun(t, "epic", "set", c, "--successor", s)
	if fe, _ := runErr(t, "epic", "set", c, "--successor", n, "--splice", "--add-dep", s); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("--splice with --add-dep on the handed-over epic want exit 2, got %+v", fe)
	}
	if out := mustRun(t, "--json", "epic", "show", n); strings.Contains(out, s) {
		t.Errorf("the refused splice wrote the hand-over onto %s:\n%s", n, out)
	}

	mustRun(t, "epic", "set", b, "--rm-dep", a, "--successor", a)
	var got struct {
		Deps      []string `json:"deps"`
		Successor string   `json:"successor"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "show", b)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Deps) != 0 || got.Successor != a {
		t.Errorf("--rm-dep with --successor in one write: %+v", got)
	}
}

// Activating an epic that still waits on an open dep proceeds, says so on
// stderr, and carries open_deps in the envelope.
func TestEpicActivateOpenDepsWarning(t *testing.T) {
	initStore(t)
	moving := addEpic(t, "moving")
	furniture := addEpic(t, "buy furniture")
	if _, code := run(t, "epic", "set", furniture, "--add-dep", moving); code != 0 {
		t.Fatal("dep")
	}

	out, code := run(t, "--json", "epic", "move", furniture, "active")
	if code != 0 {
		t.Fatalf("activate must proceed, exit=%d:\n%s", code, out)
	}
	var env struct {
		OpenDeps []string `json:"open_deps"`
		After    struct {
			Lane string `json:"lane"`
		} `json:"after"`
	}
	onlyMove(t, out, &env)
	if env.After.Lane != "active" {
		t.Errorf("the epic is in %q, want the active lane", env.After.Lane)
	}
	if len(env.OpenDeps) != 1 || env.OpenDeps[0] != moving {
		t.Errorf("open_deps = %v, want [%s]", env.OpenDeps, moving)
	}

	if _, code := run(t, "epic", "done", moving); code != 0 {
		t.Fatal("done")
	}
	out, code = run(t, "--json", "epic", "move", furniture, "active") // idempotent re-activate
	if code != 0 {
		t.Fatalf("re-activate exit=%d:\n%s", code, out)
	}
	if strings.Contains(out, "open_deps") {
		t.Errorf("a satisfied graph must not emit open_deps:\n%s", out)
	}
}

// epic ls (human) marks a waiting epic, and epic show prints the resolved deps
// line; lint reports the active×open-dep state as epic-dep-open.
func TestEpicDepSurfacesInLsShowAndLint(t *testing.T) {
	initStore(t)
	moving := addEpic(t, "moving")
	furniture := addEpic(t, "buy furniture")
	if _, code := run(t, "epic", "set", furniture, "--add-dep", moving); code != 0 {
		t.Fatal("dep")
	}
	out, code := run(t, "epic", "ls")
	if code != 0 {
		t.Fatal(out)
	}
	if !strings.Contains(out, "waits: "+moving) {
		t.Errorf("epic ls must mark the waiting epic:\n%s", out)
	}
	out, code = run(t, "epic", "show", furniture)
	if code != 0 {
		t.Fatal(out)
	}
	if !strings.Contains(out, "deps:") || !strings.Contains(out, moving+" (open)") {
		t.Errorf("epic show must print the resolved deps line:\n%s", out)
	}

	if _, code := run(t, "epic", "move", furniture, "active"); code != 0 {
		t.Fatal("epic move")
	}
	out, _ = run(t, "--json", "lint")
	if !strings.Contains(out, "epic-dep-open") {
		t.Errorf("lint must warn epic-dep-open for the active waiting epic:\n%s", out)
	}
}

// A dep that would leave ANOTHER epic waiting on its own successor is refused
// before it lands, as the same contradiction written from that epic is: it
// landed with a note, and lint's epic-successor-dep then stopped every push.
func TestEpicSetRefusesADepThatContradictsAnotherEpic(t *testing.T) {
	initStore(t)
	a, s, c, m := addEpic(t, "alpha"), addEpic(t, "sigma"), addEpic(t, "gamma"), addEpic(t, "middle")
	mustRun(t, "epic", "set", a, "--successor", s, "--add-dep", c) // s opens after a, and a waits on c
	refused := func(args ...string) *core.Error {
		t.Helper()
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, a) || !strings.Contains(fe.Msg, "successor") {
			t.Fatalf("%q = %+v; want exit 2 about the successor of %s", args, fe, a)
		}
		return fe
	}
	lintClean := func() {
		t.Helper()
		if out, _ := run(t, "lint"); strings.Contains(out, "epic-successor-dep") {
			t.Errorf("a refused write reached the board:\n%s", out)
		}
	}

	fe := refused("epic", "set", c, "--add-dep", s)
	for _, want := range []string{"furrow epic set " + a + " --clear-successor", "furrow epic set " + a + " --rm-dep " + c} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the refusal must offer `%s`:\n%s", want, fe.Msg)
		}
	}
	lintClean()

	// Through a chain on either side of the new edge: a → c → m → s.
	mustRun(t, "epic", "set", m, "--add-dep", s)
	refused("epic", "set", c, "--add-dep", m)
	mustRun(t, "epic", "set", m, "--rm-dep", s)
	mustRun(t, "epic", "set", c, "--add-dep", m)
	refused("epic", "set", m, "--add-dep", s)
	lintClean()

	// Each remedy the refusal names clears the way.
	mustRun(t, "epic", "set", a, "--clear-successor")
	mustRun(t, "epic", "set", m, "--add-dep", s)

	// A board already in that state (a merge) takes every other write.
	editShard(t, filepath.Join("epics", a+".json"), func(shard map[string]any) { shard["successor"] = s })
	if out, _ := run(t, "lint"); !strings.Contains(out, "epic-successor-dep") {
		t.Fatalf("fixture: want epic-successor-dep:\n%s", out)
	}
	other := addEpic(t, "other")
	mustRun(t, "epic", "set", c, "--add-dep", other)
	mustRun(t, "epic", "set", other, "--add-dep", s)
}

// A closed epic's declaration is history, and so contradicts nothing.
func TestEpicSetDepIgnoresAClosedDeclarer(t *testing.T) {
	initStore(t)
	a, s, c := addEpic(t, "alpha"), addEpic(t, "sigma"), addEpic(t, "gamma")
	mustRun(t, "epic", "set", a, "--successor", s, "--add-dep", c)
	mustRun(t, "epic", "done", a)
	mustRun(t, "epic", "set", c, "--add-dep", s)
}

// A goal is one line in every listing, so a newline in it is folded as a
// title's is; and a meta key both removed and set ends with its new value.
func TestEpicGoalStaysOneLineAndMetaSetWins(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "meta.k.type", "string")
	added := addEpic(t, "added", "--goal", "first\nsecond\tthird")
	set := addEpic(t, "set", "--meta", "k=old")
	mustRun(t, "epic", "set", set, "--goal", "first\r\nsecond", "--rm-meta", "k", "--meta", "k=new")
	type row struct {
		Goal string            `json:"goal"`
		Meta map[string]string `json:"meta"`
	}
	show := func(id string) (r row) {
		t.Helper()
		if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "show", id)), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if got := show(added).Goal; got != "first second third" {
		t.Errorf("epic add --goal = %q", got)
	}
	got := show(set)
	if got.Goal != "first second" {
		t.Errorf("epic set --goal = %q", got.Goal)
	}
	if got.Meta["k"] != "new" {
		t.Errorf("--rm-meta k --meta k=new left %v", got.Meta)
	}
	if fe, _ := runErr(t, "epic", "set", set, "--goal", "\x01"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("a goal of control characters alone want exit 2, got %+v", fe)
	}
}
