package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The ref binders of -q read a SNAPSHOT (the hot board, or the archive under
// --archived) and resolve a task ref against what that snapshot knows — its
// tasks and the ids its tasks carry as deps — plus the other store's existence
// (t-5mcm, the refutation pass): a retired dep a live task still carries
// resolves as the literal it is (the match is non-empty by construction), a
// live id resolves under --archived, and the two qualifiers that read the
// NAMED task's own deps (blocks:, ancestor-of:) refuse a task the snapshot
// does not hold, saying where its edges are readable — never a silent 0 rows
// in either direction, and never a false "unknown" for a task that exists.
func TestQueryTaskRefsAcrossStores(t *testing.T) {
	initStore(t)
	upstream := addTask(t, "upstream, done and still live")
	mustRun(t, "done", upstream)
	retired := addTask(t, "retired", "--dep", upstream)
	// archive will not strand a live dep edge (t-tf56) and unarchive will not
	// restore a dependent without its archived dependency (t-kw28), so the
	// state is reached the way a board still reaches it: a hand-edited shard
	// (or a merge), after the dependency retired on its own.
	mustRun(t, "done", retired)
	mustRun(t, "archive", retired, "--yes")
	live := addTask(t, "live, waits on the retired one", "--lane", "backlog")
	z := addTask(t, "z, waits on live", "--dep", live, "--lane", "backlog")
	addDanglingDep(t, live, retired)

	// Live read: the retired id is carried by `live`, so it resolves and the
	// carrier is the answer; its own deps are not here, so blocks: says so.
	if got := lsIDs(t, "-q", "depends-on:"+retired); len(got) != 1 || got[0] != live {
		t.Errorf("depends-on:<archived> = %v, want [%s]", got, live)
	}
	if got := lsIDs(t, "-q", "descendant-of:"+retired); len(got) != 2 || !slices.Contains(got, live) || !slices.Contains(got, z) {
		t.Errorf("descendant-of:<archived> = %v, want [%s %s]", got, live, z)
	}
	fe, _ := runErr(t, "ls", "-q", "blocks:"+retired)
	if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "ls --archived -q") {
		t.Fatalf("blocks:<archived> should be exit 2 pointing at ls --archived, got %+v", fe)
	}
	if d, _ := fe.Details.(map[string]any); d["outside"] == nil || d["archived"] == nil || d["term"] != "blocks:"+retired {
		t.Errorf("blocks:<archived> details = %+v, want outside + archived + term", d)
	}
	// `live` waits on the retired task alone: an edge into the archive is
	// retired, hence done, work — nothing live blocks it — so blocks:<live>
	// is a true empty, not a fault (`furrow ls --help` says so, under --archived).
	if got := lsIDs(t, "-q", "blocks:"+live); len(got) != 0 {
		t.Errorf("blocks:<live> = %v, want [] (its only dep is archived)", got)
	}

	// Archived read: the hot `upstream` is carried by the retired task, so it
	// resolves there; its deps are on the live board, so blocks: says so. A
	// live id nothing archived carries still EXISTS, so its dependents in the
	// archive are a true empty.
	if got := lsIDs(t, "--archived", "-q", "depends-on:"+upstream); len(got) != 1 || got[0] != retired {
		t.Errorf("--archived depends-on:<live> = %v, want [%s]", got, retired)
	}
	fe, _ = runErr(t, "ls", "--archived", "-q", "blocks:"+upstream)
	if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "furrow ls -q") {
		t.Fatalf("--archived blocks:<live> should be exit 2 pointing at the live board, got %+v", fe)
	}
	if d, _ := fe.Details.(map[string]any); d["live"] == nil {
		t.Errorf("--archived blocks:<live> details = %+v, want live", d)
	}
	// A live id nothing archived carries is unknown to the archive snapshot:
	// exit 2 saying the live board holds it, as `show --archived` would.
	fe, _ = runErr(t, "ls", "--archived", "-q", "depends-on:"+live)
	if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "the live board holds") {
		t.Fatalf("--archived depends-on:<live, uncarried> should be exit 2 naming the live board, got %+v", fe)
	}
	if d, _ := fe.Details.(map[string]any); d["missing"] == nil || d["live"] == nil {
		t.Errorf("--archived depends-on:<live, uncarried> details = %+v, want missing + live", d)
	}

	// A miss in EVERY store is still the fault, the misses named — and in a
	// mixed list the id no store knows is called out beside the hint.
	for _, args := range [][]string{{"ls", "-q", "depends-on:t-nope0"}, {"ls", "--archived", "-q", "ancestor-of:t-nope0"}, {"ls", "-q", "depends-on:" + retired + ",t-nope0"}} {
		fe, _ := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "no store knows t-nope0") {
			t.Fatalf("%v should be exit 2 saying no store knows t-nope0, got %+v", args, fe)
		}
		if d, _ := fe.Details.(map[string]any); d["missing"] == nil {
			t.Errorf("%v details = %+v, want missing", args, d)
		}
	}

	// stats' window unions both snapshots (it used to exit 2 on every board
	// with the graph fields): a ref either one holds passes both passes, and
	// the walk follows the union's edges — the chain upstream ← retired ←
	// live ← z crosses the archive twice and is one DAG to the window. The
	// distributions are still the hot board's, so a task whose own edges are
	// only in the archive is refused exactly as `ls` refuses it.
	window := func(q string) []string {
		t.Helper()
		out, code := run(t, "--json", "stats", "--since", "2020-01-01", "-q", q)
		if code != 0 {
			t.Fatalf("stats --since -q %q exit = %d:\n%s", q, code, out)
		}
		var v struct {
			Window struct {
				Created []string `json:"created_ids"`
				Closed  []string `json:"closed_ids"`
			} `json:"window"`
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("parse stats --json: %v\n%s", err, out)
		}
		return append(v.Window.Created, v.Window.Closed...)
	}
	for _, c := range []struct {
		q    string
		want []string
	}{
		{"depends-on:" + upstream, []string{retired}},
		{"depends-on:" + retired, []string{live}},
		{"blocks:" + live, []string{retired}},
		{"blocks:" + upstream, nil},
		{"descendant-of:" + upstream, []string{retired, live, z}},
		{"ancestor-of:" + z, []string{live, retired, upstream}},
	} {
		ids := window(c.q)
		for _, id := range c.want {
			if !slices.Contains(ids, id) {
				t.Errorf("stats --since -q %q window = %v, lacks %s", c.q, ids, id)
			}
		}
	}
	// stats' distributions are the hot board's, so a task whose own edges are
	// only in the archive is refused exactly as `ls` refuses it — the window
	// alone unions.
	if fe, _ := runErr(t, "stats", "--since", "2020-01-01", "-q", "blocks:"+retired); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "ls --archived -q") {
		t.Errorf("stats -q blocks:<archived> should refuse as ls does, got %+v", fe)
	}
	if fe, _ := runErr(t, "stats", "--since", "2020-01-01", "-q", "blocks:t-nope0"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("stats --since -q blocks:t-nope0 should still be exit 2, got %+v", fe)
	}

	// An id no store holds as a task but the archive still carries as a dep
	// (a shard deleted by hand: `rm` refuses it): the live snapshot does not
	// know it, so a live read — stats' distributions included — is exit 2
	// naming the archive's tasks as the carriers (details.carried_elsewhere,
	// no lint hint: lint judges the live board alone); the archive's read is
	// the answer.
	p := addTask(t, "p, removed after q retired")
	q := addTask(t, "q, waits on p", "--dep", p)
	mustRun(t, "done", q)
	mustRun(t, "archive", q, "--yes")
	if err := os.Remove(filepath.Join(os.Getenv(app.EnvDir), "tasks", p+".json")); err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"depends-on:" + p, "blocks:" + p} {
		fe, _ := runErr(t, "ls", "-q", term)
		if fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "the archive's tasks carry") || !strings.Contains(fe.Msg, "ls --archived -q 'depends-on:"+p) || strings.Contains(fe.Msg, "lint") {
			t.Errorf("ls -q %s (rm'd, carried by the archive) = %+v, want exit 2 naming the archive's tasks as the carriers", term, fe)
			continue
		}
		if d, _ := fe.Details.(map[string]any); d["carried_elsewhere"] == nil {
			t.Errorf("ls -q %s details = %+v, want carried_elsewhere", term, d)
		}
	}
	if got := lsIDs(t, "--archived", "-q", "depends-on:"+p); len(got) != 1 || got[0] != q {
		t.Errorf("--archived depends-on:<rm'd> = %v, want [%s]", got, q)
	}
	if fe, _ := runErr(t, "stats", "--since", "2020-01-01", "-q", "depends-on:"+p); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "the archive's tasks carry") {
		t.Errorf("stats -q depends-on:<rm'd, carried by the archive> should refuse as ls does, got %+v", fe)
	}
}

