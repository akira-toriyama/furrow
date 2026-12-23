package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// `sync --help` is where an agent reads the progress object's keys and the
// failure kinds it must branch on; both are closed vocabularies, and the help
// had lost two keys (foreign_files, switches) and never named three kinds
// (sync-op-in-progress, no-git-repo, git-missing).
func TestSyncHelpNamesEveryProgressKeyAndSyncKind(t *testing.T) {
	initStore(t)
	help := mustRun(t, "sync", "--help")
	for _, key := range app.Vocabularies()["sync-progress-keys"] {
		if !strings.Contains(help, key) {
			t.Errorf("sync --help does not name progress key %q", key)
		}
	}
	for _, kind := range core.ErrorKindList() {
		named := strings.HasPrefix(kind, "sync-") || kind == core.KindGitMissing || kind == core.KindNoGitRepo || kind == core.KindBodyConflictMarker
		if named && !strings.Contains(help, kind) {
			t.Errorf("sync --help does not name failure kind %q", kind)
		}
	}
}

// How long a sync goes on by itself is what a caller sets its own timeout
// against, so the help states both bounds, as the policy has them.
func TestSyncHelpStatesHowLongARefusedPushIsRetried(t *testing.T) {
	initStore(t)
	retries, wait := app.PushRetryBounds()
	want := fmt.Sprintf("up to %d more times, with waits of %s in all", retries, wait)
	if help := mustRun(t, "sync", "--help"); !strings.Contains(help, want) {
		t.Errorf("sync --help does not say %q", want)
	}
}
