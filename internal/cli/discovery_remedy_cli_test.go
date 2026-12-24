package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// t-1dre: the discovery give-up error used to say "run `furrow init`"
// unconditionally — on a machine WITH configured boards that advice grows a
// stray local board that shadows the central one (the incident this repo's
// .gitignore memorializes), and it contradicted doctor's own dir-unresolved
// wording for the same state. The remedy now depends on the machine.
func TestDiscoveryErrorRemedyMatchesMachineState(t *testing.T) {
	real := initGlobalConfig(t) // one real [[board]] with scopes elsewhere
	t.Setenv(app.EnvDir, "")
	t.Setenv(app.EnvBoard, "")
	t.Chdir(t.TempDir()) // outside every scope, no local .furrow anywhere up

	fe, _ := runErr(t, "ls")
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("out-of-scope ls must be exit 2, got %+v", fe)
	}
	if strings.Contains(fe.Msg, "run `furrow init`") {
		t.Errorf("a machine WITH boards must not be steered to init: %q", fe.Msg)
	}
	for _, want := range []string{"scopes", "FURROW_BOARD"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("remedy must mention %q, got: %q", want, fe.Msg)
		}
	}
	found := false
	for _, c := range fe.Candidates {
		if c == real {
			found = true
		}
	}
	if !found {
		t.Errorf("candidates must name the configured board path %q, got %v", real, fe.Candidates)
	}

	if err := os.MkdirAll(filepath.Join(testutil.ConfigHome(t), "furrow"), 0o755); err != nil {
		t.Fatal(err)
	}
	fe, _ = runErr(t, "ls")
	if fe == nil || !strings.Contains(fe.Msg, "furrow init") {
		t.Errorf("a board-less machine keeps the init remedy, got %+v", fe)
	}
}

// The init an error names is run by pasting it, or taken from candidates, so a
// directory whose path holds a space is one word of it.
func TestTheInitAnErrorNamesTakesAPathWithASpace(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "my work")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(repo, app.DirName)
	for name, refused := range map[string]func() *core.Error{
		"the store given to init": func() *core.Error {
			t.Setenv(app.EnvDir, "")
			fe, _ := runErr(t, "init", store)
			return fe
		},
		"a store not made yet": func() *core.Error {
			t.Setenv(app.EnvDir, store)
			fe, _ := runErr(t, "ls")
			return fe
		},
	} {
		fe := refused()
		if fe == nil || len(fe.Candidates) != 1 || !strings.Contains(fe.Msg, "`"+fe.Candidates[0]+"`") {
			t.Fatalf("%s: want a refusal that names one command, got %+v", name, fe)
		}
		if got, want := shellWords(fe.Candidates[0]), []string{"furrow", "init", repo}; !slices.Equal(got, want) {
			t.Errorf("%s: the command is %q, want %q", name, got, want)
		}
	}
}
