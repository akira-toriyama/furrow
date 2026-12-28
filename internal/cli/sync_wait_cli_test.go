package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// What a sync waits for is a note on stderr, said while it waits, and under
// --json the progress object on stdout stays the only thing there (t-es53).
// Serial: the waits are package vars, and initGitBoard sets the environment.
func TestSyncSaysOnStderrWhatItWaitsFor(t *testing.T) {
	savedNote, savedLock := app.WaitNoteAfter, app.BoardLockWait
	app.WaitNoteAfter, app.BoardLockWait = 30*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { app.WaitNoteAfter, app.BoardLockWait = savedNote, savedLock })
	initGitBoard(t)
	addTask(t, "a task")
	holdBoard(t)

	fe, stdout, stderr := execCLI(t, "", "--json", "sync")
	if fe == nil || fe.Kind != core.KindBoardBusy {
		t.Fatalf("sync behind a held board lock = %+v, want board-busy", fe)
	}
	// Every line is a note, and one names the lock (on a loaded machine the
	// fetch can last 30ms too). The envelope is Execute's to print.
	named := false
	for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if !strings.HasPrefix(line, "note: sync has waited ") {
			t.Errorf("stderr line %q, want it to begin \"note: sync has waited \"", line)
		}
		named = named || strings.Contains(line, " for the board's write lock")
	}
	if !named {
		t.Errorf("stderr = %q, want a note that names the board's write lock", stderr)
	}
	var prog map[string]any
	if err := json.Unmarshal([]byte(stdout), &prog); err != nil {
		t.Errorf("stdout is not the progress object alone: %v\n%s", err, stdout)
	}
}
