package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// What a sync waits for is a note on stderr, said while it waits, and under
// --json the progress object on stdout stays the only thing there (t-es53).
// Serial: initGitBoard sets the environment.
func TestSyncSaysOnStderrWhatItWaitsFor(t *testing.T) {
	initGitBoard(t)
	addTask(t, "a task")
	holdBoard(t)

	fe, stdout, stderr := execBehindLock(t, "", "--json", "sync")
	if fe == nil || fe.Kind != core.KindBoardBusy {
		t.Fatalf("sync behind a held board lock = %+v, want board-busy", fe)
	}
	// One note, about the lock: the fetch before it runs git, and the clock
	// stands still meanwhile. The envelope is Execute's to print.
	if want := "note: sync has waited 10s for the board's write lock, "; !strings.HasPrefix(stderr, want) || strings.Count(stderr, "\n") != 1 {
		t.Errorf("stderr = %q, want one line that begins %q", stderr, want)
	}
	var prog map[string]any
	if err := json.Unmarshal([]byte(stdout), &prog); err != nil {
		t.Errorf("stdout is not the progress object alone: %v\n%s", err, stdout)
	}
}
