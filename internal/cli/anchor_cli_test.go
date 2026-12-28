package cli

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// anchorBoard seeds the reschedule drill in miniature: an epic with a day, a
// follower in that epic and one in another epic (one day serves several epics),
// a dated task the other side fixed (no pointer), and a done follower whose
// due is history. Returns the epic id and the four task ids in that order.
func anchorBoard(t *testing.T) (epic string, follower, crossFollower, fixed, done string) {
	t.Helper()
	initStore(t)
	mustRun(t, "config", "set", "due.timezone", "Asia/Tokyo")
	epic = addEpicWithAnchor(t, "会場", "2026-11-21")
	other := addEpicWithAnchor(t, "献立", "")
	follower = addTask(t, "申込書を出す", "-e", epic, "--due", "2026-11-07T13:20", "--follows", epic)
	crossFollower = addTask(t, "試食会", "-e", other, "--due", "2026-11-14", "--follows", epic)
	fixed = addTask(t, "会場の入金期限（先方指定）", "-e", epic, "--due", "2026-10-12")
	done = addTask(t, "済んだやつ", "-e", epic, "--due", "2026-10-01", "--follows", epic)
	mustRun(t, "done", done)
	return
}

func addEpicWithAnchor(t *testing.T, title, day string) string {
	t.Helper()
	args := []string{"--json", "epic", "add", title}
	if day != "" {
		args = append(args, "--anchor", day)
	}
	out := mustRun(t, args...)
	var e struct {
		ID     string `json:"id"`
		Anchor string `json:"anchor"`
	}
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatalf("epic add --json: %v\n%s", err, out)
	}
	if e.Anchor != day {
		t.Fatalf("epic add stored anchor %q, want %q", e.Anchor, day)
	}
	return e.ID
}

type anchorEnvelope struct {
	Changed []string `json:"changed"`
	Anchor  *struct {
		Epic      string     `json:"epic"`
		From      string     `json:"from"`
		To        string     `json:"to"`
		Days      int        `json:"days"`
		Moves     []moveJSON `json:"moves"`
		Kept      []string   `json:"kept"`
		Followers []string   `json:"followers"`
	} `json:"anchor_move"`
	DryRun bool `json:"dry_run"`
}

// moveJSON is one row of `moves`, in an anchor move and in the preview of a
// selection alike. A side is nil on null and on an absent key; moveKeys tells
// the two apart.
type moveJSON struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Lane      string    `json:"lane"`
	StartMove *fromToJS `json:"start_move"`
	DueMove   *fromToJS `json:"due_move"`
}

type fromToJS struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// moveKeys is every row's keys, as the output spells them.
func moveKeys(t *testing.T, moves json.RawMessage) [][]string {
	t.Helper()
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(moves, &rows); err != nil {
		t.Fatalf("moves: %v\n%s", err, moves)
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		out[i] = slices.Sorted(maps.Keys(r))
	}
	return out
}

