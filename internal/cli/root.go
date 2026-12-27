// Package cli is the cobra adapter — furrow's command-line presentation layer.
// It parses flags, calls internal/app for every mutation/query, and renders the
// result (human table on a TTY, JSON with --json). It holds no task logic: that
// all lives in app/core. See docs/architecture.md.
package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/version"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// global flags
var (
	flagJSON   bool
	flagNDJSON bool
)

// autoCommitApp carries the *app.App a mutating command opened (via openApp) to
// whichever end the run reaches: the root PersistentPostRunE on success,
// classifyFailure on failure. Both settle its writes (settleWrites). furrow
// runs one command per process, so a package var is enough (and matches this
// file's flagJSON/errOut style); each end consumes it (sets nil) so a later
// non-store command never sees a stale App.
var autoCommitApp *app.App

// mutatingCommands names the subcommands that write to the store — the set the
// autocommit post-run hook fires for. Reads and diagnostics write nothing, so
// they are absent; so are, deliberately, `init` (it creates the store
// this hook would commit INTO, and never opens an App, so an entry for it
// could not fire) and `sync` itself (its own git ritual). `edit` is in: its
// --body, --body-file and --replace arms are store writes like note's (it was
// missing here, so a body they wrote landed neither committed nor journaled
// while `furrow note` beside it was — t-m0v2); its $EDITOR / print-the-path arms write nothing
// in-process and disarm the hook themselves (disarmAutoCommit). `config` is in
// for the one arm that writes the board, `config set` on the board's
// config.toml (t-cjtb: left out, the edit stayed uncommitted until the next
// mutator's commit carried it under that mutator's subject). The entry covers
// the whole `config` subtree, and the other arms (`set --user`, `path`,
// `init`) stay out of the hook only because they never call openApp: an arm
// added to `config` that opens the App for anything other than that write
// must disarm. A command missing here simply does not autocommit its own
// change — it rides in on the next mutating command's commit — a graceful
// degradation, never data loss.
var mutatingCommands = map[string]bool{
	"add": true, "note": true, "reconcile": true, "attach": true, "edit": true, "done": true,
	"move": true, "set": true, "check": true, "epic": true,
	"apply": true, "archive": true,
	"unarchive": true, "rm": true, "tidy": true, "upgrade": true, "config": true,
}

// lockingCommand reports whether cmd takes the board lock when it opens the
// board (openApp): every command that writes the store, which is the
// autocommit set. The lock is what makes two writers take turns instead of
// the later one silently undoing the earlier (app.LockBoard).
//
// It is keyed by the top-level name, like the autocommit hook, so a writer's
// read-only arm (a selection preview)
// takes the lock too — for the milliseconds the read lasts, which costs
// nothing and keeps the rule one line. The exceptions are the pure reads
// under `epic`, the one subtree that mixes whole read commands with writers.
// `sync` is absent on purpose: it takes the lock itself and lets go before
// its push (app.Sync), where a lock taken here would be held to the end.
// TestEveryCommandIsClassifiedForTheBoardLock makes a new command choose.
func lockingCommand(cmd *cobra.Command) bool {
	if cmd == nil {
		return false
	}
	top, path := topLevel(cmd)
	return mutatingCommands[top] && !lockFreeReads[path]
}

// lockFreeReads are the read commands that live under a writing top-level
// name (see lockingCommand).
var lockFreeReads = map[string]bool{"epic ls": true, "epic show": true, "epic search": true}

// runningCmd is the command this process is running, recorded by the root
// PersistentPreRunE so openApp can tell a writer from a reader without every
// RunE passing itself in; boardUnlock releases the board lock the running
// command holds (nil = none). Package vars for the reason autoCommitApp is
// one: one command per process.
var (
	runningCmd  *cobra.Command
	runningArgs []string
	// commandLine is the argument list the root parses. cobra hands a
	// flag-error hook the error and the command, never the arguments.
	commandLine []string
	// stdinRead is what the running command has read on stdin (readStdin), for
	// the failure that comes after it: LockBoardAfterStdin and
	// keepRefusedStdin keep it.
	stdinRead   []byte
	boardUnlock func()
	// boardLockCmd is the command that took boardUnlock's lock — how openApp
	// tells a lock a finished command left behind from the running one's own.
	boardLockCmd *cobra.Command
	// heldCopyWarning is the warning that the board is a git worktree's copy
	// (app.CopyWarning), while the running command is one that writes: the
	// refusal of the write says the same, so it is printed only when the
	// command ends another way (sayCopyWarning).
	heldCopyWarning string
)

// sayCopyWarning prints the held warning, once.
func sayCopyWarning() {
	if heldCopyWarning != "" {
		stderrWarn(heldCopyWarning)
		heldCopyWarning = ""
	}
}

