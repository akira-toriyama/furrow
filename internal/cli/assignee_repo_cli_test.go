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

// A task belongs to its `repos` and is WORKED by its assignee repo, and the
// two are separate facts: `set --assignee-repo` names the worker without
// moving where the task belongs, the shard, the write's envelope, `show` and
// an `ls` row carry it as `assignee_repo`, `-q assignee-repo:` /
// `has:assignee-repo` / `is:delegated` select by it, and
// `--clear-assignee-repo` takes the key away again.
func TestAssigneeRepoRoundTripsThroughTheCLI(t *testing.T) {
	initStore(t)
	root := os.Getenv(app.EnvDir)
	id := addTask(t, "fix the board", "-r", "o/home")
	other := addTask(t, "its own work", "-r", "o/home")

	ids := func(args ...string) []string {
		t.Helper()
		var rows []struct {
			ID string `json:"id"`
		}
		out := mustRun(t, append([]string{"--json", "ls", "--all-repos"}, args...)...)
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		got := make([]string, len(rows))
		for i := range rows {
			got[i] = rows[i].ID
		}
		return got
	}
	shown := func() map[string]any {
		t.Helper()
		var v map[string]any
		if err := json.Unmarshal([]byte(mustRun(t, "--json", "show", id)), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	shard := func() string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, "tasks", id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	if got, has := shown()["assignee_repo"]; !has || got != nil {
		t.Fatalf("a task nobody was named for: assignee_repo = %v (there: %v), want null", got, has)
	}

	// The write: the envelope's task carries the field, and so does the shard.
	var envs []struct {
		Task struct {
			AssigneeRepo string   `json:"assignee_repo"`
			Repos        []string `json:"repos"`
		} `json:"after"`
		Changed []string `json:"changed"`
	}
	out := mustRun(t, "--json", "set", id, "--assignee-repo", "o/worker")
	if err := json.Unmarshal([]byte(out), &envs); err != nil {
		t.Fatalf("set --json: %v\n%s", err, out)
	}
	if len(envs) != 1 || envs[0].Task.AssigneeRepo != "o/worker" || !slices.Equal(envs[0].Task.Repos, []string{"o/home"}) ||
		!slices.Equal(envs[0].Changed, []string{"assignee_repo"}) {
		t.Errorf("set's envelope = %s; want after.assignee_repo o/worker, repos untouched and changed [assignee_repo]", out)
	}
	if row := mustRun(t, "--json", "ls", "--all-repos", "-q", "id:"+id); !strings.Contains(row, `"assignee_repo": "o/worker"`) {
		t.Errorf("the ls row does not carry the assignee:\n%s", row)
	}
	if !strings.Contains(shard(), `"assignee_repo": "o/worker"`) {
		t.Errorf("the shard does not store the assignee:\n%s", shard())
	}
	if got := shown()["assignee_repo"]; got != "o/worker" {
		t.Errorf("show --json assignee_repo = %v, want o/worker", got)
	}
	if human := mustRun(t, "show", id); !strings.Contains(human, "assignee-repo: o/worker\n") {
		t.Errorf("show does not print the assignee:\n%s", human)
	}

	// The reads. A short name resolves as -r resolves it.
	for _, q := range []string{"assignee-repo:o/worker", "assignee-repo:worker", "has:assignee-repo", "is:delegated"} {
		if got := ids("-q", q); !slices.Equal(got, []string{id}) {
			t.Errorf("ls -q %q = %v, want only %s", q, got, id)
		}
	}
	if got := ids("-q", "no:assignee-repo"); !slices.Equal(got, []string{other}) {
		t.Errorf("ls -q no:assignee-repo = %v, want only %s", got, other)
	}

	// A selection writes it too, previewed until --yes.
	if out := mustRun(t, "set", "-q", "no:assignee-repo", "--all-repos", "--assignee-repo", "worker"); !strings.Contains(out, "would set 1 task") {
		t.Errorf("the selection did not preview:\n%s", out)
	}
	if got := ids("-q", "has:assignee-repo"); len(got) != 1 {
		t.Errorf("a preview wrote: %v carry an assignee", got)
	}
	mustRun(t, "set", "-q", "no:assignee-repo", "--all-repos", "--assignee-repo", "worker", "--yes")
	if got := ids("-q", "assignee-repo:worker"); len(got) != 2 {
		t.Errorf("after the selection's --yes %v are worked by o/worker, want both tasks", got)
	}
	mustRun(t, "set", other, "--clear-assignee-repo")

	// The clear: the key leaves the shard, and every read says null.
	mustRun(t, "set", id, "--clear-assignee-repo")
	if strings.Contains(shard(), "assignee_repo") {
		t.Errorf("--clear-assignee-repo left the key in the shard:\n%s", shard())
	}
	if got, has := shown()["assignee_repo"]; !has || got != nil {
		t.Errorf("after the clear show --json has assignee_repo = %v (there: %v), want null", got, has)
	}
	if got := ids("-q", "is:delegated"); len(got) != 0 {
		t.Errorf("after the clear %v are still delegated", got)
	}
}

// What `set` refuses about the flag, each exit 2 with a remedy in the message.
func TestSetAssigneeRepoFlagRefusals(t *testing.T) {
	initStore(t)
	id := addTask(t, "a task", "-r", "o/home")
	for _, c := range []struct {
		args []string
		kind string
		say  string
	}{
		{[]string{"set", id, "--assignee-repo", "o/x", "--clear-assignee-repo"}, core.KindValidation, "clear-assignee-repo"},
		{[]string{"set", id, "--assignee-repo", ""}, core.KindValidation, "--clear-assignee-repo"},
		{[]string{"set", id, "--assignee-repo", "nosuch"}, core.KindRepoUnknown, "owner/repo"},
		{[]string{"set", "-q", "repo:home", "--assignee-repo", "nosuch"}, core.KindRepoUnknown, "owner/repo"},
		{[]string{"ls", "-q", "assignee-repo:nosuch"}, core.KindRepoUnknown, "owner/repo"},
	} {
		fe, _ := runErr(t, c.args...)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != c.kind || !strings.Contains(fe.Msg, c.say) {
			t.Errorf("%v: err = %+v, want exit 2 kind %s naming %q", c.args, fe, c.kind, c.say)
		}
	}
	if out := mustRun(t, "--json", "ls", "--all-repos", "-q", "has:assignee-repo"); strings.TrimSpace(out) != "[]" {
		t.Errorf("a refused write named a worker:\n%s", out)
	}
}
