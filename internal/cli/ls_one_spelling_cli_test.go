package cli

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// t-jptf: `ls` carried a flag for each of five filters -q already had a word
// for, a positional epic beside -e, and an alias; `revisit` carried the one
// flag that called an epic a box. Each is gone without a fallback, so a
// script that still spells one fails (exit 2) instead of reading other rows.
func TestLsAndRevisitRefuseTheRemovedSpellings(t *testing.T) {
	initStore(t)
	epic := addEpic(t, "a box")
	addTask(t, "member", "-e", epic)
	for _, args := range [][]string{
		{"ls", "--actionable"},
		{"ls", "--blocked"},
		{"ls", "--drafts"},
		{"ls", "--since", "2026-01-01"},
		{"ls", "--until", "2026-01-01"},
		{"ls", epic},
		{"ls", "--tree", epic},
		{"list"},
		{"epic", "list"},
		{"revisit", "--boxes"},
	} {
		fe, out := runErr(t, args...)
		if fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("%v: want exit 2, got %+v", args, fe)
		}
		if out != "" {
			t.Errorf("%v: a refused read prints nothing on stdout, got:\n%s", args, out)
		}
	}

	// Not hidden, not deprecated: the flags and the alias are off the tree.
	root := newRootCmd()
	find := func(path ...string) *cobra.Command {
		c, _, err := root.Find(path)
		if err != nil || c == root {
			t.Fatalf("no command %v", path)
		}
		return c
	}
	for _, name := range []string{"actionable", "blocked", "drafts", "since", "until"} {
		if find("ls").Flags().Lookup(name) != nil {
			t.Errorf("ls still registers --%s", name)
		}
	}
	if find("revisit").Flags().Lookup("boxes") != nil || find("revisit").Flags().Lookup("epics") == nil {
		t.Error("revisit should carry --epics and no --boxes")
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if slices.Contains(c.Aliases, "list") {
			t.Errorf("%s still answers to the alias `list`", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	// stats keeps its window: there it also selects the flow section.
	for _, name := range []string{"since", "until"} {
		if find("stats").Flags().Lookup(name) == nil {
			t.Errorf("stats lost --%s", name)
		}
	}
}

// `list` is no longer a builtin, so a board that wants the word can have it:
// the alias table takes it, where it used to be refused as a shadow, and the
// expansion runs.
func TestListIsFreeForABoardAlias(t *testing.T) {
	initStore(t)
	id := addTask(t, "a task", "--lane", "ready")
	addTask(t, "another", "--lane", "backlog")
	mustRun(t, "config", "set", "alias.list", "ls --lane ready")
	expanded := expandAlias(newRootCmd(), []string{"list", "--json"})
	if !slices.Equal(expanded, []string{"ls", "--lane", "ready", "--json"}) {
		t.Fatalf("`list --json` should expand to the board's alias, got %v", expanded)
	}
	if got := jsonIDs(t, mustRun(t, expanded...)); !slices.Equal(got, []string{id}) {
		t.Errorf("the board's own `list` alias should list the ready task, got %v", got)
	}
}

// `ls --tree -e <epic>` is the one spelling of "just that epic's group": one
// group, the same members the positional form drew, and no unfiled group.
// Before t-jptf it drew every epic's header with only the named one filled.
func TestLsTreeWithEpicDrawsThatGroupAlone(t *testing.T) {
	initStore(t)
	one := addEpic(t, "box one")
	addEpic(t, "box two")
	member := addTask(t, "member", "--lane", "ready", "-e", one)
	addTask(t, "unfiled", "--lane", "ready")

	var groups []struct {
		Epic *struct {
			ID string `json:"id"`
		} `json:"epic"`
		Tasks []struct {
			ID string `json:"id"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "ls", "--tree", "-e", one)), &groups); err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Epic == nil || groups[0].Epic.ID != one ||
		len(groups[0].Tasks) != 1 || groups[0].Tasks[0].ID != member {
		t.Errorf("ls --tree -e %s = %+v; want that epic's group alone, holding %s", one, groups, member)
	}
	// A title reference resolves as it does without --tree.
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "ls", "--tree", "-e", "box one")), &groups); err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Epic == nil || groups[0].Epic.ID != one {
		t.Errorf("ls --tree -e 'box one' = %+v; want %s's group alone", groups, one)
	}
}

// The window `ls --since/--until` drew is `-q updated:`, bound for bound: a
// bare day covers the whole UTC day at either end, an RFC3339 value is that
// instant. `stats` still carries the flags, over the same filter, so its
// total is the count the removed `ls` flags returned.
func TestLsUpdatedQueryIsTheWindowTheFlagsDrew(t *testing.T) {
	initStore(t)
	t.Cleanup(func() { testClock = nil })
	at := func(s string) string {
		t.Helper()
		ts, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		testClock = instantClock{ts}
		return addTask(t, "stamped "+s, "--lane", "ready")
	}
	first := at("2026-03-01T00:00:00Z")
	lastSecond := at("2026-03-01T23:59:59Z")
	nextDay := at("2026-03-02T12:00:00Z")
	later := at("2026-03-05T08:30:00Z")
	testClock = instantClock{time.Date(2026, 3, 6, 0, 0, 0, 0, time.UTC)}

	statsTotal := func(args ...string) int {
		t.Helper()
		var v struct {
			Total int `json:"total"`
		}
		if err := json.Unmarshal([]byte(mustRun(t, append([]string{"--json", "stats"}, args...)...)), &v); err != nil {
			t.Fatal(err)
		}
		return v.Total
	}
	for _, c := range []struct {
		query string
		flags []string
		want  []string
	}{
		{"updated:>=2026-03-02", []string{"--since", "2026-03-02"}, []string{nextDay, later}},
		{"updated:<=2026-03-01", []string{"--until", "2026-03-01"}, []string{first, lastSecond}},
		{"updated:>=2026-03-01 updated:<=2026-03-02", []string{"--since", "2026-03-01", "--until", "2026-03-02"}, []string{first, lastSecond, nextDay}},
		{"updated:>=2026-03-01T23:59:59Z", []string{"--since", "2026-03-01T23:59:59Z"}, []string{lastSecond, nextDay, later}},
		{"updated:<=2026-03-02T11:59:59Z", []string{"--until", "2026-03-02T11:59:59Z"}, []string{first, lastSecond}},
	} {
		got := jsonIDs(t, mustRun(t, "--json", "ls", "-q", c.query))
		slices.Sort(got)
		want := slices.Clone(c.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("ls -q %q = %v, want %v", c.query, got, want)
		}
		if n := statsTotal(c.flags...); n != len(c.want) {
			t.Errorf("stats %v counts %d, and ls -q %q lists %d: the two windows differ", c.flags, n, c.query, len(c.want))
		}
	}
}