// The reschedule: the day moves a week, every open follower's due moves with
// it — the cross-epic one too — the fixed date and the done follower stay, and
// nothing lands until --yes. What the preview shows is what --yes writes.
func TestEpicSetAnchorMovesFollowersAfterPreview(t *testing.T) {
	epic, follower, cross, fixed, done := anchorBoard(t)

	preview := mustRun(t, "epic", "set", epic, "--anchor", "2026-11-28")
	for _, want := range []string{
		"would move 2 follower(s) of " + epic + ": anchor 2026-11-21 → 2026-11-28 (+7d)",
		follower + "  [inbox] 申込書を出す  due 2026-11-07 13:20 → 2026-11-14 13:20",
		cross + "  [inbox] 試食会  due 2026-11-14 23:59 → 2026-11-21 23:59",
		"1 done follower(s) keep their dates (history): " + done,
		"re-run with --yes to apply",
	} {
		if !strings.Contains(preview, want) {
			t.Errorf("preview lacks %q:\n%s", want, preview)
		}
	}
	if show := mustRun(t, "show", follower, "--no-body"); !strings.Contains(show, "due:      2026-11-07 13:20") {
		t.Errorf("the preview wrote the due:\n%s", show)
	}
	out := mustRun(t, "--json", "epic", "set", epic, "--anchor", "2026-11-28")
	var dry anchorEnvelope
	if err := json.Unmarshal([]byte(out), &dry); err != nil {
		t.Fatalf("preview --json: %v\n%s", err, out)
	}
	if !dry.DryRun || dry.Anchor == nil || len(dry.Anchor.Moves) != 2 || dry.Anchor.Days != 7 || len(dry.Anchor.Kept) != 1 {
		t.Fatalf("preview object = %s", out)
	}
	for _, m := range dry.Anchor.Moves {
		if m.StartMove != nil || m.DueMove == nil || !strings.HasSuffix(m.DueMove.From, "Z") || !strings.HasSuffix(m.DueMove.To, "Z") {
			t.Fatalf("a due alone moves its due alone, between two UTC instants: %+v", m)
		}
	}

	out = mustRun(t, "--json", "epic", "set", epic, "--anchor", "2026-11-28", "--yes")
	var env anchorEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("apply --json: %v\n%s", err, out)
	}
	if env.DryRun || strings.Join(env.Changed, ",") != "anchor" || env.Anchor == nil || len(env.Anchor.Moves) != 2 {
		t.Fatalf("apply envelope = %s", out)
	}
	if got := env.Anchor.Moves[0].DueMove; got == nil || got.To != "2026-11-14T04:20:00Z" {
		t.Errorf("13:20 JST must stay 13:20 JST a week later: %+v", got)
	}
	show := mustRun(t, "show", follower, "--no-body")
	for _, want := range []string{"due:      2026-11-14 13:20 +09:00", "follows:  " + epic + "  会場  2026-11-28  (due at D-14)"} {
		if !strings.Contains(show, want) {
			t.Errorf("show after the move lacks %q:\n%s", want, show)
		}
	}
	if show := mustRun(t, "show", fixed, "--no-body"); !strings.Contains(show, "due:      2026-10-12 23:59") || strings.Contains(show, "follows:") {
		t.Errorf("the fixed date moved, or grew a pointer:\n%s", show)
	}
	if show := mustRun(t, "show", done, "--no-body"); !strings.Contains(show, "due:      2026-10-01 23:59") {
		t.Errorf("the done follower's due is history and moved:\n%s", show)
	}

	// The same day again is a no-op: changed is empty and nothing previews.
	out = mustRun(t, "--json", "epic", "set", epic, "--anchor", "2026-11-28")
	var again anchorEnvelope
	if err := json.Unmarshal([]byte(out), &again); err != nil || again.DryRun || len(again.Changed) != 0 {
		t.Errorf("a same-day set must be an applied no-op: %s (%v)", out, err)
	}
	if human := mustRun(t, "epic", "set", epic, "--anchor", "2026-11-28"); !strings.Contains(human, "anchor 2026-11-28 (unchanged)") {
		t.Errorf("the human line should say the day is unchanged:\n%s", human)
	}
}

