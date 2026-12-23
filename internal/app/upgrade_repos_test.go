package app

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// reposBoard is a board a v13 furrow wrote, opened by this binary: each epic
// is `id: keys` (the state keys and `repos`), each task `rel: epic, lane,
// repos`.
func reposBoard(t *testing.T, epics map[string]string, tasks [][4]string) *App {
	t.Helper()
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, DirName)
	writeStoreFile(t, store, "meta.json", v13MetaJSON)
	writeStoreFile(t, store, "archive/meta.json", v13MetaJSON)
	const stamps = `"created":"2026-06-25T02:57:43Z","updated":"2026-07-16T08:36:29Z"`
	for id, keys := range epics {
		writeStoreFile(t, store, "epics/"+id+".json", fmt.Sprintf(
			`{"id":%q,"title":"epic %s","goal":"","labels":[],"meta":{},%s,"standing":false,"pinned":false,"deps":[],%s}`, id, id, stamps, keys))
	}
	for i, tk := range tasks {
		id, closed := fmt.Sprintf("t-%04d", i+1), "null"
		if tk[2] == "done" {
			closed = `"2026-07-16T08:36:29Z"`
		}
		writeStoreFile(t, store, tk[0]+"/"+id+".json", fmt.Sprintf(
			`{"id":%q,"title":"x","lane":%q,"priority":100,"labels":[],"repos":%s,"deps":[],"refs":[],"checklist":[],%s,"closed":%s,"epic":%q}`,
			id, tk[2], tk[3], stamps, closed, tk[1]))
	}
	a, err := openAt(store)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// What the conversion loses with an epic's `repos` is what no task of the epic
// says: a task counts on the board or in the archive, in any lane and any
// letter case, and an assignee repo is not one of a task's repos. The open
// epics come first, and the preview and the apply report the same.
func TestUpgradeListsTheReposNoTaskNames(t *testing.T) {
	const (
		open   = `"active":false,"closed":null,`
		closed = `"active":false,"closed":"2026-07-16T08:36:29Z",`
	)
	a := reposBoard(t, map[string]string{
		"e-0001": closed + `"repos":["o/a","o/gone"]`,
		"e-0002": open + `"repos":["o/a","o/b","o/c","o/d"]`,
		"e-0003": open + `"repos":["o/a"]`,
		"e-0004": open + `"repos":[]`,
		"e-0005": open + `"repos":["o/a","o/b"]`,
	}, [][4]string{
		{"tasks", "e-0001", "done", `["o/a"]`},
		{"tasks", "e-0002", "backlog", `["O/A"]`},
		{"tasks", "e-0002", "icebox", `["o/b"]`},
		{"archive/tasks", "e-0002", "done", `["o/c"]`},
		{"tasks", "e-0005", "ready", `["o/a","o/b"]`},
	})
	want := UpgradeDropped{ReposDeclared: 9, ReposLost: []UpgradeLostRepos{
		{ID: "e-0002", Title: "epic e-0002", Lane: "someday", Repos: []string{"o/d"}},
		{ID: "e-0003", Title: "epic e-0003", Lane: "someday", Repos: []string{"o/a"}},
		{ID: "e-0001", Title: "epic e-0001", Lane: "achieved", Repos: []string{"o/gone"}},
	}}
	for _, apply := range []bool{false, true} {
		rep, err := a.Upgrade(apply)
		if err != nil {
			t.Fatal(err)
		}
		if got := rep.Stores[0].Dropped; !reflect.DeepEqual(got, want) {
			t.Errorf("apply=%v: dropped = %+v\nwant %+v", apply, got, want)
		}
		if got := rep.Stores[1].Dropped; got.ReposDeclared != 0 || got.ReposLost == nil || len(got.ReposLost) != 0 {
			t.Errorf("apply=%v: the archive holds no epic: dropped = %+v", apply, got)
		}
	}
}

