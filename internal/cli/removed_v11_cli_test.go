package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// v11 removed `migrate`, the board [alias] table, [labels].required and the
// user-config `label` (t-sxf6). A board config that still carries the removed
// tables keeps working: the names are ordinary unknown keys, lint names their
// lines (config-clamp), and nothing reads them — an alias no longer runs and a
// label-less task is no longer refused.
func TestRemovedV11SurfacesAreGoneAndLeftoverKeysAreNamed(t *testing.T) {
	initStore(t)

	for _, name := range []string{"migrate", "triage"} {
		fe, _ := runErr(t, name)
		if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindUnknownSubcommand {
			t.Errorf("`furrow %s` want exit 2 kind unknown-subcommand, got %+v", name, fe)
		}
	}

	cfgPath := filepath.Join(os.Getenv(app.EnvDir), "config.toml")
	cfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"[alias]", "[labels]"} {
		if strings.Contains(string(cfg), gone) {
			t.Errorf("the init template still carries %s", gone)
		}
	}
	leftover := string(cfg) + "\n[labels]\nrequired = true\n\n[alias]\ntriage = \"ls --lane inbox\"\n"
	if err := os.WriteFile(cfgPath, []byte(leftover), 0o644); err != nil {
		t.Fatal(err)
	}

	// Nothing honours the leftovers.
	addTask(t, "no label, and that is fine")
	if fe, _ := runErr(t, "triage"); fe == nil || fe.Kind != core.KindUnknownSubcommand {
		t.Errorf("a leftover [alias] entry must not run, got %+v", fe)
	}
	for _, key := range []string{"alias.triage", "labels.required"} {
		fe, _ := runErr(t, "config", "set", key, "true")
		if fe == nil || fe.Code != core.CodeValidation || len(fe.Candidates) == 0 {
			t.Errorf("config set %s want exit 2 with the key vocabulary, got %+v", key, fe)
		}
	}

	// lint names each leftover table by file and line, as a warning.
	ps, code := lintProblems(t, "--code", "config-clamp")
	if code != int(core.CodeOK) || len(ps) != 2 {
		t.Fatalf("lint want two config-clamp warnings and exit 0, got exit %d: %+v", code, ps)
	}
	for i, key := range []string{`unknown key "labels"`, `unknown key "alias"`} {
		if ps[i].Severity != core.SevWarn || !strings.Contains(ps[i].Msg, "config.toml:") || !strings.Contains(ps[i].Msg, key) {
			t.Errorf("finding %d = %+v, want a warning naming config.toml:<line> and %s", i, ps[i], key)
		}
	}

	// The board read no longer reports the removed settings.
	var board map[string]json.RawMessage
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "board")), &board); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"default_label", "labels_required"} {
		if _, ok := board[key]; ok {
			t.Errorf("board --json still carries %q", key)
		}
	}
}