// A clear keeps the followers' pointers and says so — on stderr, in the
// envelope, and then in lint — never silently unmarks them.
func TestEpicClearAnchorDisclosesFollowers(t *testing.T) {
	epic, follower, cross, _, _ := anchorBoard(t)
	stdout, stderr := mustSplit(t, "epic", "set", epic, "--clear-anchor")
	if !strings.Contains(stdout, "anchor cleared (was 2026-11-21)") {
		t.Errorf("stdout:\n%s", stdout)
	}
	if !strings.Contains(stderr, "note: 2 task(s) still follow "+epic) || !strings.Contains(stderr, "--clear-follows --yes") {
		t.Errorf("stderr should name the followers left behind and the fix:\n%s", stderr)
	}
	out := mustRun(t, "--json", "epic", "set", epic, "--anchor", "2026-11-21")
	var env anchorEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil || env.Anchor == nil || env.Anchor.From != "" || len(env.Anchor.Moves) != 0 {
		t.Errorf("re-setting the day is a first set and moves nothing: %s (%v)", out, err)
	}
	out = mustRun(t, "--json", "epic", "set", epic, "--clear-anchor")
	var cleared anchorEnvelope
	if err := json.Unmarshal([]byte(out), &cleared); err != nil || cleared.Anchor == nil {
		t.Fatalf("clear --json: %v\n%s", err, out)
	}
	if cleared.Anchor.From != "2026-11-21" || cleared.Anchor.To != "" || len(cleared.Anchor.Moves) != 0 {
		t.Errorf("a clear reports the day it dropped and moves nothing: %s", out)
	}
	if got := strings.Join(cleared.Anchor.Followers, ","); got != follower+","+cross && got != cross+","+follower {
		t.Errorf("the envelope's followers must name the two tasks left pointing at the epic, got %q", got)
	}
	// A clear with no day to drop said "anchor cleared (was )".
	if human := mustRun(t, "epic", "set", epic, "--clear-anchor"); !strings.Contains(human, "\nno anchor (unchanged)\n") || strings.Contains(human, "cleared") {
		t.Errorf("the human line should say there was no day to clear:\n%s", human)
	}
	lint, code := run(t, "lint", "--code", "anchor-unset")
	if code != 0 {
		t.Fatalf("anchor-unset is a warn, exit %d:\n%s", code, lint)
	}
	for _, id := range []string{follower, cross} {
		if !strings.Contains(lint, "anchor-unset  "+id) {
			t.Errorf("lint does not name %s:\n%s", id, lint)
		}
	}
	if show := mustRun(t, "show", follower, "--no-body"); !strings.Contains(show, "follows:  "+epic+"  会場  (no day set on the epic)") {
		t.Errorf("show should say the epic has no day:\n%s", show)
	}
}

// The task side's refusals, each exit 2 with the ids a fix needs: no date
// (unless the same write gives one), a repeat rule, a day where the epic
// was expected, and --yes / an empty value with nothing behind them.
func TestSetAnchorRefusals(t *testing.T) {
	freezeClock(t)
	epic, follower, _, _, _ := anchorBoard(t)
	undated := addTask(t, "undated", "-e", epic)
	repeating := addTask(t, "weekly", "-e", epic, "--due", "2026-10-05", "--repeat", "weekly")

	fe, _ := runErr(t, "set", undated, "--follows", epic)
	if fe == nil || fe.Code != 2 || fe.Subject != undated {
		t.Fatalf("undated: %v", fe)
	}
	if d, _ := fe.Details.(map[string]any); d == nil || d["undated"] == nil {
		t.Errorf("undated refusal carries no details.undated: %v", fe.Details)
	}
	mustRun(t, "set", undated, "--follows", epic, "--due", "2026-11-20")
	if show := mustRun(t, "show", undated, "--no-body"); !strings.Contains(show, "(due at D-1)") {
		t.Errorf("--due and --anchor in one write:\n%s", show)
	}

	fe, _ = runErr(t, "set", repeating, "--follows", epic)
	if fe == nil || fe.Code != 2 {
		t.Fatalf("repeating: %v", fe)
	}
	if d, _ := fe.Details.(map[string]any); d == nil || d["repeating"] == nil {
		t.Errorf("repeating refusal carries no details.repeating: %v", fe.Details)
	}

	fe, _ = runErr(t, "set", follower, "--follows", "2026-11-28")
	if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "furrow epic set <epic> --anchor 2026-11-28") {
		t.Errorf("a day where the epic goes should say where the day lives: %v", fe)
	}
	bare := addEpicWithAnchor(t, "no day", "")
	fe, _ = runErr(t, "set", follower, "--follows", bare)
	if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "has no anchor yet") {
		t.Errorf("an epic with no day: %v", fe)
	}
	if fe, _ := runErr(t, "set", follower, "--follows", ""); fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "--clear-follows") {
		t.Errorf("an empty --anchor must be exit 2 naming the clear: %v", fe)
	}
	if fe, _ := runErr(t, "epic", "set", epic, "--yes", "--goal", "x"); fe == nil || fe.Code != 2 {
		t.Errorf("--yes without --anchor: %v", fe)
	}
	if fe, _ := runErr(t, "epic", "set", epic, "--anchor", "2026-13-45"); fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "YYYY-MM-DD") {
		t.Errorf("a bad day: %v", fe)
	}

	// The batch is all-or-nothing: the dated follower is not re-marked when
	// the undated one refuses, and a -q preview marks the refused rows.
	fresh := addTask(t, "fresh", "-e", epic)
	fe, _ = runErr(t, "set", follower, fresh, "--follows", epic)
	if fe == nil || fe.Code != 2 {
		t.Fatalf("batch with an undated id: %v", fe)
	}
	preview := mustRun(t, "set", "-q", "epic:"+epic, "--all-repos", "--follows", epic)
	if !strings.Contains(preview, "would set 0 of") || !strings.Contains(preview, fresh+"  [inbox] fresh  refused") ||
		!strings.Contains(preview, repeating+"  [inbox] weekly  due 2026-10-05 23:59  refused  repeats") ||
		!strings.Contains(preview, "refused "+fresh+": 1 of 6 task(s) would have no start and no due to follow the anchor with") ||
		!strings.Contains(preview, "refused "+repeating+": 1 of 5 task(s) repeat") {
		t.Errorf("preview must mark the rows --yes would refuse:\n%s", preview)
	}
}