// noteHiddenBoard is the one stderr line a writing command prints while a
// repo-local board hides the central board configured for the cwd
// (app.HiddenBoard): once per command, where the board lock is taken, so
// every writer says it and no reader does. The write itself is untouched —
// hiding a central board on purpose is a supported layout.
func noteHiddenBoard(a *app.App, cwd string) {
	if hidden := a.HiddenBoard(cwd); hidden != "" {
		stderrNote(fmt.Sprintf("this command writes the repo-local board %s, which hides the central board %s configured for this directory (`furrow doctor`: scope-shadowed) — FURROW_DIR=%s reaches the central board from here", a.Dir, hidden, hidden))
	}
}

// releaseBoardLock gives up the board lock the running command holds, if any.
// The process's exit would do it too; this is for the callers that outlive
// the write — `edit` before it hands the terminal to $EDITOR — and for the
// in-process test harness, which runs many commands in one process.
func releaseBoardLock() {
	if boardUnlock != nil {
		boardUnlock()
		boardUnlock, boardLockCmd = nil, nil
	}
}

// disarmAutoCommit tells the root PersistentPostRunE that the command which
// opened the App wrote nothing in-process after all, so neither the autocommit
// flush nor the body journal runs for it. The one caller is `edit`'s editor /
// path-printing arm: the gate is keyed by command name, the name is a mutator
// for its --body arm, and firing the flush here would sweep a pre-dirty tree
// into a commit named after a command that changed nothing.
func disarmAutoCommit() { autoCommitApp = nil }

// operandAnnotation marks a flag whose value is an operand of its command, as
// a positional arg is: `epic done --activate` names the epic the command opens.
// The autocommit subject echoes a marked flag (app's autoCommitMessage says
// how) and no other. The subject names operands, not the files a commit
// holds: a command can write shards it does not name (a placement respacing
// a lane), and a named epic can need no write (a next epic already active).
const operandAnnotation = "furrow-operand"

// autoCommitOperands is the set flags marked operandAnnotation, for the
// autocommit subject.
func autoCommitOperands(cmd *cobra.Command) []app.FlagOperand {
	var ops []app.FlagOperand
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if _, ok := f.Annotations[operandAnnotation]; ok {
			ops = append(ops, app.FlagOperand{Flag: f.Name, Value: f.Value.String()})
		}
	})
	return ops
}

// Execute builds the root command, runs it, and maps the result to furrow's
// exit-code contract:
//
//	0 ok / 1 ran, answer negative / 2 refused, fix and re-run / 3+ internal|environment
//	(130/143 when a SIGINT/SIGTERM interrupted a sync — see below)
//
// On a non-zero exit it prints {"error":{...}} to stderr. It is the only place
// that calls os.Exit-worthy logic; main is just os.Exit(cli.Execute()).
//
// Signals: the root context is cancelled on the first SIGINT/SIGTERM, which
// unwinds any in-flight subprocess (e.g. `furrow sync`'s git via
// exec.CommandContext) gracefully. Once cancelled, the default signal
// disposition is restored, so a SECOND Ctrl-C hard-kills a wedged process
// instead of being swallowed. When such a signal is what interrupted the run
// (the returned error is "sync-interrupted"), Execute returns 128+signal by
// Unix convention — 130 for SIGINT, 143 for SIGTERM — instead of the interior
// exit 3, keeping the error id/message (and its retryable meaning) unchanged. A
// deliberate sync-conflict is not a cancellation, so it keeps its exit 3.
func Execute() int {
	ctx, caught, stop := installSignalTrap(context.Background())
	defer stop()

	commandLine = os.Args[1:]
	err := runSteady(ctx, newRootCmd)
	// After everything that reads or writes the board: the post-run hook on
	// success, classifyFailure's notes on failure.
	defer releaseBoardLock()
	if err == nil {
		return int(core.CodeOK)
	}
	fe := classifyFailure(err)
	// Remap a signal-caused interruption to 128+signal, leaving the envelope's
	// code field consistent with the process exit code.
	fe.Code = interruptedExitCode(fe, caught.Load())
	renderError(fe)
	return int(fe.Code)
}

// asFailure is err as the *core.Error the envelope renders: app/core always
// return one, and a bare error is a cobra usage/parse problem, a validation
// error by contract.
func asFailure(err error) *core.Error {
	if fe := core.AsError(err); fe != nil {
		return fe
	}
	return &core.Error{Code: core.CodeValidation, Kind: core.KindValidation, Msg: err.Error()}
}