// Every binder fault carries the term and its byte offset, the repo and lane
// values included (the claim of `furrow ls --help`, which the refutation pass measured false
// for repo:/lane:), and the follows: day slip gets the epic hint.
func TestQueryRefFaultDetails(t *testing.T) {
	initStore(t)
	addTask(t, "x")
	for _, c := range []struct {
		q, kind string
		offset  int
	}{
		{"lane:ready epic:e-nope0", "epic-not-found", 11},
		{"is:open repo:nosuch/none/x", "repo-unknown", 8},
		{"lane:nope", "unknown-lane", 0},
		{"label:a depends-on:t-nope0", "validation", 8},
	} {
		fe, _ := runErr(t, "ls", "-q", c.q)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != c.kind {
			t.Errorf("ls -q %q = %+v, want exit 2 kind %s", c.q, fe, c.kind)
			continue
		}
		d, _ := fe.Details.(map[string]any)
		if d["term"] == nil || fmt.Sprint(d["offset"]) != strconv.Itoa(c.offset) {
			t.Errorf("ls -q %q details = %+v, want term + offset %v", c.q, d, c.offset)
		}
	}
	// The day slip keeps the resolver's kind and candidates, with the hint
	// appended — a consumer branching on epic-not-found still lands here.
	fe, _ := runErr(t, "ls", "-q", "follows:2026-11-21")
	if fe == nil || fe.Code != core.CodeValidation || fe.Kind != "epic-not-found" || !strings.Contains(fe.Msg, "names the EPIC") {
		t.Errorf("follows:<day> should be epic-not-found saying the pointer names the epic, got %+v", fe)
	}
}
