package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// closeBoard seeds the row shapes a close preview can meet and returns their
// ids by name: an unbounded series (weekly), one whose rule ends on a date
// (until: 10-01, 10-08, 10-15), the LAST occurrence of a counted one (last),
// a dated and an undated one-off (plain, undated), and a task already closed
// (closed). The clock is frozen months before every due, so each close is an
// early one and settles its own due's day.
func closeBoard(t *testing.T) map[string]string {
	t.Helper()
	freezeClock(t)
	initStore(t)
	addEpicWithAnchor(t, "会場", "2026-11-21")
	ids := map[string]string{
		"weekly":  addTask(t, "weekly", "--due", "2026-10-01", "--repeat", "weekly"),
		"until":   addTask(t, "until", "--due", "2026-10-01", "--repeat", "weekly until 2026-10-20"),
		"plain":   addTask(t, "plain", "--due", "2026-10-01"),
		"undated": addTask(t, "undated"),
		"closed":  addTask(t, "closed", "--due", "2026-10-01"),
	}
	mustRun(t, "done", ids["closed"])
	first := addTask(t, "twice", "--due", "2026-10-01", "--repeat", "daily for 2 times")
	ids["last"] = repeatCreated(t, mustRun(t, "done", first, "--json"))
	return ids
}

// The pin of the close preview: what a done / move / set selection preview
// says about each row's series is what the same command with --yes then does
// — `will_repeat` and an occurrence exists, `will_complete` and the envelope
// says completed, no entry and the envelope carries no `repeat`. Human rows
// carry the same answer as a tag, `series` is in selection order, and the key
// is absent when no row has an answer.
//
// The set rows are the ones that can lie: the close rides edits that change
// the answer in the same write, so each is answered from the task as that
// write would leave it. A write the preview can tell --yes would refuse
// (exit 2) makes nothing, so none of its rows answers — the rule
// TestARefusedWriteAnnouncesNoSeriesOutcome pins.
func TestClosePreviewSaysWhatYesThenDoes(t *testing.T) {
	done := []string{"done", "-q", "SEL"}
	set := func(flags ...string) []string {
		return append([]string{"set", "-q", "SEL", "-s", "done"}, flags...)
	}
	cases := []struct {
		name string
		pick []string          // the rows the selection names
		cmd  []string          // the write, SEL standing for the -q value
		want map[string]string // row -> "repeat" | "complete"; an unnamed row says nothing
		exit int               // what --yes exits with
	}{
		{"done: an unbounded series", []string{"weekly"}, done, map[string]string{"weekly": "repeat"}, 0},
		{"done: the last occurrence of a count", []string{"last"}, done, map[string]string{"last": "complete"}, 0},
		{"done: a row with no rule", []string{"plain"}, done, nil, 0},
		{"done: a row already closed", []string{"closed"}, done, nil, 0},
		{
			"done: a mixed selection", []string{"weekly", "plain", "last", "closed", "until"}, done,
			map[string]string{"weekly": "repeat", "last": "complete", "until": "repeat"}, 0,
		},
		{
			"move: to the done lane", []string{"weekly", "last", "plain"}, []string{"move", "-q", "SEL", "done"},
			map[string]string{"weekly": "repeat", "last": "complete"}, 0,
		},
		{"move: to another lane", []string{"weekly", "last"}, []string{"move", "-q", "SEL", "ready"}, nil, 0},
		{
			"set: -s done", []string{"weekly", "last", "plain"}, set(),
			map[string]string{"weekly": "repeat", "last": "complete"}, 0,
		},
		{"set: -s another lane", []string{"weekly"}, []string{"set", "-q", "SEL", "-s", "ready"}, nil, 0},
		{"set: no lane", []string{"weekly"}, []string{"set", "-q", "SEL", "--value", "3"}, nil, 0},
		{"set: --clear-repeat ends the series unminted", []string{"weekly", "last"}, set("--clear-repeat"), nil, 0},
		{"set: --clear-due --clear-repeat", []string{"weekly"}, set("--clear-due", "--clear-repeat"), nil, 0},
		{"set: --repeat on a row without a rule", []string{"plain"}, set("--repeat", "weekly"), map[string]string{"plain": "repeat"}, 0},
		{
			"set: --repeat with --due on an undated row", []string{"undated"}, set("--repeat", "weekly", "--due", "2026-10-01"),
			map[string]string{"undated": "repeat"}, 0,
		},
		{"set: --repeat replaces a spent rule", []string{"last"}, set("--repeat", "weekly"), map[string]string{"last": "repeat"}, 0},
		{"set: --due past the rule's end", []string{"until"}, set("--due", "2026-10-16"), map[string]string{"until": "complete"}, 0},
		{
			"set: --due-shift past the rule's end", []string{"until", "weekly"}, set("--due-shift", "+30d"),
			map[string]string{"until": "complete", "weekly": "repeat"}, 0,
		},
		{"set: --clear-due on a repeating row is refused", []string{"weekly", "plain"}, set("--clear-due"), nil, 2},
		{"set: --repeat on an undated row is refused", []string{"undated", "plain"}, set("--repeat", "weekly"), nil, 2},
		{"set: --due-shift on an undated row is refused", []string{"undated", "weekly"}, set("--due-shift", "+7d"), nil, 2},
		{"set: --anchor on a repeating row is refused", []string{"weekly"}, set("--anchor", "会場"), nil, 2},
		{"set: --repeat on a closed row is refused", []string{"closed"}, set("--repeat", "weekly"), nil, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ids := closeBoard(t)
			name := map[string]string{}
			picked := make([]string, len(c.pick))
			for i, n := range c.pick {
				picked[i] = ids[n]
				name[ids[n]] = n
			}
			args := make([]string, len(c.cmd))
			for i, a := range c.cmd {
				args[i] = strings.Replace(a, "SEL", "id:"+strings.Join(picked, ","), 1)
			}

			out := mustRun(t, append([]string{"--json"}, args...)...)
			var preview struct {
				DryRun bool `json:"dry_run"`
				Tasks  []struct {
					ID string `json:"id"`
				} `json:"tasks"`
				Series  []map[string]any `json:"series"`
				Refused []string         `json:"refused"`
			}
			if err := json.Unmarshal([]byte(out), &preview); err != nil || !preview.DryRun || len(preview.Tasks) != len(picked) {
				t.Fatalf("preview = %s (%v)", out, err)
			}
			var wantSeries []map[string]any
			for _, task := range preview.Tasks {
				if w := c.want[name[task.ID]]; w != "" {
					wantSeries = append(wantSeries, map[string]any{"id": task.ID, "will_" + w: true})
				}
			}
			if !reflect.DeepEqual(preview.Series, wantSeries) {
				t.Errorf("series = %v, want %v (selection order, one key per entry)", preview.Series, wantSeries)
			}
			if len(wantSeries) == 0 && strings.Contains(out, `"series"`) {
				t.Errorf("an empty series must be omitted:\n%s", out)
			}
			for _, id := range preview.Refused {
				if c.want[name[id]] != "" {
					t.Fatalf("the table expects an answer from %s, a row the preview refuses", name[id])
				}
			}

			human := mustRun(t, args...)
			for _, id := range picked {
				row := ""
				for _, line := range strings.Split(human, "\n") {
					if strings.Contains(line, id) {
						row = line
					}
				}
				w := c.want[name[id]]
				if got := strings.Contains(row, "  would also create the next occurrence"); got != (w == "repeat") {
					t.Errorf("%s row: next-occurrence tag = %v, want %v:\n%s", name[id], got, w == "repeat", human)
				}
				if got := strings.Contains(row, "  would complete the series"); got != (w == "complete") {
					t.Errorf("%s row: series-complete tag = %v, want %v:\n%s", name[id], got, w == "complete", human)
				}
			}

			yes, code := run(t, append(append([]string{"--json"}, args...), "--yes")...)
			if code != c.exit {
				t.Fatalf("--yes exit = %d, want %d:\n%s", code, c.exit, yes)
			}
			if code != 0 {
				return
			}
			var envs []struct {
				After struct {
					ID string `json:"id"`
				} `json:"after"`
				Repeat *struct {
					Created   *string `json:"created"`
					Completed bool    `json:"completed"`
				} `json:"repeat"`
			}
			if err := json.Unmarshal([]byte(yes), &envs); err != nil || len(envs) != len(picked) {
				t.Fatalf("--yes = %s (%v)", yes, err)
			}
			for _, e := range envs {
				did := ""
				switch {
				case e.Repeat != nil && e.Repeat.Created != nil:
					did = "repeat"
					mustRun(t, "show", *e.Repeat.Created)
				case e.Repeat != nil && e.Repeat.Completed:
					did = "complete"
				}
				if want := c.want[name[e.After.ID]]; did != want {
					t.Errorf("%s: the preview said %q and --yes did %q:\n%s", name[e.After.ID], want, did, yes)
				}
			}
		})
	}
}

