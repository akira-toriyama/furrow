package cli

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// `furrow reconcile` end to end: lint names it on the task it warns about, the
// command writes the one paragraph and reports it, the warning is gone, and a
// second run — like a task that never had a gap, or an unknown id — is a
// refusal that writes nothing.
func TestCLIReconcileAnswersTheGapLintReports(t *testing.T) {
	initStore(t)
	dep := addTask(t, "the slice")
	id := addTask(t, "waits on the slice")
	other := addTask(t, "waits on nothing")
	mustRun(t, "set", id, "--add-dep", dep)

	testClock = shiftedClock{2 * time.Second} // whole-second stamps: the close must land after the task's last write
	t.Cleanup(func() { testClock = nil })
	mustRun(t, "done", dep)

	out, _ := run(t, "lint")
	if want := "`furrow reconcile " + id + "`"; !strings.Contains(out, "reconcile-gap") || !strings.Contains(out, want) {
		t.Fatalf("lint does not name %s on the gap:\n%s", want, out)
	}

	// Nothing to reconcile, alone or beside a task that has a gap: exit 2,
	// the ids in details.no_gap, and the task with the gap is not written.
	fe, _ := runErr(t, "reconcile", id, other)
	if fe == nil || fe.Kind != core.KindValidation || fe.Code != core.CodeValidation {
		t.Fatalf("a batch with a task that has no gap = %+v, want a validation refusal", fe)
	}
	if got, _ := fe.Details.(map[string]any); !reflect.DeepEqual(got["no_gap"], []string{other}) {
		t.Errorf("details = %+v, want no_gap naming %s", fe.Details, other)
	}
	if fe, _ := runErr(t, "reconcile", id, "t-nope0"); fe == nil || fe.Kind != core.KindNotFound {
		t.Errorf("an unknown id = %+v, want not-found", fe)
	}
	if body := readBody(t, id); strings.Contains(body, "reconcile") {
		t.Fatalf("a refused reconcile wrote to the body:\n%s", body)
	}
	if fe, _ := runErr(t, "reconcile"); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "furrow reconcile <id>...") {
		t.Errorf("no id = %+v, want exit 2 with the usage line", fe)
	}

	out, code := run(t, "--json", "reconcile", id)
	if code != 0 {
		t.Fatalf("reconcile exit = %d:\n%s", code, out)
	}
	var envs []struct {
		Changed    []string `json:"changed"`
		Appended   string   `json:"appended"`
		Reconciled []struct {
			ID     string `json:"id"`
			Closed string `json:"closed"`
		} `json:"reconciled"`
		Before struct {
			Updated string `json:"updated"`
		} `json:"before"`
		After struct {
			ID      string `json:"id"`
			Updated string `json:"updated"`
		} `json:"after"`
	}
	if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 {
		t.Fatalf("reconcile --json is not a one-element array: %v\n%s", err, out)
	}
	env := envs[0]
	line := regexp.MustCompile(`^\d{4}-\d{2}-\d{2} reconcile: \[\[` + dep + `\]\] closed \d{4}-\d{2}-\d{2} — this task is unchanged\.$`)
	if !line.MatchString(env.Appended) {
		t.Errorf("appended = %q, want the reconcile paragraph naming %s", env.Appended, dep)
	}
	if len(env.Reconciled) != 1 || env.Reconciled[0].ID != dep {
		t.Errorf("reconciled = %+v, want the one dep %s", env.Reconciled, dep)
	} else if _, err := time.Parse(time.RFC3339, env.Reconciled[0].Closed); err != nil || !strings.HasSuffix(env.Reconciled[0].Closed, "Z") {
		t.Errorf("reconciled[0].closed = %q, want RFC 3339 UTC", env.Reconciled[0].Closed)
	}
	if env.After.ID != id || env.After.Updated == env.Before.Updated {
		t.Errorf("updated did not advance on %s: before %q, after %q", id, env.Before.Updated, env.After.Updated)
	}
	if body := readBody(t, id); body != "# waits on the slice\n\n"+env.Appended+"\n" {
		t.Errorf("body =\n%q\nwant the title and the appended paragraph", body)
	}

	if out, code := run(t, "lint"); code != 0 || strings.Contains(out, "reconcile-gap") {
		t.Errorf("the gap survived the reconcile (exit %d):\n%s", code, out)
	}
	if fe, _ := runErr(t, "reconcile", id); fe == nil || fe.Kind != core.KindValidation {
		t.Errorf("a second reconcile = %+v, want the no-gap refusal", fe)
	}
	if body := readBody(t, id); strings.Count(body, "reconcile:") != 1 {
		t.Errorf("the body holds the paragraph %d times, want once:\n%s", strings.Count(body, "reconcile:"), body)
	}
}

// The human line names the deps the body got, without the body's link
// brackets.
func TestCLIReconcileHumanLineNamesTheDeps(t *testing.T) {
	initStore(t)
	dep := addTask(t, "the slice")
	id := addTask(t, "waits on the slice")
	mustRun(t, "set", id, "--add-dep", dep)
	testClock = shiftedClock{2 * time.Second}
	t.Cleanup(func() { testClock = nil })
	mustRun(t, "done", dep)

	out := mustRun(t, "reconcile", id)
	want := regexp.MustCompile(`^reconciled ` + id + `  waits on the slice  \(` + dep + ` closed \d{4}-\d{2}-\d{2}\)\n$`)
	if !want.MatchString(out) {
		t.Errorf("human line = %q, want %s", out, want)
	}
}