// classifyFailure turns a failed root run into the *core.Error the envelope
// renders (asFailure) and settles the queued notes
// for a run that FAILED. cobra skips PersistentPostRunE on a failed
// RunE, so a note queued before a later failure would be lost:
// it is printed here, ahead of the envelope. A body the failed
// command changed before it failed is settled here too, for the same reason:
// the hook that would have done it does not run. Shared with the test
// harness (runCLI/runSplit) so the suite exercises the path the binary runs.
func classifyFailure(err error) *core.Error {
	fe := asFailure(err)
	if fe.Kind == core.KindWorktreeCopy {
		heldCopyWarning = ""
	}
	sayCopyWarning()
	fe = laneFirst(fe)
	if a := autoCommitApp; a != nil {
		autoCommitApp = nil
		fe = keepRefusedStdin(a, fe) // before settleWrites, which forgets the touched bodies
		printNotes(a)
		// A command can fail after one of its writes landed (an `apply` whose
		// second directive names an unknown id); that write's error still
		// deserves the note the success path would print.
		noteWriteFindings(a)
		// A body it wrote is owed more: what a successful command's gets.
		// Left out, that body was neither committed nor journaled — on an
		// autocommit board it stayed modified with no warning, since a flush
		// takes only the bodies its own process wrote (t-xcty). The gate is
		// the body, not "did it write": a shard a failed command wrote is
		// picked up by the next flush or sync as it always was, and a
		// failure that changed no body must not sweep an already-dirty tree
		// into a commit named after it.
		if runningCmd != nil && a.TouchedBodies() {
			settleWrites(runningCmd, a, runningArgs)
		}
	}
	return fe
}

// keepRefusedStdin keeps what a failed command read on stdin (app.KeepStdin)
// and says where, in the returned copy of fe: a heredoc is gone once read, so
// without this a mistyped id lost the text (t-tfs0). It is here and not in each
// command, so an arm that starts to read stdin has it too. The message alone
// carries the path: candidates are the refusal's own (the lanes there are).
//
// Three failures leave no file:
//   - a refusal at the board lock, board-busy and every other kind
//     (app.StdinKept): LockBoardAfterStdin kept the text, and names the whole
//     re-run. A second file and a second command said it twice (t-7hj5).
//   - a command that changed a body: the text can be in that body already, and
//     passing it again would put it there twice.
//   - apply: its text is a pull request's, which still has it, and a CI job
//     deletes its checkout, the kept file included.
func keepRefusedStdin(a *app.App, fe *core.Error) *core.Error {
	if len(bytes.TrimSpace(stdinRead)) == 0 || fe.Kind == core.KindBoardBusy || a.StdinKept() || a.TouchedBodies() {
		return fe
	}
	if top, _ := topLevel(runningCmd); top == "apply" {
		return fe
	}
	kept := *fe
	if path, err := a.KeepStdin(stdinRead); err != nil {
		kept.Msg += fmt.Sprintf(". What this command read on stdin could not be kept (%v)", err)
	} else {
		kept.Msg += fmt.Sprintf(". What this command read on stdin is kept — pass it to the corrected command with `< %s`, after editing that file if the fix belongs in it", core.ShellQuote(path))
	}
	return &kept
}

// settleWrites gives a mutating command's writes their place in git: the
// autocommit on a board that opted in, then the touched-bodies journal for
// whatever body the flush did not commit. The success path (the root
// PersistentPostRunE) always ends here; the failure path (classifyFailure)
// does when the failed command changed a body.
//
// The context is detached from cancellation: after a SIGINT the command's own
// context is cancelled, every git call on it fails at once, and the flush
// then reported "not inside a git repository" for a board that is one.
func settleWrites(cmd *cobra.Command, a *app.App, args []string) {
	ctx := context.WithoutCancel(cmd.Context())
	// The gate is keyed by the TOP-LEVEL name: cobra hands the hook the
	// LEAF command, so an epic's activation used to arrive as "activate", miss
	// the set, and leave the activated line it wrote into the epic's
	// body neither committed nor journaled (measured 2026-09-10: a plain
	// sync reported it pending). The `epic` entry always meant the whole
	// subtree.
	top, path := topLevel(cmd)
	if !mutatingCommands[top] {
		return
	}
	if a.AutoCommit {
		for _, w := range a.AutoCommitFlush(ctx, path, args, autoCommitOperands(cmd)).Warnings {
			stderrWarn(w)
		}
	}
	// Whatever this command's own body writes the flush did NOT commit
	// (autocommit off, or a skipped/failed flush) is journaled so a later
	// plain `furrow sync` — any process, this checkout — publishes them. The
	// flush and the journal each queue a note when the journal cannot be
	// written. Both callers drained the notes before they came here, so
	// those are all this prints.
	a.JournalTouchedBodies(ctx)
	printNotes(a)
}

// installSignalTrap wires SIGINT/SIGTERM to cancel the returned context and
// records which signal arrived first (caught stores its numeric value, 0 =
// none) so Execute can map it to a 128+signal exit code. After the first signal
// it restores the default disposition, so a SECOND Ctrl-C hard-kills a wedged
// process instead of being buffered. stop() detaches the handler and is
// idempotent; it also unblocks the watcher goroutine when no signal ever came.
func installSignalTrap(parent context.Context) (ctx context.Context, caught *atomic.Int64, stop func()) {
	ctx, cancel := context.WithCancel(parent)
	caught = &atomic.Int64{}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case s := <-sigCh:
			if sysSig, ok := s.(syscall.Signal); ok {
				caught.Store(int64(sysSig))
			}
			signal.Stop(sigCh) // restore default: a 2nd signal terminates hard
			cancel()           // unwind in-flight subprocess gracefully
		case <-done:
		}
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			signal.Stop(sigCh)
			close(done)
			cancel()
		})
	}
	return ctx, caught, stop
}