// --clear-due of a task's only date takes the pointer with it (nothing left to
// follow with); --clear-follows leaves the due; the envelope's changed names both.
func TestClearDueClearsAnchor(t *testing.T) {
	epic, follower, cross, _, _ := anchorBoard(t)
	out := mustRun(t, "--json", "set", follower, "--clear-due")
	var envs []struct {
		Changed []string `json:"changed"`
		After   struct {
			Follows string `json:"follows"`
			Due     string `json:"due"`
		} `json:"after"`
	}
	if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 {
		t.Fatalf("set --json: %v\n%s", err, out)
	}
	if strings.Join(envs[0].Changed, ",") != "due,follows" || envs[0].After.Follows != "" {
		t.Errorf("clear-due envelope = %+v", envs[0])
	}
	out = mustRun(t, "--json", "set", cross, "--clear-follows")
	if err := json.Unmarshal([]byte(out), &envs); err != nil || len(envs) != 1 {
		t.Fatalf("set --json: %v\n%s", err, out)
	}
	if strings.Join(envs[0].Changed, ",") != "follows" || envs[0].After.Due == "" {
		t.Errorf("clear-follows envelope = %+v", envs[0])
	}
	if ls := mustRun(t, "ls", "--all", "-q", "follows:"+epic, "--all-repos", "-n", "0"); strings.Contains(ls, follower) || strings.Contains(ls, cross) {
		t.Errorf("both pointers should be gone:\n%s", ls)
	}
}

