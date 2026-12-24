package cli

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// set --add-repo/--rm-repo: the repos-field mirror of the label pair (t-41hg —
// labels and epic could bulk-edit through set while repos alone needed one
// call per task). Bulk attach in one write, strict resolution,
// and removing the last repo leaves a first-class draft.
func TestSetAddRmRepos(t *testing.T) {
	initStore(t)
	t1 := addTask(t, "one", "-r", "owner/app")
	t2 := addTask(t, "two")

	// Bulk attach across several ids — one all-or-nothing write.
	if out, code := run(t, "set", t1, t2, "--add-repo", "owner/lib"); code != 0 {
		t.Fatalf("bulk add-repo: exit %d\n%s", code, out)
	}
	for _, id := range []string{t1, t2} {
		if out, _ := run(t, "show", id, "--json"); !strings.Contains(out, "owner/lib") {
			t.Errorf("%s missing the attached repo: %s", id, out)
		}
	}

	// Short-name detach resolves against the board's repo universe.
	if out, code := run(t, "set", t1, "--rm-repo", "app"); code != 0 {
		t.Fatalf("short-name rm: exit %d\n%s", code, out)
	}
	if out, _ := run(t, "show", t1, "--json"); strings.Contains(out, "owner/app") {
		t.Errorf("short-name --rm-repo did not detach owner/app: %s", out)
	}

	if _, code := run(t, "set", t1, "--rm-repo", "owner/lib"); code != 0 {
		t.Fatal("removing the last repo must succeed")
	}
	if out, _ := run(t, "ls", "-q", "is:draft", "--all-repos"); !strings.Contains(out, t1) {
		t.Errorf("a task stripped of every repo must list as a draft:\n%s", out)
	}
}

// The guards: a blank value is exit 2 (never a silent no-op), and a short name
// resolving to nothing is exit 2 (never a silent new repo).
func TestSetRepoGuards(t *testing.T) {
	initStore(t)
	id := addTask(t, "guarded", "-r", "owner/app")

	if fe, _ := runErr(t, "set", id, "--add-repo", ""); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("blank --add-repo = %+v, want exit 2", fe)
	}
	if fe, _ := runErr(t, "set", id, "--add-repo", "nosuchshortname"); fe == nil || fe.Code != core.CodeValidation {
		t.Errorf("unresolvable short name = %+v, want exit 2", fe)
	}
}

// Two spellings of one repo are one repo: an add or a set that names both keeps
// one, whether or not the board already knows it.
func TestTwoSpellingsOfARepoLandOnce(t *testing.T) {
	initStore(t)
	repos := func(id string) []string { return showRepos(t, id) }
	fresh := addTask(t, "fresh", "-r", "o/a", "-r", "O/A")
	if got := repos(fresh); !slices.Equal(got, []string{"o/a"}) {
		t.Errorf("add -r o/a -r O/A = %v, want [o/a]", got)
	}
	set := addTask(t, "set", "--draft")
	mustRun(t, "set", set, "--add-repo", "p/b", "--add-repo", "P/B")
	if got := repos(set); !slices.Equal(got, []string{"p/b"}) {
		t.Errorf("set --add-repo p/b --add-repo P/B = %v, want [p/b]", got)
	}
}

// A board that already holds a repo in two spellings (a hand edit, a merge)
// reads as one repo and can be mended: every argument that names it was
// repo-ambiguous, the full name included, and so was the --rm-repo that would
// have fixed it.
func TestARepoInTwoSpellingsStaysUsable(t *testing.T) {
	initStore(t)
	both := addTask(t, "both", "-r", "o/a")
	other := addTask(t, "other", "-r", "o/a")
	respell := func() {
		editShard(t, filepath.Join("tasks", both+".json"), func(m map[string]any) { m["repos"] = []any{"O/A", "o/a"} })
	}
	respell()

	for _, arg := range []string{"O/A", "o/a", "o/A", "a"} {
		if out := mustRun(t, "ls", "-r", arg); !strings.Contains(out, both) || !strings.Contains(out, other) {
			t.Errorf("ls -r %s must list the tasks of either spelling:\n%s", arg, out)
		}
	}
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"--rm-repo", "O/A"}, []string{"o/a"}}, // the spelling named goes, the other stays
		{[]string{"--rm-repo", "o/a"}, []string{"O/A"}},
		{[]string{"--rm-repo", "a"}, []string{}}, // the repo named goes
		{[]string{"--add-repo", "o/A"}, []string{"O/A", "o/a"}},
	} {
		respell()
		mustRun(t, append([]string{"set", both}, c.args...)...)
		if got := showRepos(t, both); !slices.Equal(got, c.want) {
			t.Errorf("set %v on [O/A o/a] = %v, want %v", c.args, got, c.want)
		}
	}
	// A task that holds the other spelling holds the repo.
	respell()
	mustRun(t, "set", other, "--rm-repo", "O/A")
	if got := showRepos(t, other); len(got) != 0 {
		t.Errorf("set --rm-repo O/A on [o/a] = %v, want none", got)
	}
	// So does a scope in a third spelling: the task it selects is not also counted as left out.
	mustRun(t, "config", "set", "default_repo", "o/A")
	if so, se := mustSplit(t, "done", "-q", "both"); !strings.Contains(so, both) || strings.Contains(se, "outside") {
		t.Errorf("done -q both under o/A: want %s selected and nothing left out, got:\n%s%s", both, se, so)
	}
}

func showRepos(t *testing.T, id string) []string {
	t.Helper()
	var row struct {
		Repos []string `json:"repos"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "show", id, "--json", "--no-body")), &row); err != nil {
		t.Fatal(err)
	}
	return row.Repos
}