// interruptedExitCode remaps a signal-caused sync interruption to the Unix
// 128+signal convention (130 for SIGINT, 143 for SIGTERM) when a signal was
// caught. Every other outcome keeps its normal code — including a deliberate
// sync-conflict racing a signal, which is a definitive result, not a
// cancellation (see app.interruptError). caughtSig is 0 when no signal arrived.
func interruptedExitCode(fe *core.Error, caughtSig int64) core.Code {
	if caughtSig != 0 && fe.Kind == core.KindSyncInterrupted {
		return core.Code(128 + caughtSig)
	}
	return fe.Code
}

func newRootCmd() *cobra.Command {
	// Keep AddCommand's registration order (below) everywhere commands are
	// listed — `furrow --help` and the generated README table both read it. It
	// is the workflow order (init → add → read → triage → …), the one hand
	// keeping it, not cobra's alphabetical resort.
	cobra.EnableCommandSorting = false
	root := &cobra.Command{
		Use:   "furrow",
		Short: "Plain-text task tracker in git (per-task JSON shards + markdown bodies)",
		Long: "furrow — a plain-text task tracker that lives in a git repo: an alternative\n" +
			"to GitHub Projects/Issues. A person and a coding agent drive the same CLI.\n" +
			"This help is the contract; `furrow <command> --help` is each command's.\n" +
			"\n" +
			"A session on a shared board (one with a git remote):\n" +
			"  furrow sync && furrow brief    # converge, then orient: due, active epic,\n" +
			"                                 # next picks, blocked, revisit\n" +
			"  furrow show <id>               # one task, with its body (a long one:\n" +
			"                                 # --outline, then --section <heading>)\n" +
			"  furrow move <id> in-progress\n" +
			"  furrow note <id> \"<text>\"      # append to the body ('-' reads stdin;\n" +
			"                                 # --section <heading>: to that section)\n" +
			"  furrow done <id>               # names the tasks this close unblocked\n" +
			"  furrow sync                    # publish what was written\n" +
			"`furrow sync` before reading a shared board and after writing to it. On a\n" +
			"standalone board (`mode = \"standalone\"`, no remote) the same lines run, and\n" +
			"sync only commits the board: there is nothing to pull or push.\n" +
			"\n" +
			"Commands:\n" +
			commandListSlot +
			"\n" +
			"Files: structured metadata lives in one .furrow/tasks/<id>.json shard per\n" +
			"task; long-form prose lives in .furrow/bodies/<id>.md. The bodies are YOURS\n" +
			"— edit them by hand freely. Every other file furrow writes — tasks/*.json,\n" +
			"epics/*.json, meta.json — is furrow-OWNED: NEVER hand-edit those. One\n" +
			"deterministic marshaller writes them, so a manual edit fights the next\n" +
			"write; change them through commands. furrow is CLI-only; the front-end\n" +
			"(ridge, a TUI) is a separate repo that speaks this CLI's JSON. `furrow\n" +
			"board` prints the board this directory resolves to, its lanes, and whether\n" +
			"it is writable.\n" +
			"\n" +
			"Where the verbs live: every field edit is a flag of `set <id>` (--title,\n" +
			"--lane, --priority, --value, --effort, --add-label, --add-repo, --add-ref,\n" +
			"--add-dep, …; `furrow set --help`). A task joins an epic with `set <id> -e\n" +
			"<epic>` (`epic add` only CREATES an epic), and `show <id>` reads a task's\n" +
			"dependency edges both ways (`deps` and `blocks`). The prose writes — `note`,\n" +
			"`edit --body` / `--body-file` / `--replace`, a transition's `--note`,\n" +
			"`attach`, `apply`'s annotation, `reconcile` — change the body AND advance\n" +
			"`updated` whenever they write; a hand edit of bodies/<id>.md never advances\n" +
			"it, which is what lint's reconcile-gap reads (`furrow reconcile <id>` answers\n" +
			"that warning when the re-read changed nothing). `note --section <heading>` and `edit\n" +
			"--section <heading>` write to one section of a body and leave the rest of\n" +
			"it byte for byte, the section named as `show --section` reads it; `edit\n" +
			"--replace` does so for the strings it is given.\n" +
			"\n" +
			"Reads: a listing read answers for the board's repo scope — in a checkout\n" +
			"the board scopes to a repo, that repo's tasks — and `ls` and `epic ls` list\n" +
			"what is open. A read never narrows or truncates silently: when a scope, a\n" +
			"default filter or a -n cap hides rows, one stderr note counts them (\"N\n" +
			"closed task(s) hidden\", \"N task(s) outside <repo> hidden\", \"N draft(s)\n" +
			"hidden\", \"showing N of M\"), and so does a -q selection on done/move/set.\n" +
			"--all adds the closed rows, -r reads another repo and --all-repos the whole\n" +
			"board, drafts included; each read's --help names its own notes. `revisit`\n" +
			"and `stats` read under the same scope and print no such count. An explicit\n" +
			"filter that matched nothing while almost resolving — an unknown lane, an\n" +
			"unknown repo short name, a label uniquely naming a repo — is exit 2 with\n" +
			"candidates, never a confident empty result.\n" +
			"\n" +
			"A flag or an argument given an empty value is exit 2 on every command, with\n" +
			"nothing read or written: `-e \"$EPIC\"` with EPIC unset is not a call without\n" +
			"-e, and `show \"$ID\"` is no miss. Pass a value, or drop the flag (`config set\n" +
			"<key> \"\"` writes the empty string). An integer flag reads base 10.\n" +
			"\n" +
			"Exit codes: 0 ok (an empty query result is still 0) · 1 the command ran and\n" +
			"the answer is negative: a task id was not found (kind not-found), `doctor`\n" +
			"found problems (doctor-unhealthy), `lint` found errors (lint-errors), an\n" +
			"`apply` directive failed (apply-failed) · 2 refused: fix the arguments, the\n" +
			"board's state or where the command runs, then run it again — as typed it\n" +
			"will not pass (an epic, repo or lane that names nothing is here, with\n" +
			"candidates) · 3+ internal or environment: git, IO, a board newer than this\n" +
			"furrow (a `sync` that a SIGINT/SIGTERM interrupted exits 130/143).\n" +
			"\n" +
			"Errors: a non-zero exit writes one\n" +
			"{\"error\":{kind,retryable,exit,message[,subject][,details][,candidates]}}\n" +
			"object to stderr, as its last line (at a terminal, indented over several\n" +
			"lines unless --ndjson); stdout stays pure data (JSON with --json), so\n" +
			"piping stdout to jq is always clean. Branch on `kind` (a closed kebab-case\n" +
			"vocabulary — `furrow vocab error-kinds` prints it) and on `retryable` (true\n" +
			"= re-running the same command is the documented recovery), never on the\n" +
			"message prose. A command that fails before it writes keeps what it read on\n" +
			"stdin in a file under .furrow/.local/, yours to delete, and the message\n" +
			"names it (`apply` does so only on board-busy: a pull request holds its text).\n" +
			"\n" +
			"JSON shapes are read off the signature: a command that takes ONE id (show,\n" +
			"epic show) emits an OBJECT, a command whose Use says <id>... (done, move,\n" +
			"set, unarchive) emits an ARRAY at every arity (the preview of a -q\n" +
			"selection is one {dry_run, tasks} object instead), a one-id mutation emits\n" +
			"{before, after, changed}, a command that creates (add, epic add) emits\n" +
			"what it created, and the report-shaped commands (rm, archive, tidy,\n" +
			"upgrade, apply) emit ONE object whatever they took. To read several tasks\n" +
			"at once, `ls --all-repos -q 'id:a,b,c'` returns their rows (show takes one\n" +
			"id; a second is exit 2). A mutation that changes nothing leaves `updated`\n" +
			"alone — an idempotent retry writes no shard. A key has the same JSON type\n" +
			"in every command's output (`epic` is an id and `lane` a string on every\n" +
			"row). A task's or an epic's row, `before` and `after` included, has every\n" +
			"key on every row: null where there is no value, [] for an empty list (an\n" +
			"empty `goal` or `body` stays \"\"). Beside a row, a key that reports an event\n" +
			"(`appended`, `unblocked`) is there only when the event happened. `furrow\n" +
			"schema <command>` prints a command's keys and the board's lanes as a JSON\n" +
			"Schema (`furrow schema envelope` a write's), which tells a misspelled key\n" +
			"from an empty one. Keys are\n" +
			"snake_case; the values of a closed vocabulary (kinds, codes) are\n" +
			"kebab-case, and so is an object keyed by them. An instant is RFC 3339 in\n" +
			"UTC, a calendar day YYYY-MM-DD.\n" +
			"\n" +
			"Destructive operations preview unless --yes — the one list: archive, rm,\n" +
			"epic rm, tidy, upgrade, a day move on `epic set --anchor` that re-dates a\n" +
			"follower (with no follower it writes at once), and a -q selection on\n" +
			"done/move/set. `--yes=false` never writes: a call that has no preview\n" +
			"refuses it (exit 2). rm refuses a target something still references (kind\n" +
			"referenced, details.references) unless --force; archive has no force.\n" +
			"\n" +
			"A write lands whole, however many files it is. When one fails part-way,\n" +
			"the command puts the files back before it exits. When one is killed\n" +
			"part-way, the next command that writes the board puts them back first,\n" +
			"`sync` included, and says so on stderr: run the killed command again.\n" +
			"Until then, a read shows the half-written board and says so on stderr. A\n" +
			"pull that git ended with upstream's files half written is put back the\n" +
			"same way, and a write that cannot put it back is refused (`furrow sync\n" +
			"--help`). apply lands one directive at a time, and archive, unarchive,\n" +
			"tidy and upgrade are not one write: run again, each goes on from what its\n" +
			"stop left.\n" +
			"\n" +
			"Several writers on one board:\n" +
			"  board-busy     (exit 3, retryable) writes to one board take turns on this\n" +
			"                 machine. One that waited 30s gave up with nothing written —\n" +
			"                 re-run it. If it had read stdin, candidates holds the\n" +
			"                 command that reads the kept file. (A `sync` that waits\n" +
			"                 after a refused push has committed: `furrow sync --help`.)\n" +
			"                 A write is refused the same way while a git rebase is in\n" +
			"                 progress in the checkout, which `git rebase --abort` would\n" +
			"                 take it with: `furrow sync` clears one that died, and says\n" +
			"                 how to end any other. The rebase a killed `furrow sync`\n" +
			"                 left is not retryable: sync-op-in-progress (exit 2), and\n" +
			"                 the message names the git command that ends it. A read\n" +
			"                 waits for nothing but the pull of a `sync` in its\n" +
			"                 checkout, whose half-rewritten files it would answer\n" +
			"                 wrongly from, and runs again when one began as it read.\n" +
			"  stale-read     (exit 2) one write can lose what another writer made since\n" +
			"                 you read: the replacement of a body, or of one --section\n" +
			"                 of it (`edit --body` / `--body-file`). Pass that read's\n" +
			"                 `updated` as --expect-updated and a task or epic written\n" +
			"                 since is refused with nothing written. `furrow edit\n" +
			"                 --help`.\n" +
			"  worktree-copy  (exit 2) the .furrow in a linked git worktree of a repo\n" +
			"                 that holds a configured board is a copy of it. Reads\n" +
			"                 answer from the copy and warn on stderr; writes and sync\n" +
			"                 are refused, and the error names the FURROW_DIR=<path>\n" +
			"                 that reaches the board.\n" +
			"\n" +
			"A board is the files inside its directory. A file or a directory of the\n" +
			"board that is a symbolic link out of it, or an absolute one, is refused by\n" +
			"every read and write that meets it (kind symlink-escape, exit 2), with\n" +
			"nothing read or written through it: a pull can bring such a link in.\n" +
			"subject names the link — remove it, or restore the file from git. A read\n" +
			"needs nothing in .local/ (this checkout's own records), and takes a link\n" +
			"there for no record.\n" +
			"\n" +
			"Layout version: a furrow reads and writes only a board on its own layout\n" +
			"(`furrow config set` alone edits the config.toml of a board on another), and\n" +
			"an ordinary write never raises a board's version. Only `furrow upgrade`\n" +
			"does, and that is a flag day — afterwards no older furrow, pinned CI\n" +
			"included, can use the board: read `furrow upgrade --help` before running\n" +
			"it. Three kinds say which side is stale; branch on the kind, not the exit\n" +
			"code:\n" +
			"  schema-upgrade-required (exit 2)  the BOARD is behind this binary\n" +
			"  schema-too-new          (exit 3)  the BINARY is behind the board: update\n" +
			"                                    furrow (in CI: bump the pin)\n" +
			"  schema-too-old          (exit 2)  the board is below the layout `furrow\n" +
			"                                    upgrade` starts from\n" +
			"Shards beside no meta.json, or beside one that declares no version, are\n" +
			"meta-missing (exit 2): no furrow knows their layout — restore the file\n" +
			"from git.\n" +
			"`furrow board --json` reports the state (schema_state / writable) without\n" +
			"failing: read it as a pre-flight.",
		SilenceUsage:  true,
		SilenceErrors: true,
		// An unknown TOP-LEVEL command gets the same structured error every
		// child parent (`config`, `epic`, …) already returns — kind
		// unknown-subcommand, the known names in the message — instead of
		// cobra's tab-formatted prose, which carried neither. ArbitraryArgs is
		// what routes the unknown token here: with Args nil, cobra's
		// root-only legacyArgs check (inside Find) intercepts it with that
		// bare prose before any RunE. It MUST be this RunE, not a pre-flight
		// Find before ExecuteContext: cobra registers `help`, `completion`,
		// and the hidden `__complete`/`__completeNoDesc` inside ExecuteC, so
		// an earlier Find would reject those five as unknown — killing every
		// installed shell completion (the generated script calls
		// `furrow __complete` on each TAB). Bare `furrow` keeps printing help.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return unknownSubcommandErr(cmd, args)
		},
		// Record the running command for openApp's board-lock decision. No
		// subcommand defines a persistent pre-run of its own, so cobra runs
		// this one for every command.
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			runningCmd, runningArgs = cmd, args
			stdinRead, heldCopyWarning = nil, ""
			return nil
		},
		// After a SUCCESSFUL mutating command, autocommit the board when it opted
		// in (user-config [[board]] autocommit=true). cobra runs only the nearest
		// PersistentPostRunE up the tree and ONLY on RunE success; no subcommand
		// defines one, so this covers them all. A FAILED command reaches the
		// same settleWrites from classifyFailure, and only when it changed a
		// body. It is best-effort by design (AutoCommitFlush never errors —
		// it returns warnings), so a commit hiccup can't turn a successful mutation
		// into a non-zero exit and make an agent retry.
		PersistentPostRunE: func(cmd *cobra.Command, args []string) error {
			sayCopyWarning()
			a := autoCommitApp
			autoCommitApp = nil // consume: the next command re-populates via openApp
			if a == nil {
				return nil
			}
			// The notes of the writes that have no {before,after,changed}
			// envelope to annotate (add): a no-op when an envelope path
			// already drained them.
			printNotes(a)
			noteWriteFindings(a)
			settleWrites(cmd, a, args)
			return nil
		},
		// Version holds the full human line (e.g. "furrow v1.2.3 (abc1234, ...)")
		// so `furrow --version` and the `version` subcommand render identically;
		// the template below prints it verbatim instead of cobra's default
		// "furrow version <x>" form.
		Version: version.Resolve().String(),
		// Keep cobra's generated `completion` subcommand (false = do NOT disable
		// it): shell completion is the one interactive affordance furrow ships,
		// and it is generated, not prompted. Stated explicitly because the field's
		// zero value is the same, so a reader cannot tell an intent from a default.
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: false},
	}
	root.SetVersionTemplate("{{.Version}}\n")
	root.PersistentFlags().BoolVar(&flagJSON, "json", false, "output JSON to stdout (reads, mutations, and reports)")
	root.PersistentFlags().BoolVar(&flagNDJSON, "ndjson", false, "compact JSON, one value per line — honored wherever --json is, and it wins when both are given")

	root.AddCommand(
		newInitCmd(),
		newAddCmd(),
		newLsCmd(),
		newShowCmd(),
		newNextCmd(),
		newBriefCmd(),
		newRevisitCmd(),
		newSearchCmd(),
		newStatsCmd(),
		newBoardCmd(),
		newDoctorCmd(),
		newEditCmd(),
		newNoteCmd(),
		newReconcileCmd(),
		newAttachCmd(),
		newDoneCmd(),
		newMoveCmd(),
		newSetCmd(),
		newCheckCmd(),
		newEpicCmd(),
		newApplyCmd(),
		newSyncCmd(),
		newArchiveCmd(),
		newUnarchiveCmd(),
		newRmCmd(),
		newTidyCmd(),
		newUpgradeCmd(),
		newLintCmd(),
		newConfigCmd(),
		newSchemaCmd(),
		newVersionCmd(),
		newCommandsCmd(),
		newVocabCmd(),
	)
	root.Long = strings.Replace(root.Long, commandListSlot, commandList(root), 1)
	usageOnArity(root)
	refuseEmptyArgs(root)
	refuseMisread(root)
	decimalIntFlags(root)
	refuseEmptyFlags(root)
	guideMistypes(root)
	return root
}

