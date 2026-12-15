package cli

import (
	"strings"
	"testing"
)

// `furrow --help` is the agent contract's one source: every rule CLAUDE.md
// and README state about driving furrow is here, so those two can point at
// it instead of restating (and contradicting) it. The decisions the three
// used to disagree on are pinned too: the schema gate is branched on by
// KIND; the furrow-owned files are tasks/epics shards and meta.json;
// the destructive list is the whole list; the one front-end is ridge.
func TestRootHelpIsTheAgentContract(t *testing.T) {
	help := mustRun(t, "--help")
	for _, want := range []string{
		"emits an ARRAY at every arity", "{before, after, changed}", "emit ONE object whatever they took",
		"A mutation\nthat changes nothing leaves `updated` alone",
		"`furrow config set` is the one write that works on an older-layout",
		"rm\nrefuses a target something still references (kind referenced",
		"release the furrow that ships the schema, bump every",
		"the one list: archive, rm,\nepic rm, tidy, upgrade, a day move on `epic set --anchor`",
		"-q selection on done/move/set",
		"vocab error-kinds",
		"stale-read (exit 2): the lock spans one command, not a read and the write",
		"refused with nothing written — read it again and redo the edit. No other\nwrite undoes what another writer made",
		"The prose writes — `note`, `edit --body`",
		"`furrow board --json` reports",
		"branch on the kind; the exit codes differ too",
		"tasks/*.json,\nepics/*.json, meta.json — is furrow-OWNED",
		"the front-end (ridge, a TUI) is a separate\nrepo",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("furrow --help lacks %q", want)
		}
	}
}
