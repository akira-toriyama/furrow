package cli

import (
	"slices"
	"strings"
	"testing"
)

// flatHelp is a command's help with every run of whitespace folded to one
// space, so a pin survives a re-wrap of the paragraph it reads.
func flatHelp(t *testing.T, args ...string) string {
	t.Helper()
	return strings.Join(strings.Fields(mustRun(t, append(args, "--help")...)), " ")
}

// `furrow --help` is the contract's entry: the rules every session needs are
// here, so CLAUDE.md and README can point at it instead of restating (and
// contradicting) it. The decisions they used to disagree on are pinned too:
// the schema gate is branched on by KIND; the furrow-owned files are
// tasks/epics shards and meta.json; the destructive list is the whole list.
func TestRootHelpIsTheContract(t *testing.T) {
	help := flatHelp(t)
	for _, want := range []string{
		"This help is the contract; `furrow <command> --help` is each command's",
		"furrow sync && furrow brief",
		"an ARRAY of those, for one id too", "{before, after, changed}", "upgrade, apply ONE report object",
		"A hand edit does not, nor does a write that changes nothing",
		"A row has every key: null, [] or \"\" where it has no value",
		"Preview: archive, rm, epic rm, tidy, upgrade, a -q selection on done, move or set, and an `epic set --anchor` that moves the dates of other tasks write nothing without --yes",
		"vocab error-kinds",
		"Branch on `kind`", "never on the message",
		"you pass that read's `updated` as --expect-updated",
		"`note`, `edit --body`, `edit --replace` and a --note write to the body and advance `updated`",
		"The kind says which side is behind",
		"schema-upgrade-required (exit 2) the BOARD",
		"schema-too-new (exit 3) this FURROW",
		"`furrow board --json` never fails on this",
		"read `furrow upgrade --help` before running it",
		"tasks/*.json, epics/*.json and meta.json are furrow-OWNED: NEVER hand-edit those",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("furrow --help lacks %q", want)
		}
	}
}

// A session reads the head of `furrow --help` (`| head -60`), so the command
// list and the rule that the shards are furrow's own must stay in it: each
// paragraph added above them pushes them toward the cut.
func TestRootHelpHeadHoldsTheCommandsAndTheOwnedFiles(t *testing.T) {
	const head = 60
	help := mustRun(t, "--help")
	lines := strings.Split(help, "\n")
	start := slices.Index(lines, "Commands:")
	if start < 0 {
		t.Fatalf("furrow --help has no \"Commands:\" line:\n%s", help)
	}
	end := start + 1 // the last command's line
	for end+1 < len(lines) && strings.TrimSpace(lines[end+1]) != "" {
		end++
	}
	if end+1 > head {
		t.Errorf("the command list ends on line %d of furrow --help, past line %d", end+1, head)
	}
	// A re-wrap may split the phrase over two lines: find it in the text with
	// each newline read as a space, at the same offsets.
	const owned = "NEVER hand-edit"
	i := strings.Index(strings.ReplaceAll(help, "\n", " "), owned)
	if i < 0 {
		t.Fatalf("furrow --help lacks %q", owned)
	}
	if line := strings.Count(help[:i+len(owned)], "\n") + 1; line > head {
		t.Errorf("%q ends on line %d of furrow --help, past line %d", owned, line, head)
	}
}

// A rule only one scene needs lives in that scene's command, and the root
// help names the command. Each rule below left the root help for the help it
// is pinned in here: dropping it there would drop it from the contract.
func TestRulesTheRootHelpHandsToACommand(t *testing.T) {
	for _, c := range []struct {
		cmd   []string
		wants []string
	}{
		{[]string{"upgrade"}, []string{
			"1. Release the furrow that ships the schema. 2. Bump every pinned sync-task-lane.yml@vX.Y.Z caller. 3. Only THEN `furrow upgrade --yes`",
			"`furrow config set` still edits its config.toml",
			"`furrow sync` still pulls and pushes",
			"has no downgrade (the way back is a git revert on the board repo)",
			"(schema-upgrade-required, exit 2)",
		}},
		{[]string{"edit"}, []string{
			"refused — exit 2, kind `stale-read`",
			"Only this write takes the flag: no other write undoes what another writer made",
		}},
		{[]string{"sync"}, []string{
			"as = the environment variable FURROW_AS, a name of your choice for the session",
		}},
		{[]string{"board"}, []string{
			"mode shared or standalone, from the board's config.toml",
			"layout central (outside the repos it serves) or repo-local (inside one). It follows from `source`, so no key sets it",
			"Writes here are refused; FURROW_DIR=<copy_of> reaches the board",
		}},
	} {
		help := flatHelp(t, c.cmd...)
		for _, want := range c.wants {
			if !strings.Contains(help, want) {
				t.Errorf("furrow %s --help lacks %q", strings.Join(c.cmd, " "), want)
			}
		}
	}
}
