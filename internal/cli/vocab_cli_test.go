package cli

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func vocabLines(t *testing.T, args ...string) []string {
	t.Helper()
	out, code := run(t, append([]string{"vocab"}, args...)...)
	if code != 0 {
		t.Fatalf("vocab %v exit = %d, want 0:\n%s", args, code, out)
	}
	// One member per LINE is the contract (a repeat spelling carries spaces).
	return strings.Split(strings.TrimRight(out, "\n"), "\n")
}

// With no argument, vocab lists every registered vocabulary name — the app
// registry's names plus the cli-owned `commands` and `schemas`.
func TestVocabListsNames(t *testing.T) {
	got := vocabLines(t)
	want := map[string]bool{"commands": true, "schemas": true}
	for name := range app.Vocabularies() {
		want[name] = true
	}
	if len(got) != len(want) {
		t.Fatalf("vocab lists %d names, want %d: %v", len(got), len(want), got)
	}
	for _, n := range got {
		if !want[n] {
			t.Errorf("vocab lists unknown name %q", n)
		}
	}
}

// Each named vocabulary prints the owning registry's members verbatim, one per
// line — the contract scripts/check-docs-vocab.sh consumes.
func TestVocabMembersMatchRegistries(t *testing.T) {
	for name, want := range app.Vocabularies() {
		if got := vocabLines(t, name); !reflect.DeepEqual(got, want) {
			t.Errorf("vocab %s = %v, want %v", name, got, want)
		}
	}
	if got := vocabLines(t, "lint-codes"); !reflect.DeepEqual(got, core.LintCodeList()) {
		t.Errorf("vocab lint-codes = %v, want core.LintCodeList()", got)
	}
}

// The commands vocabulary is the visible cobra tree: real commands present
// (vocab itself among them — the docs send the reader to it, so it is
// contract), the hidden README generator (commands) and cobra furniture absent.
func TestVocabCommands(t *testing.T) {
	got := vocabLines(t, "commands")
	set := map[string]bool{}
	for _, n := range got {
		set[n] = true
	}
	for _, mustHave := range []string{"init", "add", "ls", "next", "config", "sync", "version", "vocab"} {
		if !set[mustHave] {
			t.Errorf("vocab commands is missing %q: %v", mustHave, got)
		}
	}
	for _, mustNot := range []string{"commands", "help", "completion"} {
		if set[mustNot] {
			t.Errorf("vocab commands must not list %q (hidden/furniture): %v", mustNot, got)
		}
	}
}

// An unknown vocabulary name is exit 2 with the known names in candidates —
// the same did-you-mean contract as an unknown lane or lint code, so a typo in
// the guard's manifest fails loudly instead of checking nothing.
func TestVocabUnknownNameIsExit2WithCandidates(t *testing.T) {
	fe, _ := runErr(t, "vocab", "lint-code")
	if fe == nil {
		t.Fatal("vocab lint-code should fail")
	}
	if fe.Code != core.CodeValidation {
		t.Fatalf("exit = %d, want %d", fe.Code, core.CodeValidation)
	}
	found := false
	for _, c := range fe.Candidates {
		if c == "lint-codes" {
			found = true
		}
	}
	if !found {
		t.Errorf("candidates should include lint-codes: %v", fe.Candidates)
	}
}

// The lanes are the board's words, not furrow's, so a caller who asks for them
// here is told the command that prints them, and its answer holds both kinds.
func TestVocabSendsTheLanesToBoard(t *testing.T) {
	t.Chdir(t.TempDir())
	mustRun(t, "init")
	for _, name := range []string{"lane", "lanes", "status", "statuses", "epic-lanes"} {
		fe, _ := runErr(t, "vocab", name)
		if fe == nil {
			t.Errorf("vocab %s should fail", name)
			continue
		}
		if fe.Code != core.CodeValidation || fe.Kind != core.KindValidation {
			t.Errorf("vocab %s: exit %d, kind %q; want %d, %q", name, fe.Code, fe.Kind, core.CodeValidation, core.KindValidation)
		}
		if !strings.Contains(fe.Msg, "`furrow board`") || !strings.Contains(fe.Msg, "config.toml") {
			t.Errorf("vocab %s does not say where the lanes are: %s", name, fe.Msg)
		}
		if !reflect.DeepEqual(fe.Candidates, []string{"furrow board"}) {
			t.Errorf("vocab %s: candidates = %q, want the line to type", name, fe.Candidates)
		}
	}
	out := mustRun(t, "board", "--json")
	var b struct {
		Lanes     []string `json:"lanes"`
		EpicLanes []string `json:"epic_lanes"`
	}
	if err := json.Unmarshal([]byte(out), &b); err != nil || len(b.Lanes) == 0 || len(b.EpicLanes) == 0 {
		t.Errorf("board --json has no `lanes` or no `epic_lanes` (%v):\n%s", err, out)
	}
}

// Every line of config-keys is a key `config set` takes: what it refuses, if
// anything, is the value.
func TestVocabConfigKeysAreKeysOfConfigSet(t *testing.T) {
	t.Chdir(t.TempDir())
	mustRun(t, "init")
	if fe, _ := runErr(t, "config", "set", "lanes", "x"); fe == nil || !strings.Contains(fe.Msg, "unknown config key") {
		t.Fatalf("a section is no key, and the refusal this test looks for has other words: %v", fe)
	}
	for _, key := range vocabLines(t, "config-keys") {
		if fe, _ := runErr(t, "config", "set", key, "x"); fe != nil && strings.Contains(fe.Msg, "unknown config key") {
			t.Errorf("vocab config-keys lists %q, and config set answers: %s", key, fe.Msg)
		}
	}
}

// --json emits the members as a JSON array (the wherever-furrow-emits-JSON
// rule holds for hidden tooling too).
func TestVocabJSON(t *testing.T) {
	out, code := run(t, "vocab", "revisit-codes", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, want 0:\n%s", code, out)
	}
	var got []string
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("vocab --json is not a JSON array: %v\n%s", err, out)
	}
	if !reflect.DeepEqual(got, core.RevisitCodeList()) {
		t.Errorf("vocab revisit-codes --json = %v, want core.RevisitCodeList()", got)
	}
}