// The open epics come first also on a board whose lane order starts with its
// closed lanes, and an epic in a lane the board does not name is open: after
// the lanes it has, before the closed ones.
func TestUpgradeListsTheOpenEpicsLosingReposFirst(t *testing.T) {
	const repos = `"repos":["o/gone"]`
	a := reposBoard(t, map[string]string{
		"e-0001": `"active":false,"closed":"2026-07-16T08:36:29Z",` + repos,
		"e-0002": `"lane":"nowhere","closed":null,` + repos,
		"e-0003": `"active":false,"closed":null,` + repos,
		"e-0004": `"active":true,"closed":null,` + repos,
	}, nil)
	writeStoreFile(t, a.Dir, "config.toml", `[epic.lanes]
order = ["dropped", "achieved", "active", "someday"]
default = "someday"
active = "active"
standing = ""
done = "achieved"
closed = ["achieved", "dropped"]
`)
	a, err := openAt(a.Dir)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := a.Upgrade(false)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range rep.Stores[0].Dropped.ReposLost {
		got = append(got, e.ID+" "+e.Lane)
	}
	if want := []string{"e-0004 active", "e-0003 someday", "e-0002 nowhere", "e-0001 dropped"}; !reflect.DeepEqual(got, want) {
		t.Errorf("repos_lost = %v, want %v", got, want)
	}
}

// A v13 board counted an active epic in the repos it declared, v14 in the
// repos of its unfinished tasks. The upgrade reports each repo that comes out
// over the limit, once, with every epic using it, and goes through: a repo two
// epics only declared, or one of them is finished with, is not over. lint
// names the same repos afterwards, and a board with nothing to convert
// reports none.
func TestUpgradeReportsTheReposOverTheActiveLimitAndGoesOn(t *testing.T) {
	const active = `"active":true,"closed":null,`
	a := reposBoard(t, map[string]string{
		"e-0001": active + `"repos":["o/a","o/both"]`,
		"e-0002": active + `"repos":["o/b","o/both"]`,
		"e-0003": active + `"repos":["o/c"]`,
		"e-0004": `"active":false,"closed":null,"repos":["o/x"]`,
	}, [][4]string{
		{"tasks", "e-0001", "ready", `["o/x"]`},
		{"tasks", "e-0001", "backlog", `["o/x","o/y","o/two"]`},
		{"tasks", "e-0002", "waiting", `["O/X"]`},
		{"tasks", "e-0002", "done", `["o/y"]`},
		{"tasks", "e-0003", "ready", `["o/x","o/two"]`},
		{"tasks", "e-0004", "ready", `["o/x"]`},
	})
	three := UpgradeActiveRepo{Repo: "O/X", Limit: 1, Epics: []string{"e-0001", "e-0002", "e-0003"}}
	two := UpgradeActiveRepo{Repo: "o/two", Limit: 1, Epics: []string{"e-0001", "e-0003"}}
	atTwo := three
	atTwo.Limit = 2
	if a.Cfg.EpicMaxActivePerRepo != 2 {
		t.Fatalf("the board's limit = %d, want the default 2", a.Cfg.EpicMaxActivePerRepo)
	}
	for _, c := range []struct {
		limit int
		want  []UpgradeActiveRepo
	}{{2, []UpgradeActiveRepo{atTwo}}, {0, []UpgradeActiveRepo{}}, {1, []UpgradeActiveRepo{three, two}}} {
		a.Cfg.EpicMaxActivePerRepo = c.limit
		rep, err := a.Upgrade(false)
		if err != nil || !reflect.DeepEqual(rep.ActiveOverLimit, c.want) {
			t.Errorf("limit %d: over the limit = %+v (%v), want %+v", c.limit, rep, err, c.want)
		}
	}
	rep, err := a.Upgrade(true)
	if err != nil || !rep.Applied || !reflect.DeepEqual(rep.ActiveOverLimit, []UpgradeActiveRepo{three, two}) {
		t.Fatalf("applied: %+v (%v), want it to go through and report the same repos", rep, err)
	}
	ps := problemsWithCode(mustLint(t, a), "epic-multi-active")
	if len(ps) != 1 || !strings.Contains(ps[0].Msg, "O/X 3 (e-0001, e-0002, e-0003), o/two 2 (e-0001, e-0003)") {
		t.Errorf("lint's epic-multi-active = %v, want the repos the upgrade named", ps)
	}
	if rep, err := a.Upgrade(false); err != nil || rep.ActiveOverLimit == nil || len(rep.ActiveOverLimit) != 0 {
		t.Errorf("a current board: %+v (%v), want an empty list", rep, err)
	}
}