// The selectors and the rows: follows:<epic> and has:follows are the moving
// side, has:due no:follows the fixed side, and the epic's day rides the epic
// rows of ls and brief.
func TestAnchorSelectorsAndRows(t *testing.T) {
	epic, follower, cross, fixed, done := anchorBoard(t)
	mustRun(t, "epic", "move", epic, "active")
	following := mustRun(t, "ls", "--all", "-q", "follows:"+epic, "--all-repos", "-n", "0")
	for _, id := range []string{follower, cross, done} {
		if !strings.Contains(following, id) {
			t.Errorf("follows:%s lacks %s:\n%s", epic, id, following)
		}
	}
	if strings.Contains(following, fixed) {
		t.Errorf("follows: selected the fixed date:\n%s", following)
	}
	// The drill's exact miss (t-5mcm): a unique title substring resolves as -e
	// resolves it — the same rows, not 0 rows at exit 0.
	if bySub := mustRun(t, "ls", "--all", "-q", "follows:会場", "--all-repos", "-n", "0"); bySub != following {
		t.Errorf("follows:会場 should list what follows:%s lists:\n%s\n---\n%s", epic, bySub, following)
	}
	if fe, _ := runErr(t, "ls", "-q", "follows:e-nope0"); fe == nil || fe.Code != 2 || fe.Kind != "epic-not-found" || len(fe.Candidates) == 0 {
		t.Errorf("follows: on an unknown epic is exit 2 epic-not-found with candidates: %+v", fe)
	}
	fixedRows := mustRun(t, "ls", "--all", "-q", "has:due no:follows", "--all-repos", "-n", "0")
	if !strings.Contains(fixedRows, fixed) || strings.Contains(fixedRows, follower) {
		t.Errorf("has:due no:follows is the fixed side:\n%s", fixedRows)
	}
	if rows := mustRun(t, "ls", "--all", "-q", "has:follows", "--all-repos", "-n", "0"); !strings.Contains(rows, cross) || strings.Contains(rows, fixed) {
		t.Errorf("has:follows:\n%s", rows)
	}
	if fe, _ := runErr(t, "ls", "-q", "follows:>=2026"); fe == nil || fe.Code != 2 {
		t.Errorf("follows: is equality-only: %v", fe)
	}
	if brief := mustRun(t, "brief"); !strings.Contains(brief, "epic: ▶ "+epic+"  1/3  会場  ⚠ stuck  anchor 2026-11-21") {
		t.Errorf("brief's epic row should carry the day:\n%s", brief)
	}
	if ls := mustRun(t, "epic", "ls"); !strings.Contains(ls, "会場  [active]  ⚠ stuck  anchor 2026-11-21") && !strings.Contains(ls, "会場  [active]  anchor 2026-11-21") {
		t.Errorf("epic ls row should carry the day:\n%s", ls)
	}
	if show := mustRun(t, "epic", "show", epic, "--no-body"); !strings.Contains(show, "anchor:   2026-11-21") {
		t.Errorf("epic show:\n%s", show)
	}
	if help := flatHelp(t, "set"); !strings.Contains(help, "Follows: the start and the due move with the epic's day, by as many days") {
		t.Errorf("set --help does not say what --follows does:\n%s", help)
	}
}

// A batch line takes the pointer as `anchor`, under the same two invariants
// as the flag, and epic rm counts followers as references.
func TestAnchorBatchAndRm(t *testing.T) {
	epic, _, _, _, _ := anchorBoard(t)
	lines := `{"title": "batch one", "due": "2026-11-10", "follows": "` + epic + `"}` + "\n"
	out, code := runIn(t, lines, "--json", "add", "--batch", "-", "-e", epic)
	if code != 0 || !strings.Contains(out, `"follows": "`+epic+`"`) {
		t.Fatalf("batch add exit %d:\n%s", code, out)
	}
	bad := `{"title": "batch bad", "follows": "` + epic + `"}` + "\n"
	if fe, _ := runErrIn(t, bad, "add", "--batch", "-", "-e", epic); fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "follows needs a due or a start") {
		t.Errorf("an undated batch line must be refused: %v", fe)
	}
	fe, _ := runErr(t, "epic", "rm", epic)
	if fe == nil || fe.Kind != "referenced" || !strings.Contains(fe.Msg, "follower(s) of its anchor") {
		t.Errorf("epic rm should count followers: %v", fe)
	}
	other := addEpicWithAnchor(t, "elsewhere", "2026-12-01")
	mover := addTask(t, "moves epics", "-e", other, "--due", "2026-11-30", "--follows", other)
	mustRun(t, "epic", "rm", other, "--force", "--yes")
	if show := mustRun(t, "show", mover, "--no-body"); strings.Contains(show, "follows:") || !strings.Contains(show, "due:      2026-11-30") {
		t.Errorf("--force must unpoint the follower and keep its due:\n%s", show)
	}
}

// detailIDs is a refusal's details.<key> as the ids it names.
func detailIDs(fe *core.Error, key string) []string {
	d, _ := fe.Details.(map[string]any)
	ids, _ := d[key].([]string)
	return ids
}

// taskFollows is the epic a task's due follows, as the shard holds it.
func taskFollows(t *testing.T, id string) string {
	t.Helper()
	var task struct {
		Follows string `json:"follows"`
	}
	if out := mustRun(t, "--json", "show", id); json.Unmarshal([]byte(out), &task) != nil {
		t.Fatalf("show --json %s:\n%s", id, out)
	}
	return task.Follows
}

