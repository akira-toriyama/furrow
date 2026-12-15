package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// as names the writer for the commands that follow (FURROW_AS); "" unsets it.
func as(t *testing.T, name string) {
	t.Helper()
	t.Setenv(app.EnvAs, name)
}

// claimEnvelope is the part of a claim write's --json a test reads.
type claimEnvelope struct {
	Before struct {
		Claim *core.Claim `json:"claim"`
	} `json:"before"`
	After struct {
		Lane  string      `json:"lane"`
		Claim *core.Claim `json:"claim"`
	} `json:"after"`
	Changed []string `json:"changed"`
}

func parseClaimEnvelope(t *testing.T, stdout string) claimEnvelope {
	t.Helper()
	// The batch writes (move, done) answer with an array of envelopes; a
	// test here always names one task.
	if strings.HasPrefix(strings.TrimSpace(stdout), "[") {
		var envs []claimEnvelope
		if err := json.Unmarshal([]byte(stdout), &envs); err != nil || len(envs) != 1 {
			t.Fatalf("not one mutation envelope: %v\n%s", err, stdout)
		}
		return envs[0]
	}
	var env claimEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("not a mutation envelope: %v\n%s", err, stdout)
	}
	return env
}

// backdateClaim hand-edits id's shard so its claim ran out long ago — the
// CLI runs on the wall clock, and a test cannot wait 24 hours.
func backdateClaim(t *testing.T, id string) {
	t.Helper()
	path := filepath.Join(os.Getenv(app.EnvDir), "tasks", id+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := regexp.MustCompile(`"until": "[^"]+"`).ReplaceAll(raw, []byte(`"until": "2020-01-01T00:00:00Z"`))
	if string(edited) == string(raw) {
		t.Fatalf("%s carries no claim to backdate:\n%s", id, raw)
	}
	if err := os.WriteFile(path, edited, 0o600); err != nil {
		t.Fatal(err)
	}
}

func shardText(t *testing.T, id string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(os.Getenv(app.EnvDir), "tasks", id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The whole walk in the shape a session meets it: claim, a second name
// refused, a write by that name let through and told, release.
func TestCLIClaimThenReleaseInHumanMode(t *testing.T) {
	initStore(t)
	id := addTask(t, "claimed work", "--lane", "ready")

	as(t, "thread-7")
	stdout, stderr := mustSplit(t, "claim", id)
	if !strings.HasPrefix(stdout, "claimed "+id+"  claimed work") || !strings.Contains(stdout, "until ") {
		t.Errorf("claim line = %q", stdout)
	}
	if stderr != "" {
		t.Errorf("a first claim has nothing to disclose, stderr = %q", stderr)
	}

	as(t, "thread-9")
	fe, _, stderr := execCLI(t, "", "claim", id)
	if fe == nil || fe.Kind != core.KindClaimHeld || exitOf(fe) != 2 {
		t.Fatalf("second name: err = %+v, want exit 2 %s", fe, core.KindClaimHeld)
	}
	details := mustJSON(fe.Details)
	var held struct {
		Claim struct {
			By    string    `json:"by"`
			Until time.Time `json:"until"`
		} `json:"claim"`
	}
	if err := json.Unmarshal(details, &held); err != nil || held.Claim.By != "thread-7" || held.Claim.Until.IsZero() {
		t.Errorf("details = %s, want claim {by, until}", details)
	}
	if strings.Contains(stderr, "note:") {
		t.Errorf("the refusal is the whole answer, stderr = %q", stderr)
	}

	stdout, stderr = mustSplit(t, "note", id, "looked at it")
	want := "note: " + id + " is claimed by thread-7 until " + held.Claim.Until.UTC().Format(time.RFC3339) + " — the write went through\n"
	if stderr != want {
		t.Errorf("a write to a held task: stderr = %q, want %q", stderr, want)
	}
	if strings.Contains(stdout, "is claimed by") {
		t.Errorf("the holder note leaked into stdout: %q", stdout)
	}

	stdout, stderr = mustSplit(t, "release", id)
	if want := "released " + id + "  claimed work  was claimed by thread-7\n"; stdout != want {
		t.Errorf("release line = %q, want %q", stdout, want)
	}
	if strings.Contains(stderr, "is claimed by") {
		t.Errorf("a release names the holder in its own line, stderr = %q", stderr)
	}
	if strings.Contains(shardText(t, id), `"claim"`) {
		t.Error("the released claim is still in the shard")
	}

	stdout = mustRun(t, "release", id)
	if !strings.HasPrefix(stdout, "unchanged "+id) || !strings.Contains(stdout, "not claimed") {
		t.Errorf("release with nothing to release = %q", stdout)
	}
}

// Without a name — or with one that is not one word — the two commands are
// exit 2 under their own kind, and every other command runs as before.
func TestCLIClaimNeedsFurrowAs(t *testing.T) {
	initStore(t)
	id := addTask(t, "work", "--lane", "ready")
	for _, name := range []string{"", "two words"} {
		as(t, name)
		for _, verb := range []string{"claim", "release"} {
			fe, stdout := runErr(t, verb, id)
			if fe == nil || fe.Kind != core.KindClaimUnnamed || exitOf(fe) != 2 || fe.Retryable {
				t.Fatalf("%s as %q: err = %+v, want exit 2 %s", verb, name, fe, core.KindClaimUnnamed)
			}
			if details, _ := fe.Details.(map[string]any); details["env"] != app.EnvAs {
				t.Errorf("%s as %q: details = %v, want env=%s", verb, name, fe.Details, app.EnvAs)
			}
			if stdout != "" {
				t.Errorf("%s as %q printed %q on a refusal", verb, name, stdout)
			}
		}
		mustRun(t, "move", id, "in-progress")
		mustRun(t, "move", id, "ready")
	}
	if strings.Contains(shardText(t, id), `"claim"`) {
		t.Error("an unnamed claim was written")
	}
}

// --json is the mutation envelope every write answers with: the claim in
// `after`, the claim a write met in `before`, and `changed` naming the field.
func TestCLIClaimJSONIsTheMutationEnvelope(t *testing.T) {
	initStore(t)
	id := addTask(t, "work", "--lane", "ready")

	as(t, "X")
	env := parseClaimEnvelope(t, mustRun(t, "--json", "claim", id))
	if env.Before.Claim != nil || env.After.Claim == nil || env.After.Claim.By != "X" {
		t.Fatalf("claim: before=%+v after=%+v", env.Before.Claim, env.After.Claim)
	}
	if left := time.Until(env.After.Claim.Until); left > core.ClaimTTL || left < core.ClaimTTL-time.Minute {
		t.Errorf("until is %v away, want %v", left, core.ClaimTTL)
	}
	if !slices.Contains(env.Changed, "claim") {
		t.Errorf("changed = %v, want claim named", env.Changed)
	}

	// A write by another name: the holder is in `before`, and stays in `after`.
	as(t, "Y")
	stdout, stderr := mustSplit(t, "--json", "move", id, "in-progress")
	env = parseClaimEnvelope(t, stdout)
	if env.Before.Claim == nil || env.Before.Claim.By != "X" || env.After.Claim == nil || env.After.Claim.By != "X" {
		t.Errorf("move by Y: before=%+v after=%+v, want X's claim in both", env.Before.Claim, env.After.Claim)
	}
	if slices.Contains(env.Changed, "claim") {
		t.Errorf("a move changed the claim: %v", env.Changed)
	}
	if !strings.Contains(stderr, "note: "+id+" is claimed by X until ") {
		t.Errorf("stderr = %q, want the holder note beside the JSON", stderr)
	}

	// A close ends the claim: `after` shows no holder and `changed` says so,
	// while the shard keeps the claim as it was written.
	stdout = mustRun(t, "--json", "done", id)
	env = parseClaimEnvelope(t, stdout)
	if env.Before.Claim == nil || env.After.Claim != nil || !slices.Contains(env.Changed, "claim") {
		t.Errorf("done: before=%+v after=%+v changed=%v", env.Before.Claim, env.After.Claim, env.Changed)
	}
	if !strings.Contains(shardText(t, id), `"by": "X"`) {
		t.Error("the close rewrote the claim in the shard")
	}

	// Reopened inside the deadline, the task is X's again.
	env = parseClaimEnvelope(t, mustRun(t, "--json", "move", id, "ready"))
	if env.After.Claim == nil || env.After.Claim.By != "X" || !slices.Contains(env.Changed, "claim") {
		t.Errorf("reopen: after=%+v changed=%v", env.After.Claim, env.Changed)
	}

	env = parseClaimEnvelope(t, mustRun(t, "--json", "release", id))
	if env.Before.Claim == nil || env.Before.Claim.By != "X" || env.After.Claim != nil || !slices.Equal(env.Changed, []string{"claim"}) {
		t.Errorf("release: before=%+v after=%+v changed=%v", env.Before.Claim, env.After.Claim, env.Changed)
	}
	env = parseClaimEnvelope(t, mustRun(t, "--json", "release", id))
	if len(env.Changed) != 0 {
		t.Errorf("a release with nothing to release changed %v", env.Changed)
	}
}

// A claim past its deadline holds nothing: any name takes the task, and until
// then no write touches the stale field.
func TestCLIAnExpiredClaimIsReplacedNotRefused(t *testing.T) {
	initStore(t)
	id := addTask(t, "work", "--lane", "ready")
	as(t, "X")
	mustRun(t, "claim", id)
	backdateClaim(t, id)

	as(t, "Y")
	_, stderr := mustSplit(t, "note", id, "passing by")
	if strings.Contains(stderr, "is claimed by") {
		t.Errorf("nobody holds the task, stderr = %q", stderr)
	}
	if !strings.Contains(shardText(t, id), `"until": "2020-01-01T00:00:00Z"`) {
		t.Errorf("a note rewrote the expired claim:\n%s", shardText(t, id))
	}
	env := parseClaimEnvelope(t, mustRun(t, "--json", "claim", id))
	if env.Before.Claim != nil || env.After.Claim == nil || env.After.Claim.By != "Y" {
		t.Errorf("claim over an expired one: before=%+v after=%+v", env.Before.Claim, env.After.Claim)
	}
}

// A closed task takes no claim, and says why.
func TestCLIClaimRefusesAClosedTask(t *testing.T) {
	initStore(t)
	id := addTask(t, "work", "--lane", "ready")
	mustRun(t, "done", id)
	as(t, "X")
	fe, _ := runErr(t, "claim", id)
	if fe == nil || exitOf(fe) != 2 || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, "closed") {
		t.Fatalf("err = %+v, want a validation refusal naming the closed task", fe)
	}
}

// What a reader sees under `claim` is who holds the task NOW: no JSON read
// shows a claim that ran out or one on a closed task, so no reader has to
// compare `until` with its own clock or look the lane up.
func TestCLINoReadShowsAClaimThatDoesNotHold(t *testing.T) {
	initStore(t)
	mustRun(t, "epic", "add", "epic")
	held := addTask(t, "held", "--lane", "ready", "-e", "epic")
	expired := addTask(t, "expired", "--lane", "ready", "-e", "epic")
	closed := addTask(t, "closed", "--lane", "ready", "-e", "epic")
	as(t, "X")
	for _, id := range []string{held, expired, closed} {
		mustRun(t, "claim", id)
	}
	backdateClaim(t, expired)
	as(t, "")
	mustRun(t, "done", closed)

	holders := func(stdout string) map[string]string {
		t.Helper()
		var v any
		if err := json.Unmarshal([]byte(stdout), &v); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, stdout)
		}
		got := map[string]string{}
		var walk func(any)
		walk = func(n any) {
			switch n := n.(type) {
			case map[string]any:
				if c, ok := n["claim"].(map[string]any); ok {
					id, _ := n["id"].(string)
					got[id], _ = c["by"].(string)
				}
				for _, child := range n {
					walk(child)
				}
			case []any:
				for _, child := range n {
					walk(child)
				}
			}
		}
		walk(v)
		return got
	}
	for _, args := range [][]string{
		{"show", held}, {"show", expired}, {"show", closed},
		{"ls"}, {"ls", "--all"}, {"ls", "--tree"},
		{"next", "-n", "5"}, {"brief"}, {"search", "e"},
		{"epic", "show", "epic"}, {"revisit"},
	} {
		stdout := mustRun(t, append([]string{"--json"}, args...)...)
		for id, by := range holders(stdout) {
			if id != held || by != "X" {
				t.Errorf("%v shows %s claimed by %q — only %s is held", args, id, by, held)
			}
		}
	}
	// The one task that IS held shows its holder where the task is printed.
	for _, args := range [][]string{{"show", held}, {"ls"}} {
		if got := holders(mustRun(t, append([]string{"--json"}, args...)...)); got[held] != "X" {
			t.Errorf("%v does not show %s's holder: %v", args, held, got)
		}
	}
}