// usageOnArity makes a wrong number of arguments say what the command takes.
// cobra's validators answer with a count ("requires at least 2 arg(s), only
// received 1") and nothing about WHAT goes there, so the fix cost a --help
// read; this appends the command's own usage line, the one --help prints, to
// every such refusal. It wraps the validator rather than matching cobra's
// wording, and it is installed once, over the whole tree, so a command added
// later gets it without asking.
//
// A validator that already returns a *core.Error wrote its own sentence (`show`
// names the read that takes several ids, `epic add` the command that was
// meant) and is left alone. The exit code and the kind do not change: the
// plain error still becomes a validation failure in classifyFailure.
func usageOnArity(cmd *cobra.Command) {
	if validate := cmd.Args; validate != nil {
		cmd.Args = func(c *cobra.Command, args []string) error {
			err := validate(c, args)
			if err == nil || core.AsError(err) != nil {
				return err
			}
			return fmt.Errorf("%w — usage: `%s`", err, c.UseLine())
		}
	}
	for _, sub := range cmd.Commands() {
		usageOnArity(sub)
	}
}

// topLevel resolves the command the root registered for cmd (cmd itself, or
// the ancestor just below the root) and cmd's path without the root name
// (`epic move`) — the gate key and the autocommit subject respectively.
func topLevel(cmd *cobra.Command) (name, path string) {
	top := cmd
	for top.HasParent() && top.Parent().HasParent() {
		top = top.Parent()
	}
	return top.Name(), strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
}

