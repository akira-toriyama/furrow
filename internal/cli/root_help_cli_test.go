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
// contradicting) it. The decisions the three used to disagree on are pinned
// too: the schema gate is branched on by KIND; the furrow-owned files are
// tasks/epics shards and meta.json; the destructive list is the whole list;
// the one front-end is ridge.
func TestRootHelpIsTheContract(t *testing.T) {
	help := flatHelp(t)
	for _, want := range []string{
		"This help is the contract; `furrow <command> --help` is each command's",
		"furrow sync && furrow brief",
		"emits an ARRAY at every arity", "{before, after, changed}", "emit ONE object whatever they took",
		"A mutation that changes nothing leaves `updated` alone",
		// `previous` was the example, and `epic done --json` always has that key.
		"a key that reports an event (`appended`, `unblocked`) is there only when the event happened",
		"rm refuses a target something still references (kind referenced",
		"the one list: archive, rm, epic rm, tidy, upgrade, a day move on `epic set --anchor`",
		"-q selection on done/move/set",
		"vocab error-kinds",
		"Pass that read's `updated` as --expect-updated",
		"The prose writes — `note`, `edit --body`",
		"`furrow board --json` reports",
		"branch on the kind, not the exit code",
		"read `furrow upgrade --help` before running it",
		"tasks/*.json, epics/*.json, meta.json — is furrow-OWNED",
		"the front-end (ridge, a TUI) is a separate repo",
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
			"release the furrow that ships the schema, bump every pinned sync-task-lane.yml@vX.Y.Z caller, and only THEN `furrow upgrade --yes`",
			"`furrow config set` is the one write that works on an older-layout board",
			"`furrow sync` still pulls and pushes",
			"with no downgrade (the way back is a git revert on the board repo)",
			"schema-upgrade-required (exit 2) the BOARD is behind this binary",
			"schema-too-new (exit 3) the BINARY is behind the board",
			"Both carry details {board_schema, binary_schema}",
		}},
		{[]string{"edit"}, []string{
			"refused — exit 2, kind `stale-read`",
			"Only this write takes the flag: no other write undoes what another writer made",
		}},
		{[]string{"sync"}, []string{
			"as = the environment variable FURROW_AS, a name of your choice for the session",
		}},
		{[]string{"board"}, []string{
			"mode (shared | standalone, from the board's config.toml)",
			"layout (central | repo-local, derived from the source and never configured)",
			"Writes here are refused (kind worktree-copy); FURROW_DIR=<copy_of> reaches the board",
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