// The two refusals are members of the closed kind vocabulary a caller
// branches on.
func TestVocabNamesTheClaimKinds(t *testing.T) {
	stdout := mustRun(t, "vocab", "error-kinds")
	for _, kind := range []string{core.KindClaimHeld, core.KindClaimUnnamed} {
		if !slices.Contains(strings.Fields(stdout), kind) {
			t.Errorf("vocab error-kinds does not list %s:\n%s", kind, stdout)
		}
	}
}

// claimClones is one task on a shared board in two clones (closeBoards),
// claimed through the real CLI under the test clock.
func claimClones(t *testing.T) (c *closeBoards, id string) {
	t.Helper()
	c = newCloseBoards(t)
	c.on(c.a)
	id = addTask(t, "shared work", "--lane", "ready")
	mustRun(t, "sync")
	c.on(c.b)
	mustRun(t, "sync")
	return c, id
}

func (c *closeBoards) claimOn(dir, name, id string) {
	c.t.Helper()
	c.on(dir)
	as(c.t, name)
	mustRun(c.t, "claim", id)
}

// Two machines claim one task. The second to sync merges, keeps the earlier
// claim and pushes; its own sync says which claim it lost, as a line and in
// claims_lost.
func TestCLISyncTellsTheLoserOfAClaimMerge(t *testing.T) {
	for _, mode := range []string{"human", "json"} {
		t.Run(mode, func(t *testing.T) {
			c, id := claimClones(t)
			c.claimOn(c.a, "X", id)
			xUntil := c.now.Add(core.ClaimTTL).Format(time.RFC3339)
			mustRun(t, "sync")
			c.claimOn(c.b, "Y", id)
			if mode == "json" {
				var prog struct {
					Pushed     bool `json:"pushed"`
					ClaimsLost []struct {
						ID    string     `json:"id"`
						Claim core.Claim `json:"claim"`
						Lost  core.Claim `json:"lost"`
					} `json:"claims_lost"`
				}
				if err := json.Unmarshal([]byte(mustRun(t, "--json", "sync")), &prog); err != nil {
					t.Fatal(err)
				}
				if !prog.Pushed || len(prog.ClaimsLost) != 1 || prog.ClaimsLost[0].ID != id ||
					prog.ClaimsLost[0].Claim.By != "X" || prog.ClaimsLost[0].Lost.By != "Y" {
					t.Errorf("sync --json = %+v, want pushed with Y's claim lost to X's", prog)
				}
				return
			}
			stdout := mustRun(t, "sync")
			want := "claim lost: " + id + " keeps X's claim (until " + xUntil + ") — Y's claim was dropped for it\n"
			if !strings.Contains(stdout, want) {
				t.Errorf("sync printed:\n%s\nwant the line %q", stdout, want)
			}
			if got := mustRun(t, "--json", "show", id); !strings.Contains(got, `"by": "X"`) {
				t.Errorf("after the merge the task is not X's:\n%s", got)
			}
		})
	}
}

