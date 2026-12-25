package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The one-step way to file a wish for another repo: `add -r <repo>
// --assignee-repo <repo>` from any checkout. The task belongs to that repo
// and is that repo's to work, so its `next` lists it and this checkout's does
// not, and nothing was derived, so nothing is noted. Without the flag the
// checkout is still made the assignee and says so.
func TestCLIAddAssigneeRepoFilesAWishForAnotherRepo(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "default_repo", "me/here")

	type added struct {
		ID           string   `json:"id"`
		Repos        []string `json:"repos"`
		AssigneeRepo string   `json:"assignee_repo"`
	}
	add := func(stdin string, args ...string) ([]added, string) {
		t.Helper()
		stdout, stderr, code := runSplitIn(t, stdin, append([]string{"--json", "add"}, args...)...)
		if code != 0 {
			t.Fatalf("add %v exit %d:\n%s%s", args, code, stdout, stderr)
		}
		var many []added
		if json.Unmarshal([]byte(stdout), &many) != nil {
			var one added
			if err := json.Unmarshal([]byte(stdout), &one); err != nil {
				t.Fatalf("add %v: %v\n%s", args, err, stdout)
			}
			many = []added{one}
		}
		return many, stderr
	}
	const note = "delegated to me/here"
	const anyNote = "task(s) delegated to"

	got, stderr := add("", "expose the exit code", "--lane", "ready", "-r", "o/lib", "--assignee-repo", "o/lib")
	wish := got[0]
	if !slices.Equal(wish.Repos, []string{"o/lib"}) || wish.AssigneeRepo != "o/lib" {
		t.Fatalf("add -r o/lib --assignee-repo o/lib = repos %v, assignee %q; want [o/lib] worked by o/lib", wish.Repos, wish.AssigneeRepo)
	}
	if strings.Contains(stderr, anyNote) {
		t.Errorf("the assignee was typed, not derived, so nothing is noted:\n%s", stderr)
	}
	if ids := nextIDs(t, "-r", "o/lib"); !slices.Equal(ids, []string{wish.ID}) {
		t.Errorf("next -r o/lib = %v, want the wish %s", ids, wish.ID)
	}
	if ids := nextIDs(t); slices.Contains(ids, wish.ID) {
		t.Errorf("next in me/here = %v: the wish is o/lib's to work", ids)
	}

	// Typing the checkout's own repo is still typing it: the same value the
	// derivation would give, and no note.
	got, stderr = add("", "mine, said so", "-r", "o/lib", "--assignee-repo", "me/here")
	if got[0].AssigneeRepo != "me/here" || strings.Contains(stderr, anyNote) {
		t.Errorf("add -r o/lib --assignee-repo me/here = assignee %q; want me/here and no note:\n%s", got[0].AssigneeRepo, stderr)
	}

	// The flag absent: the checkout works what it filed, and says so with both
	// ways out.
	got, stderr = add("", "mine to carry out", "--lane", "ready", "-r", "o/lib")
	if got[0].AssigneeRepo != "me/here" {
		t.Errorf("add -r o/lib = assignee %q, want the checkout me/here", got[0].AssigneeRepo)
	}
	for _, w := range []string{"note: 1 task(s) " + note, "`--assignee-repo <repo>` on add", "--clear-assignee-repo"} {
		if !strings.Contains(stderr, w) {
			t.Errorf("the derived assignee's note must carry %q:\n%s", w, stderr)
		}
	}

	// --batch with the flag: it is shared by every line that names none.
	got, stderr = add(titleLines(t, "one", "two"), "--batch", "-", "-r", "o/lib", "--assignee-repo", "lib")
	if len(got) != 2 || got[0].AssigneeRepo != "o/lib" || got[1].AssigneeRepo != "o/lib" {
		t.Errorf("add --batch - --assignee-repo lib = %+v, want both worked by o/lib", got)
	}
	if strings.Contains(stderr, anyNote) {
		t.Errorf("--batch with the flag derived nothing:\n%s", stderr)
	}

	// --batch: the line's field replaces the flag's value, a line with neither
	// has the checkout derived, and the note counts those lines alone.
	batch := `{"title":"by the line","repos":["o/lib"],"assignee_repo":"o/lib"}` + "\n" +
		`{"title":"derived","repos":["o/lib"]}` + "\n" +
		`{"title":"typed as the checkout","repos":["o/lib"],"assignee_repo":"me/here"}` + "\n"
	got, stderr = add(batch, "--batch", "-")
	if len(got) != 3 || got[0].AssigneeRepo != "o/lib" || got[1].AssigneeRepo != "me/here" || got[2].AssigneeRepo != "me/here" {
		t.Errorf("add --batch = %+v, want o/lib by the line, me/here derived, me/here typed", got)
	}
	if !strings.Contains(stderr, "note: 1 task(s) "+note) {
		t.Errorf("--batch: the note counts the one derived line:\n%s", stderr)
	}
	batch = `{"title":"line over flag","repos":["o/lib"],"assignee_repo":"o/lib"}` + "\n" +
		`{"title":"the flag","repos":["o/lib"]}` + "\n"
	got, stderr = add(batch, "--batch", "-", "--assignee-repo", "o/tools")
	if len(got) != 2 || got[0].AssigneeRepo != "o/lib" || got[1].AssigneeRepo != "o/tools" {
		t.Errorf("add --batch --assignee-repo o/tools = %+v, want the line's o/lib, then the flag's o/tools", got)
	}
	if strings.Contains(stderr, anyNote) {
		t.Errorf("every line named its assignee, so nothing is noted:\n%s", stderr)
	}
}

// An empty value is a caller's unset variable, never "no assignee": exit 2 on
// the flag and on the batch field, with nothing written.
func TestCLIAddAssigneeRepoRefusesAnEmptyOrUnknownValue(t *testing.T) {
	initStore(t)
	mustRun(t, "config", "set", "default_repo", "me/here")

	fe, _ := runErr(t, "add", "x", "--assignee-repo", "")
	if exitOf(fe) != 2 || !strings.Contains(fe.Msg, "--assignee-repo") {
		t.Errorf("add --assignee-repo '' = %v, want exit 2 naming the flag", fe)
	}
	fe, _ = runErrIn(t, `{"title":"x","assignee_repo":""}`+"\n", "add", "--batch", "-")
	if exitOf(fe) != 2 || !strings.Contains(fe.Msg, `"assignee_repo" is empty`) {
		t.Errorf("a batch line with an empty assignee_repo = %v, want exit 2 naming the field", fe)
	}
	fe, _ = runErr(t, "add", "x", "--assignee-repo", "nowhere")
	if exitOf(fe) != 2 || fe.Kind != core.KindRepoUnknown {
		t.Errorf("add --assignee-repo nowhere = %v, want exit 2 with kind %s, as set gives", fe, core.KindRepoUnknown)
	}
	if out := mustRun(t, "ls", "--all-repos"); !strings.Contains(out, "(no tasks)") {
		t.Errorf("a refused add wrote a task:\n%s", out)
	}
}

// add's help states the flag's rule beside the derivation it replaces.
func TestAddHelpStatesTheAssigneeRepoFlag(t *testing.T) {
	help := strings.Join(strings.Fields(mustRun(t, "add", "--help")), " ")
	for _, w := range []string{
		"--assignee-repo <repo> names the repo that works the task yourself",
		"replaces that derivation",
		"`-r <repo> --assignee-repo <repo>` files a wish for another repo to act on",
		"draft, assignee_repo, epic",
	} {
		if !strings.Contains(help, w) {
			t.Errorf("add --help must state %q", w)
		}
	}
}