// testClock, when set, replaces the wall clock of every App this process
// opens. The in-package tests freeze it so a `--due` written "today" and read
// back "today" cannot straddle midnight; production never sets it.
var testClock core.Clock

// openApp discovers the .furrow store from the current directory. Any
// discovery-time scope warnings (e.g. a central board activated with no
// usable origin in the checkout for an auto label) go to stderr, so stdout stays pure data.
//
// A writing command (lockingCommand) also takes the board lock here, before
// anything of the store is read, and holds it until the process ends: the
// write, the autocommit and the body journal all happen inside it. A wait
// that runs out is board-busy, with nothing written and stdin kept.
func openApp() (*app.App, error) {
	a, lock, err := openAppLockLater()
	if err != nil {
		return nil, err
	}
	if err := lock(); err != nil {
		return nil, err
	}
	return a, nil
}

// openAppLockLater is openApp for the arms that read stdin: it opens the
// board WITHOUT the lock and returns the function that takes it. Such an arm
// reads stdin to its end first and locks after, so a slow producer
// (`make test | furrow note <id> -`, a person typing NDJSON into `add
// --batch -`) never makes every other writer on the board wait for it. lock
// must run before the first read of the store — a read made outside the lock
// is exactly the stale read the lock exists to prevent — and it is a no-op
// for a command that is not a writer.
func openAppLockLater() (a *app.App, lock func() error, err error) {
	if boardLockCmd != runningCmd {
		// A previous command of this process (the test harness runs many) that
		// ended without releasing. The running command's own lock is kept: a
		// second open inside one command must not drop it mid-write.
		releaseBoardLock()
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, core.Internalf("", "getwd: %v", err)
	}
	a, err = app.Open(cwd)
	if err != nil {
		return nil, nil, err
	}
	if testClock != nil {
		a.Clock = testClock
	}
	cmd := runningCmd
	// A read of the board waits here for a pull that is rewriting it, and
	// holds what it prints until the run is known to have read a board that
	// stood still (steadyread.go).
	if err := beginRead(cmd, a); err != nil {
		return nil, nil, err
	}
	autoCommitApp = a // hand the resolved App to the root PersistentPostRunE autocommit hook
	for _, w := range a.ScopeWarnings {
		stderrWarn(w)
	}
	heldCopyWarning = a.CopyWarning()
	if readsBoard(cmd) {
		sayCopyWarning()
	}
	lock = func() error {
		if !lockingCommand(cmd) || boardUnlock != nil {
			return nil
		}
		unlock, err := a.LockBoardAfterStdin(cmd.Context(), stdinRead, rerunFrom)
		if err != nil {
			return err
		}
		boardUnlock, boardLockCmd = unlock, cmd
		noteHiddenBoard(a, cwd)
		return nil
	}
	return a, lock, nil
}

