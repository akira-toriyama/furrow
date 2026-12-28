package cli

import (
	"bytes"
	"context"
	"io"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/spf13/cobra"
)

// A read of the board takes no lock, so a `sync` in the same checkout can have
// git rewriting the files under it. app's steady.go has what that did and how a
// read tells; this file is the CLI's half. A read holds back what it prints,
// and when a pull began or ended while it ran, the run is thrown away and the
// command runs again, from the open. Every read gets this at the one place
// they all open the board, and a command that loads the store several times
// answers from one board, not from two.
//
// Run again, and not answered with a retryable error: the caller would do
// just that, and a team of agents that reads one checkout while another
// member syncs it would meet the error daily.

// readRun is the read the running command has open, nil when it is none.
// steadyRuns says that runSteady is the caller: only it lets the output go
// again, so nothing else may have it held (a test that opens the board
// itself). Package vars for the reason autoCommitApp is one.
var (
	readRun    *heldRead
	steadyRuns bool
)

// heldRead is one run of a read: the board it opened, the writers it took
// out and errOut from, and what the command printed to them, in order.
type heldRead struct {
	a           *app.App
	out, errOut io.Writer
	printed     []heldPrint
}

type heldPrint struct {
	toErr bool
	text  []byte
}

type heldWriter struct {
	run   *heldRead
	toErr bool
}

func (w heldWriter) Write(p []byte) (int, error) {
	w.run.printed = append(w.run.printed, heldPrint{w.toErr, bytes.Clone(p)})
	return len(p), nil
}

// readsBoard reports whether cmd is a read of the board: it takes no lock,
// and is neither of the two that do not lock for another reason
// (TestEveryCommandIsClassifiedForTheBoardLock has the list).
func readsBoard(cmd *cobra.Command) bool {
	if cmd == nil || lockingCommand(cmd) {
		return false
	}
	top, _ := topLevel(cmd)
	return top != "sync" && top != "init"
}

// beginRead opens the running command's read of a, if it is one: the wait for
// a pull in progress, and the hold on its output. A command that opens the
// board twice reads once.
func beginRead(cmd *cobra.Command, a *app.App) error {
	if !steadyRuns || readRun != nil || !readsBoard(cmd) {
		return nil
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := a.BeginRead(ctx); err != nil {
		return err
	}
	readRun = &heldRead{a: a, out: out, errOut: errOut}
	out, errOut = heldWriter{readRun, false}, heldWriter{readRun, true}
	if testReadOpened != nil {
		testReadOpened()
	}
	return nil
}

// testReadOpened, when set, runs once a read has opened: how the tests have a
// pull go by under one. Production never sets it.
var testReadOpened func()

// end gives the writers back, and prints what was held if the run is kept.
func (r *heldRead) end(keep bool) {
	out, errOut = r.out, r.errOut
	if !keep {
		return
	}
	for _, p := range r.printed {
		w := out
		if p.toErr {
			w = errOut
		}
		_, _ = w.Write(p.text)
	}
}

// runSteady runs the command line on a root that newRoot makes, and runs a
// read again while a pull went by under it. The answer of the fifth such run
// is board-busy: a checkout pulled into that often has a sync in a loop.
//
// A run that is thrown away leaves nothing: a read writes no file and reads
// no stdin, and its App, with the notes it queued, goes with it.
func runSteady(ctx context.Context, newRoot func() *cobra.Command) error {
	steadyRuns = true
	defer func() { steadyRuns = false }()
	for try := 1; ; try++ {
		err := runRoot(ctx, newRoot())
		run := readRun
		readRun = nil
		if run == nil {
			return err
		}
		if ctx.Err() != nil || run.a.ReadSteady() {
			run.end(true)
			return err
		}
		run.end(false)
		autoCommitApp = nil
		if try == app.ReadTries {
			return run.a.ReadNeverSteady()
		}
	}
}