// The loser hears whichever machine ran the merge. Here Y pushed first and X,
// who claimed earlier, syncs second: X's machine merges and keeps X's claim,
// and it is Y's NEXT sync — a plain pull, nothing to merge — that says so.
func TestCLISyncTellsALoserWhoPushedFirst(t *testing.T) {
	c, id := claimClones(t)
	c.claimOn(c.a, "X", id)
	xUntil := c.now.Add(core.ClaimTTL).Format(time.RFC3339)
	c.claimOn(c.b, "Y", id)
	mustRun(t, "sync")

	c.on(c.a)
	as(t, "X")
	if stdout := mustRun(t, "sync"); strings.Contains(stdout, "lost:") {
		t.Errorf("X claimed first and keeps the task; its sync printed:\n%s", stdout)
	}

	c.on(c.b)
	as(t, "Y")
	stdout := mustRun(t, "sync")
	want := "claim lost: " + id + " keeps X's claim (until " + xUntil + ") — Y's claim was dropped for it\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("Y's sync printed:\n%s\nwant the line %q", stdout, want)
	}
	// Told once: the next sync has nothing new to say.
	c.on(c.b)
	if stdout := mustRun(t, "sync"); strings.Contains(stdout, "lost:") {
		t.Errorf("the loss was reported a second time:\n%s", stdout)
	}
}

