package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// assertSaid fails unless err is git-failed with command and every one of
// lines in its details.
func assertSaid(t *testing.T, err error, command string, lines ...string) {
	t.Helper()
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed {
		t.Fatalf("err = %v; want git-failed", err)
	}
	d, _ := fe.Details.(map[string]any)
	said, _ := d["stderr"].(string)
	if d["command"] != command {
		t.Errorf("details.command = %v, want %q", d["command"], command)
	}
	for _, line := range lines {
		if !strings.Contains(said, line) {
			t.Errorf("details.stderr = %q; want %q in it", said, line)
		}
	}
}

// A fetch that failed said the first line of what git printed and no more: an
// ssh that warned of one thing before it was refused for another had its
// refusal nowhere in the error, where `furrow sync --help` promises all of it.
func TestFetchSaysAllThatGitPrinted(t *testing.T) {
	git := gittest.GitOrSkip(t)
	repo := initRepo(t, git)
	const first, second = "The key agent has no identity for this host", "git@host: Permission denied (publickey)."
	ssh := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\necho '"+first+"' >&2\necho '"+second+"' >&2\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The variable and not core.sshCommand, which one set outside overrides.
	t.Setenv("GIT_SSH_COMMAND", "'"+ssh+"'")
	gittest.RunGit(t, git, repo, "remote", "add", "origin", "ssh://git@host/x.git")
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	assertSaid(t, r.Fetch(context.Background(), "origin", 0), CommandFetch, first, second)
}

// The same for the two places that run `git add`, whose first line names one
// file of those it could not take.
func TestAddSaysAllThatGitPrinted(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	repo := initRepo(t, git)
	file := filepath.Join(repo, "locked.txt")
	if err := os.WriteFile(file, []byte("text\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(file); err == nil {
		t.Skip("this user reads every file")
	}
	r, err := Open(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"Commit": r.Commit(context.Background(), "m", "locked.txt"),
		"Stage":  r.Stage(context.Background(), "locked.txt"),
	} {
		t.Run(name, func(t *testing.T) {
			assertSaid(t, err, CommandAdd, "Permission denied", "fatal: ")
		})
	}
}