// An undated epic is the one --anchor refusal whose remedy is a write to
// another object, so a set reports it after every refusal of the task's own:
// its not-found, its missing due, its repeat rule. Reported first, it sent the
// operator to date the epic, and the retry then refused on the task (t-91gm).
func TestSetAnchorUndatedBoxComesLast(t *testing.T) {
	freezeClock(t)
	initStore(t)
	box := addEpicWithAnchor(t, "no day", "")
	repeating := addTask(t, "weekly", "-e", box, "--due", "2026-10-05", "--repeat", "weekly")
	plain := addTask(t, "plain", "-e", box, "--due", "2026-10-06")
	plain2 := addTask(t, "plain two", "-e", box, "--due", "2026-10-07")
	undated := addTask(t, "undated", "-e", box)

	for _, ids := range [][]string{{repeating}, {repeating, plain}} {
		fe, _ := runErr(t, append(append([]string{"set"}, ids...), "--follows", box)...)
		if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "--clear-repeat") {
			t.Fatalf("set %v --follows <undated epic> must refuse the repeat first: %v", ids, fe)
		}
		if got := detailIDs(fe, "repeating"); !slices.Equal(got, []string{repeating}) {
			t.Errorf("set %v: details.repeating = %v, want [%s]", ids, fe.Details, repeating)
		}
		for _, id := range ids {
			if a := taskFollows(t, id); a != "" {
				t.Errorf("set %v refused but %s now follows %q", ids, id, a)
			}
		}
	}
	fe, _ := runErr(t, "set", undated, "--follows", box)
	if fe == nil || fe.Code != 2 || !slices.Equal(detailIDs(fe, "undated"), []string{undated}) {
		t.Errorf("an undated task must be refused for its due first: %v", fe)
	}
	fe, _ = runErr(t, "set", "t-zzzzz", "--follows", box)
	if fe == nil || fe.Code != 1 || fe.Kind != core.KindNotFound {
		t.Errorf("a missing task must be not-found before the epic: %v", fe)
	}

	// The control: once the task side holds (or this write cures it), the
	// epic's missing day is what is left, on both paths.
	for _, args := range [][]string{
		{plain},
		{plain, plain2},
		{repeating, "--clear-repeat"},
		{undated, "--due", "2026-11-20"},
	} {
		fe, _ := runErr(t, append(append([]string{"set"}, args...), "--follows", box)...)
		if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "epic "+box+" has no anchor yet") {
			t.Errorf("set %v --follows <undated epic>: %v", args, fe)
		}
	}
}

// add and a --batch line share the order: the spec's own due and repeat
// refusals first, the epic's missing day last.
func TestAddAnchorUndatedBoxComesLast(t *testing.T) {
	initStore(t)
	box := addEpicWithAnchor(t, "no day", "")
	if fe, _ := runErr(t, "add", "x", "-e", box, "--follows", box); fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "--follows needs a --due") {
		t.Errorf("add --follows without --due: %v", fe)
	}
	line := `{"title": "batch", "due": "2026-11-10", "repeat": "weekly", "follows": "` + box + `"}` + "\n"
	if fe, _ := runErrIn(t, line, "add", "--batch", "-", "-e", box); fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "cannot ride together") {
		t.Errorf("a batch line with anchor+repeat+due: %v", fe)
	}
	if fe, _ := runErr(t, "add", "x", "-e", box, "--due", "2026-11-10", "--follows", box); fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "epic "+box+" has no anchor yet") {
		t.Errorf("add --due --follows <undated epic>: %v", fe)
	}
}

// A -q preview shows the rows --yes would refuse (exit 0) before it says the
// epic has no day; with no refused row, and on an empty selection, the epic is
// the refusal (exit 2).
func TestSetSelectAnchorUndatedBoxPreviewsRefusedRows(t *testing.T) {
	freezeClock(t)
	initStore(t)
	box := addEpicWithAnchor(t, "no day", "")
	repeating := addTask(t, "weekly", "-e", box, "--due", "2026-10-05", "--repeat", "weekly")
	addTask(t, "plain", "-e", box, "--due", "2026-10-06")

	out, code := run(t, "set", "-q", "has:repeat", "--all-repos", "--follows", box)
	if code != 0 || !strings.Contains(out, "would set 0 of 1") || !strings.Contains(out, repeating+"  [inbox] weekly  due 2026-10-05 23:59  refused") {
		t.Errorf("preview exit %d must mark the repeating row:\n%s", code, out)
	}
	fe, _ := runErr(t, "set", "-q", "has:repeat", "--all-repos", "--follows", box, "--yes")
	if fe == nil || fe.Code != 2 || !slices.Equal(detailIDs(fe, "repeating"), []string{repeating}) {
		t.Errorf("--yes must refuse the row the preview marked: %v", fe)
	}
	for _, q := range []string{"no:repeat", "has:follows"} {
		if fe, _ := runErr(t, "set", "-q", q, "--all-repos", "--follows", box); fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "epic "+box+" has no anchor yet") {
			t.Errorf("set -q %s --follows <undated epic>: %v", q, fe)
		}
	}
}

