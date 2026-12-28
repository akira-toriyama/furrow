package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// All a failed fetch printed comes before the envelope and is in its details,
// as for a push. The message has the first line alone, and that can be a
// warning that has nothing to do with the refusal.
func TestSyncRelaysWhatAFailedFetchPrinted(t *testing.T) {
	clone := initGitBoard(t)
	git := gittest.GitOrSkip(t)
	const first, second = "The key agent has no identity for this host", "git@host: Permission denied (publickey)."
	ssh := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\necho '"+first+"' >&2\necho '"+second+"' >&2\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", "'"+ssh+"'")
	gittest.RunGit(t, git, clone, "remote", "set-url", "origin", "ssh://git@host/x.git")

	fe, _, stderr := execCLI(t, "", "sync")
	if fe == nil || fe.Kind != core.KindGitFailed {
		t.Fatalf("sync = %+v; want git-failed", fe)
	}
	said := first + "\n" + second + "\n"
	if !strings.Contains(stderr, "note: git fetch said:\n"+said) {
		t.Errorf("stderr:\n%s\nwant both lines after `git fetch said:`", stderr)
	}
	d, _ := fe.Details.(map[string]any)
	if text, _ := d["stderr"].(string); d["command"] != "git fetch" || !strings.HasPrefix(text, said) {
		t.Errorf("details = %v; want the command and both lines", fe.Details)
	}
}
