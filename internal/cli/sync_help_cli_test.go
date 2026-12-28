package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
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

// The help says what a sync prints while it waits and where it stops waiting,
// as the values have them (t-es53).
func TestSyncHelpStatesTheWaitNoteAndTheLimits(t *testing.T) {
	initStore(t)
	help := strings.Join(strings.Fields(mustRun(t, "sync", "--help")), " ")
	for _, want := range []string{
		fmt.Sprintf("A wait that lasts %s", core.SpokenDuration(app.WaitNoteAfter)),
		fmt.Sprintf("`sync has waited %s for …`", core.SpokenDuration(app.WaitNoteAfter)),
		fmt.Sprintf("The fetch is stopped after %s and the push after %s, its pre-push hook included", core.SpokenDuration(app.FetchLimit), core.SpokenDuration(app.PushLimit)),
		"details.fields the disputed fields of each shard (`meta.<key>` for a key of `meta`)",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("sync --help does not say %q", want)
		}
	}
}