// The series answers follow the write's all-or-nothing rule: when any row of
// the selection makes --yes refuse the write, nothing is written and nothing
// minted, so NO row carries a tag and `series` is absent — whether or not a
// preview tail marks the refusing row. The preview used to skip that row and
// keep the others' answers: `set -s done --repeat "daily until <day>"` over a
// row due after that day tagged its neighbour with a series outcome, and
// --yes exited 2.
//
// bite-exempt: against the pull request's base every row passes — the base
// previews no series outcome at all, so silence is what it already did. What
// this pins is a regression inside the change: it fails on the branch's first
// commit, and its no-anchor row under a `continue` in SetClosePreview.
func TestARefusedWriteAnnouncesNoSeriesOutcome(t *testing.T) {
	weekly := func(t *testing.T, title string) string {
		return addTask(t, title, "--due", "2026-10-01", "--repeat", "weekly")
	}
	cases := []struct {
		name string
		seed func(t *testing.T) []string // seeds the board; returns the write, without --yes
	}{
		{"set: a rule one row cannot take", func(t *testing.T) []string {
			late := addTask(t, "late", "--due", "2026-11-20", "--repeat", "daily")
			ahead := addTask(t, "ahead", "--due", "2026-11-30", "--repeat", "daily")
			return []string{"set", "-q", "id:" + late + "," + ahead, "-s", "done", "--repeat", "daily until 2026-11-29"}
		}},
		{"set: a rule bound onto a row already closed", func(t *testing.T) []string {
			open, plain := weekly(t, "weekly"), addTask(t, "plain", "--due", "2026-10-01")
			closed := addTask(t, "closed", "--due", "2026-10-01")
			mustRun(t, "done", closed)
			return []string{"set", "-q", "id:" + open + "," + plain + "," + closed, "-s", "done", "--repeat", "weekly"}
		}},
		{"done: a rule with no due to advance from", func(t *testing.T) []string {
			sound, broken := weekly(t, "sound"), weekly(t, "broken")
			dropShardKey(t, broken, "due")
			return []string{"done", "-q", "id:" + sound + "," + broken}
		}},
		{"set: a rule with no anchor to expand from", func(t *testing.T) []string {
			sound, broken := weekly(t, "sound"), weekly(t, "broken")
			dropShardKey(t, broken, "repeat_anchor")
			return []string{"set", "-q", "id:" + sound + "," + broken, "-s", "done"}
		}},
		{"set: a row a preview tail marks refused", func(t *testing.T) []string {
			open, undated := weekly(t, "weekly"), addTask(t, "undated")
			return []string{"set", "-q", "id:" + open + "," + undated, "-s", "done", "--due-shift", "+7d"}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			freezeClock(t)
			initStore(t)
			args := c.seed(t)

			human := mustRun(t, args...)
			if strings.Contains(human, "would also create") || strings.Contains(human, "would complete the series") {
				t.Errorf("a row of a write --yes refuses is tagged with a series outcome:\n%s", human)
			}
			if out := mustRun(t, append([]string{"--json"}, args...)...); strings.Contains(out, `"series"`) {
				t.Errorf("a write --yes refuses carries `series`:\n%s", out)
			}

			before := shardSnapshot(t)
			if fe, out := runErr(t, append(args, "--yes")...); fe == nil || fe.Code != core.CodeValidation {
				t.Fatalf("--yes = %+v, want the write refused (exit 2):\n%s", fe, out)
			}
			if after := shardSnapshot(t); !reflect.DeepEqual(before, after) {
				t.Errorf("the refused write changed the board:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// dropShardKey hand-edits id's shard to lose key: the way to a state no write
// path produces (a rule with no due, or with no anchor), which a close
// refuses.
func dropShardKey(t *testing.T, id, key string) {
	t.Helper()
	path := filepath.Join(os.Getenv(app.EnvDir), "tasks", id+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var shard map[string]any
	if err := json.Unmarshal(raw, &shard); err != nil {
		t.Fatal(err)
	}
	if _, ok := shard[key]; !ok {
		t.Fatalf("shard %s carries no %q:\n%s", id, key, raw)
	}
	delete(shard, key)
	out, err := json.MarshalIndent(shard, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// shardSnapshot reads every task shard, by file name — what "nothing written"
// is compared against: a changed shard and a minted one both show.
func shardSnapshot(t *testing.T) map[string]string {
	t.Helper()
	dir := filepath.Join(os.Getenv(app.EnvDir), "tasks")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := make(map[string]string, len(entries))
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		snap[e.Name()] = string(raw)
	}
	return snap
}

// A close the write REFUSES announces no occurrence, on any surface that
// previews it. On a board whose default lane became its done lane after the
// rule was bound, the next occurrence would be closed at birth and the close
// exits 2 — while `apply --dry-run` said "would also create the next
// occurrence", because the preview re-derived the close's decision and left
// that refusal out.
func TestNoPreviewAnnouncesAnOccurrenceTheCloseRefuses(t *testing.T) {
	freezeClock(t)
	initStore(t)
	id := addTask(t, "weekly", "--due", "2026-10-01", "--repeat", "weekly")
	mustRun(t, "config", "set", "lanes.default", "done")

	out, _ := runIn(t, "SetStatus-task: "+id+" done\n", "apply", "--on", "merge", "--dry-run")
	if !strings.Contains(out, id) {
		t.Fatalf("the dry run previewed nothing for %s:\n%s", id, out)
	}
	if strings.Contains(out, "would also create") || strings.Contains(out, "would complete") {
		t.Errorf("apply --dry-run announced a series outcome the close refuses:\n%s", out)
	}
	for _, args := range [][]string{
		{"done", "-q", "id:" + id},
		{"move", "-q", "id:" + id, "done"},
		{"set", "-q", "id:" + id, "-s", "done"},
	} {
		if out := mustRun(t, append([]string{"--json"}, args...)...); strings.Contains(out, `"series"`) {
			t.Errorf("%v announced a series outcome the close refuses:\n%s", args, out)
		}
		if fe, _ := runErr(t, append(args, "--yes")...); fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("%v --yes = %+v, want the close refused", args, fe)
		}
	}
}
