package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gittest"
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

// An autostash entry whose changes are all here is one to drop: popped, git
// refuses it over the same changes, or merges old text into newer. Beside one
// that has a change this checkout lacks, each is told of with its own way out.
func TestSyncNamesAStashThatIsACopyAsOneToDrop(t *testing.T) {
	clone := initGitBoard(t)
	git := gittest.GitOrSkip(t)
	gitAt := func(args ...string) string { return gittest.RunGit(t, git, clone, args...) }
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(clone, "notes.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := func() {
		t.Helper()
		gitAt("stash", "store", "-m", "autostash", strings.TrimSpace(gitAt("stash", "create")))
	}
	write("base\n")
	gitAt("add", "notes.md")
	gitAt("commit", "-q", "-m", "seed notes")
	gitAt("push", "-q")
	stash := "`git -C " + core.ShellQuote(os.Getenv(app.EnvDir)) + " stash "

	write("base\nmine\n")
	store()
	stdout, stderr := mustSplit(t, "sync")
	want := "note: 1 autostash entry is a copy of changes this checkout has already — stash@{0}: notes.md\n" +
		"  " + stash + "drop 'stash@{0}'` removes it\n"
	if stderr != want || !strings.HasSuffix(stdout, " pending_stash=1\n") {
		t.Errorf("sync with a copy in the stash: stdout %q, stderr:\n%s\nwant:\n%s", stdout, stderr, want)
	}

	// An older entry, of a change that is nowhere else.
	write("base\nlost\n")
	store()
	write("base\nmine\n")
	stdout, stderr = mustSplit(t, "sync", "--json")
	for _, line := range []string{
		"warning: 1 autostash entry holds uncommitted changes that git stashed for a rebase and did not put back — stash@{0}: notes.md\n  " +
			stash + "pop <entry>` puts an entry's changes back; ",
		"note: 1 autostash entry is a copy of changes this checkout has already — stash@{1}: notes.md\n  " + stash + "drop <entry>` removes one; ",
	} {
		if !strings.Contains(stderr, line) {
			t.Errorf("sync with one entry of each kind:\n%s\nwant in it:\n%s", stderr, line)
		}
	}
	var got struct {
		Complete bool `json:"complete"`
		Pending  []struct {
			Ref  string `json:"ref"`
			Copy *bool  `json:"copy"`
		} `json:"pending_stash"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Pending) != 2 || got.Pending[0].Copy != nil || got.Pending[1].Copy == nil || !*got.Pending[1].Copy || got.Complete {
		t.Errorf("sync --json = %s\nwant copy on stash@{1} alone, and not complete", stdout)
	}

	// The commands as the two lines word them.
	gitAt("stash", "drop", "-q", "stash@{1}")
	gitAt("checkout", "HEAD", "--", "notes.md")
	gitAt("stash", "pop", "-q", "stash@{0}")
	if _, stderr := mustSplit(t, "sync"); stderr != "" {
		t.Errorf("sync with the stash empty said:\n%s", stderr)
	}
}

// What the note of a cleared rebase says of its changes agrees with what is
// said of the entry that has them.
func TestClearedRebaseNoteAgreesWithTheEntry(t *testing.T) {
	c := app.ClearedRebase{Autostash: "abc123", Stashed: true}
	for _, tc := range []struct {
		entry app.StashEntry
		want  string
	}{
		{app.StashEntry{Commit: "abc123", Copy: true}, "are in this checkout again, and the stash has a copy of them"},
		{app.StashEntry{Commit: "abc123"}, "are not all in the working tree, so they are now in the stash"},
		{app.StashEntry{Commit: "def456", Copy: true}, "are not all in the working tree, so they are now in the stash"},
	} {
		if got := clearedRebaseNote(c, []app.StashEntry{tc.entry}); !strings.Contains(got, tc.want) {
			t.Errorf("clearedRebaseNote(%+v) = %q; want it to say %q", tc.entry, got, tc.want)
		}
	}
}