// One id or several, the epic's missing day comes after every refusal of a
// task's own — including the per-row ones a bulk set judges inside its loop
// (a --due-shift past year 9999, an unknown --add-repo). Judged before that
// loop, a bulk set reported the epic while one id reported the row, and a
// selection previewed the row as refused while --yes refused on the epic.
func TestSetAnchorUndatedBoxComesAfterEveryRow(t *testing.T) {
	freezeClock(t)
	initStore(t)
	box := addEpicWithAnchor(t, "no day", "")
	far := addTask(t, "far", "-e", box, "--due", "9999-12-25", "-l", "edge")
	near := addTask(t, "near", "-e", box, "--due", "2026-12-10", "-l", "edge")

	for _, ids := range [][]string{{far}, {far, near}} {
		fe, _ := runErr(t, append(append([]string{"set"}, ids...), "--due-shift", "+30d", "--follows", box)...)
		if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "year 10000") {
			t.Errorf("set %v --due-shift +30d --anchor <undated epic>: want the shift's own refusal, got %v", ids, fe)
		}
		fe, _ = runErr(t, append(append([]string{"set"}, ids...), "--add-repo", "nosuchrepo", "--follows", box)...)
		if fe == nil || fe.Kind != core.KindRepoUnknown {
			t.Errorf("set %v --add-repo nosuchrepo --follows <undated epic>: want the repo's own refusal, got %v", ids, fe)
		}
	}
	// The selection form is the same write: a row's own refusal the preview
	// cannot mark (an unknown repo) still comes before the epic under --yes.
	if fe, _ := runErr(t, "set", "-q", "label:edge", "--add-repo", "nosuchrepo", "--follows", box, "--yes"); fe == nil || fe.Kind != core.KindRepoUnknown {
		t.Errorf("set -q … --add-repo nosuchrepo --follows <undated epic> --yes: want the repo's own refusal, got %v", fe)
	}
	// The preview marks the row, and --yes refuses on that row, not the epic.
	if out, code := run(t, "set", "-q", "label:edge", "--due-shift", "+30d", "--follows", box); code != 0 || !strings.Contains(out, far) {
		t.Errorf("the preview should show the refused row at exit 0, got exit %d:\n%s", code, out)
	}
	fe, _ := runErr(t, "set", "-q", "label:edge", "--due-shift", "+30d", "--follows", box, "--yes")
	if fe == nil || !strings.Contains(fe.Msg, "year 10000") {
		t.Errorf("--yes should refuse on the row the preview marked, got %v", fe)
	}
	// With nothing refused on the task side, the epic is what is left, for a
	// bulk set too, and for a selection that matches nothing.
	fe, _ = runErr(t, "set", far, near, "--due", "2026-12-20", "--follows", box)
	if fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "has no anchor yet") {
		t.Errorf("a bulk set with every row clean should refuse the epic, got %v", fe)
	}
	if fe, _ = runErr(t, "set", "-q", "label:nosuchlabel", "--due", "2026-12-20", "--follows", box, "--yes"); fe == nil || fe.Code != 2 || !strings.Contains(fe.Msg, "has no anchor yet") {
		t.Errorf("an empty --yes selection should still refuse the undated epic, got %v", fe)
	}
	for _, id := range []string{far, near} {
		if a := taskFollows(t, id); a != "" {
			t.Errorf("%s follows %q after refused writes", id, a)
		}
	}
}