// rerunFrom is the running command as one shell line that takes its stdin from
// path. The variables for the board and the writer's name go in front: set as a
// prefix of the first run, they are not in the shell that runs this line.
//
// The line runs the same from any directory: it starts by changing to the one
// this run started in, and a relative FURROW_DIR is made absolute. A board
// found from the cwd (its own .furrow, a pointer, a [[board]] scope) is found
// again there, with the same repo scope; a FURROW_DIR naming that board would
// have dropped the scope (FURROW_DIR injects none), so `add` would draft and a
// -q selection would widen to the whole board.
func rerunFrom(path string) string {
	var words []string
	if cwd, err := os.Getwd(); err == nil {
		words = append(words, "cd", core.ShellQuote(cwd), "&&")
	}
	for _, name := range []string{app.EnvDir, app.EnvBoard, app.EnvAs} {
		v := os.Getenv(name)
		if v == "" {
			continue
		}
		if name == app.EnvDir {
			if abs, err := filepath.Abs(v); err == nil {
				v = abs
			}
		}
		words = append(words, name+"="+core.ShellQuote(v))
	}
	words = append(words, "furrow")
	for _, arg := range commandLine {
		words = append(words, core.ShellQuote(arg))
	}
	return strings.Join(words, " ") + " < " + core.ShellQuote(path)
}

