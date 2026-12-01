package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `config set` on the board's config.toml is a board write: one commit of its
// own, named after the command and, on a clean tree, carrying config.toml
// alone (t-cjtb: it used to leave ` M .furrow/config.toml` behind until the
// next mutator's commit took it in under that mutator's subject). A set to
// the value the file already holds changes no byte, so on a clean tree there
// is nothing to commit.
func TestAutoCommit_ConfigSetCommits(t *testing.T) {
	gitAt, commitCount := autoCommitBoard(t)
	before := commitCount()
	if out, code := run(t, "config", "set", "lanes.default", "backlog"); code != 0 {
		t.Fatalf("config set exit %d:\n%s", code, out)
	}
	if got := commitCount(); got != before+1 {
		t.Errorf("want exactly one autocommit after `config set`, commit count %d -> %d", before, got)
	}
	if s := strings.TrimSpace(gitAt("status", "--porcelain")); s != "" {
		t.Errorf("board must be clean after config set (its config.toml write was left behind):\n%s", s)
	}
	if subj := strings.TrimSpace(gitAt("log", "-1", "--format=%s")); !strings.HasSuffix(subj, "furrow config set") {
		t.Errorf("commit subject = %q, want it to end in `furrow config set`", subj)
	}
	if files := strings.TrimSpace(gitAt("show", "--name-only", "--format=", "HEAD")); files != ".furrow/config.toml" {
		t.Errorf("config set's autocommit must carry config.toml and nothing else, got:\n%s", files)
	}

	before = commitCount()
	if out, code := run(t, "config", "set", "lanes.default", "backlog"); code != 0 || !strings.Contains(out, "unchanged") {
		t.Fatalf("a repeated config set must report unchanged (exit %d):\n%s", code, out)
	}
	if got := commitCount(); got != before {
		t.Errorf("an unchanged config set on a clean tree must not commit; commit count %d -> %d", before, got)
	}
}

// The `config` entry of mutatingCommands covers every `config` subcommand,
// because the hook is keyed by the top-level name. The forms that never write
// the board open no App, so the hook has nothing to flush for them: a
// pre-dirty machine file (a board-level .gitignore, exactly what a flush
// would sweep) stays uncommitted across each. Every form gets a board of its
// own, since one flush would leave a clean tree to the forms after it.
//
// A subcommand without a row fails the test: one that opens the App for
// anything other than the board write commits a pre-dirty tree under its own
// name, so it has to call disarmAutoCommit and be run here.
//
// bite-exempt: pins what the `config` entry must not change — these forms did
// not commit before it either.
func TestAutoCommit_ConfigArmsOffTheBoardDoNotCommit(t *testing.T) {
	rows := []struct {
		sub  string // the `config` subcommand the row runs; "" is the bare `config`
		args []string
	}{
		{"set", []string{"config", "set", "--user", "session.guard", "warn"}},
		{"path", []string{"config", "path"}},
		{"", []string{"config"}},
	}
	// `init` cannot be run to a commit: it refuses (exit 2, so the hook never
	// runs) where a user config exists, and autocommit is on only through one.
	covered := map[string]bool{"init": true}
	for _, r := range rows {
		covered[r.sub] = true
	}
	for _, top := range newRootCmd().Commands() {
		if top.Name() != "config" {
			continue
		}
		for _, sub := range top.Commands() {
			if !covered[sub.Name()] {
				t.Errorf("`config %s` has no row in this test: add one, and make the subcommand call disarmAutoCommit if it opens the App without writing the board", sub.Name())
			}
		}
	}

	for _, r := range rows {
		t.Run(strings.Join(r.args, " "), func(t *testing.T) {
			fx := autoCommitLayout(t, "central", true)
			t.Chdir(fx.work)
			if err := os.WriteFile(filepath.Join(fx.board, ".gitignore"), []byte("scratch/\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			before := fx.commitCount()
			if out, code := run(t, r.args...); code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := fx.commitCount(); got != before {
				t.Errorf("must not autocommit; commit count %d -> %d", before, got)
			}
			if s := strings.TrimSpace(fx.gitAt("status", "--porcelain")); !strings.Contains(s, ".gitignore") {
				t.Errorf("the pre-dirty .gitignore must still be uncommitted:\n%s", s)
			}
		})
	}
}