// The line a sync prints for a claim write that did not survive the pull
// names the claim that stayed and what was dropped — a lost claim and a lost
// release each under its own word — and says when the claim that stayed has
// itself run out, since then the task is free to take.
func TestClaimLostLine(t *testing.T) {
	until := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	kept := core.Claim{By: "X", Until: until}
	lost := &core.Claim{By: "Y", Until: until.Add(time.Minute)}
	for _, tc := range []struct {
		c    app.ClaimMerge
		now  time.Time
		want string
	}{
		{app.ClaimMerge{ID: "t-1", Claim: kept, Lost: lost}, until.Add(-time.Second),
			"claim lost: t-1 keeps X's claim (until 2026-12-16T09:00:00Z) — Y's claim was dropped for it"},
		{app.ClaimMerge{ID: "t-1", Claim: kept}, until.Add(-time.Second),
			"release lost: t-1 keeps X's claim (until 2026-12-16T09:00:00Z) — the release from this checkout met it in the merge and was dropped"},
		{app.ClaimMerge{ID: "t-1", Claim: kept, Lost: lost}, until,
			"claim lost: t-1 keeps X's claim (until 2026-12-16T09:00:00Z), which has run out: `furrow claim t-1` takes the task — Y's claim was dropped for it"},
	} {
		if got := claimLostLine(tc.c, tc.now); got != tc.want {
			t.Errorf("line = %q\nwant   %q", got, tc.want)
		}
	}
}