// renderError prints a structured error object to stderr (never stdout, so a
// caller piping stdout to jq is unaffected).
func renderError(fe *core.Error) {
	type errBody struct {
		// Kind is the closed-vocabulary failure class — the branch key.
		Kind string `json:"kind"`
		// Subject names the entity the failure is about (a task/epic id, an
		// owner/repo, an asset, "config", …); omitted when there is none.
		Subject string `json:"subject,omitempty"`
		// Retryable is deliberately NOT omitempty: "retry?" is a question every
		// consumer asks of every failure, so false must be visible, not absent.
		Retryable bool `json:"retryable"`
		// Exit mirrors the process exit code ("exit", not "code" — in furrow's
		// vocabulary "code" is lint's kebab-case problem slug).
		Exit    int    `json:"exit"`
		Msg     string `json:"message"`
		Details any    `json:"details,omitempty"`
		// Candidates carries the concrete alternatives when an input almost
		// resolved (ambiguous repo short name, the -l did-you-mean guard), so
		// agents branch on the array and never regex the message prose.
		Candidates []string `json:"candidates,omitempty"`
	}
	type envelope struct {
		Error errBody `json:"error"`
	}
	env := envelope{Error: errBody{Kind: fe.Kind, Subject: fe.Subject, Retryable: fe.Retryable, Exit: int(fe.Code), Msg: fe.Msg, Details: fe.Details, Candidates: fe.Candidates}}
	// Errors are always JSON on stderr. A person at a terminal gets it indented;
	// any other reader gets one line, because a caller that cuts output by lines
	// (`2>&1 | tail -3`) lost the message of an envelope spread over several.
	text := jsonLine(env)
	if stderrIsTTY() && !flagNDJSON {
		text = string(mustJSON(env))
	}
	fmt.Fprintln(errOut, text) // stderr-raw: the error envelope is JSON, never a prefixed line
}
