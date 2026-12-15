// Package cli is the cobra adapter — furrow's command-line presentation layer.
// It parses flags, calls internal/app for every mutation/query, and renders the
// result (human table on a TTY, JSON with --json). It holds no task logic: that
// all lives in app/core. See docs/architecture.md.
package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
	"github.com/akira-toriyama/furrow/v10/internal/version"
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
// --body/--body-file arm is a store write like note's (it was missing here, so
// that arm's body landed neither committed nor journaled while `furrow note`
// beside it was — t-m0v2); its $EDITOR / print-the-path arms write nothing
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
	"add": true, "claim": true, "release": true,
	"note": true, "attach": true, "edit": true, "done": true,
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
	boardUnlock func()
	// boardLockCmd is the command that took boardUnlock's lock — how openApp
	// tells a lock a finished command left behind from the running one's own.
	boardLockCmd *cobra.Command
)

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

	root := newRootCmd()
	commandLine = os.Args[1:]
	err := root.ExecuteContext(ctx)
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

// classifyFailure turns a failed root run into the *core.Error the envelope
// renders — app/core always return one; a bare error is a cobra usage/parse
// problem, a validation error by contract — and settles the queued notes
// for a run that FAILED. cobra skips PersistentPostRunE on a failed
// RunE, so a note queued before a later failure would be lost:
// it is printed here, ahead of the envelope. A body the failed
// command changed before it failed is settled here too, for the same reason:
// the hook that would have done it does not run. Shared with the test
// harness (runCLI/runSplit) so the suite exercises the path the binary runs.
func classifyFailure(err error) *core.Error {
	fe := core.AsError(err)
	if fe == nil {
		fe = &core.Error{Code: core.CodeValidation, Kind: core.KindValidation, Msg: err.Error()}
	}
	if a := autoCommitApp; a != nil {
		autoCommitApp = nil
		printNotes(a)
		// A command can fail after one of its writes landed (an `apply` whose
		// second directive names an unknown id); that write's error still
		// deserves the note the success path would print.
		noteNewLintErrors(a)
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
	// LEAF command, so `epic activate` used to arrive as "activate", miss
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
	// plain `furrow sync` — any process, this checkout — publishes them.
	a.JournalTouchedBodies(ctx)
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
		Long: "furrow — a clonable, git-native plain-text task tracker: an alternative to\n" +
			"GitHub Projects/Issues that lives in a git repo. Two independent axes:\n" +
			"MODE (shared | standalone — what the board's config declares: shared\n" +
			"unless it says `mode = \"standalone\"`, the word for a board with no\n" +
			"remote) and LAYOUT\n" +
			"(central | repo-local — does the store sit outside the repos it backs, or\n" +
			"inside the one it serves?). `furrow board` reports both.\n\n" +
			"Structured metadata lives in one .furrow/tasks/<id>.json shard per task;\n" +
			"long-form prose lives in .furrow/bodies/<id>.md. The bodies are YOURS — edit\n" +
			"them by hand freely. Every other file furrow writes — tasks/*.json,\n" +
			"epics/*.json, meta.json — is furrow-OWNED: NEVER hand-edit those. One\n" +
			"deterministic marshaller writes them, so a manual edit fights the next write\n" +
			"and churns git; mutate through commands instead. Drive it from the CLI —\n" +
			"furrow is CLI-only; the front-end (ridge, a TUI) is a separate\n" +
			"repo that speaks this CLI's JSON. This help is the contract: what\n" +
			"CLAUDE.md and README say about driving furrow points here.\n\n" +
			"Session start on a shared (multi-machine) board: `furrow sync && furrow\n" +
			"brief` — converge the board, then orient (due band, active epic, top\n" +
			"actionable picks with bodies, blocked, revisit) in one read.\n\n" +
			"Where the verbs live: a task joins an epic with `set <id> -e <epic>` (`epic add`\n" +
			"only CREATES an epic); every field edit is a flag of `set <id>` (--title,\n" +
			"--priority, --value, --add-label, --add-repo, --add-ref, --add-dep, …;\n" +
			"`furrow set --help`), and `show <id>` reads a task's dependency edges both\n" +
			"ways (`deps` and `blocks`). The prose writes — `note`, `edit --body`\n" +
			"/ `--body-file`, a transition's `--note` (done, move, set --lane, and a\n" +
			"epic's activate / deactivate / done), `attach`, `apply`'s annotation —\n" +
			"append to or replace the body AND advance `updated` whenever they write (a\n" +
			"replacement equal to the stored body, or an annotation already present,\n" +
			"writes nothing); a hand edit of bodies/<id>.md never advances it, which is\n" +
			"what lint's reconcile-gap reads.\n\n" +
			"Exit codes: 0 ok (an empty query result is still 0) · 1 the command ran and\n" +
			"the answer is negative: a task id was not found (kind not-found), `doctor`\n" +
			"found problems (doctor-unhealthy), `lint` found errors (lint-errors), an\n" +
			"`apply` directive failed (apply-failed) · 2 refused: fix the arguments, the\n" +
			"board's state or where the command runs, then run it again — as typed it\n" +
			"will not pass (an epic, repo or lane that names nothing is here, with\n" +
			"candidates) · 3+ internal or environment: git, IO, a board newer than this\n" +
			"furrow (a `sync` that a SIGINT/SIGTERM interrupted exits 130/143 —\n" +
			"128+signal by Unix convention). On a non-zero exit an\n" +
			"{\"error\":{kind,retryable,exit,message[,subject][,details][,candidates]}} object is\n" +
			"written to stderr; stdout stays pure data (JSON with --json), so piping stdout to\n" +
			"jq is always clean. Branch on `kind` (a closed kebab-case vocabulary — `furrow\n" +
			"vocab error-kinds` prints it) and on `retryable` (true = re-running the same\n" +
			"command is the documented recovery), never on the message prose.\n\n" +
			"JSON shapes are read off the signature: a command that takes ONE id (show,\n" +
			"epic show) emits an OBJECT, a command whose Use says <id>... (done, move,\n" +
			"set, unarchive) emits an ARRAY at every arity (the preview of a -q\n" +
			"selection is one {dry_run, tasks} object instead), a one-id mutation emits\n" +
			"{before, after, changed}, a command that creates (add, epic add) emits\n" +
			"what it created, and the report-shaped commands (rm, archive,\n" +
			"tidy, upgrade, apply) emit ONE object whatever they took. To read several\n" +
			"tasks at once, `ls --all-repos -q 'id:a,b,c'` returns their rows (show\n" +
			"takes one id; a second is exit 2). A mutation\n" +
			"that changes nothing leaves `updated` alone — an idempotent retry writes no\n" +
			"shard — and the prose writes above advance it exactly when they write.\n\n" +
			"A key is one thing wherever it appears: the same JSON type in every\n" +
			"command's output (`epic` is an id and `active` a bool on every row, so the\n" +
			"epics brief lists are `active_epics`). Keys are snake_case; the values of\n" +
			"a closed vocabulary (kinds, codes) are kebab-case, and so is an object\n" +
			"keyed by them (sync's `revisit`). An instant is RFC 3339 in UTC, a\n" +
			"calendar day YYYY-MM-DD.\n\n" +
			"Destructive operations preview unless --yes — the one list: archive, rm,\n" +
			"epic rm, tidy, upgrade, a day move on `epic set --anchor` that re-dates a\n" +
			"follower (with no follower it writes at once), and a\n" +
			"-q selection on done/move/set. rm\n" +
			"refuses a target something still references (kind referenced,\n" +
			"details.references) unless --force; archive has no force.\n\n" +
			"board-busy (exit 3, retryable): writes to one board take turns on this\n" +
			"machine. A writing command waits for the one before it (milliseconds; a\n" +
			"sync holds its turn while it fetches) and gives up after 30s with nothing\n" +
			"read or written — re-run it. Reads never wait. The lock is the operating\n" +
			"system's and goes with its process, so a killed writer leaves nothing to\n" +
			"clear; stdin is read before the turn is taken.\n\n" +
			"stale-read (exit 2): the lock spans one command, not a read and the write\n" +
			"that follows it. One write can lose what another writer made in between,\n" +
			"the replacement of a whole body (`edit --body` / `--body-file`): pass the\n" +
			"read's `updated` as --expect-updated, and a task or epic written since is\n" +
			"refused with nothing written — read it again and redo the edit. No other\n" +
			"write undoes what another writer made, and none takes the flag.\n\n" +
			"claim: where several sessions write one board, `furrow claim <id>` records\n" +
			"that the writer named in " + app.EnvAs + " is working the task, for 24 hours, and\n" +
			"`furrow release <id>` ends it. Only a second name's `claim` is refused\n" +
			"(claim-held, exit 2, details.claim {by, until}). Every other write to a\n" +
			"claimed task goes through and says who holds it: one stderr note, beside\n" +
			"the holder under `before.claim` of a {before, after, changed} result. A\n" +
			"task's `claim` in any --json read is who holds it NOW — the key is absent\n" +
			"once `until` has passed or the task is closed, so no reader compares\n" +
			"clocks. Without " + app.EnvAs + " the\n" +
			"two commands are claim-unnamed (exit 2); no other command needs the name\n" +
			"(`furrow sync` signs its commit with it when set).\n\n" +
			"worktree-copy (exit 2): when a [[board]] or FURROW_BOARD names the .furrow of\n" +
			"a git repo, the .furrow in a linked worktree of that repo is a copy of it.\n" +
			"Reads answer from the copy and print a warning on stderr. A write, sync\n" +
			"or `config set` is refused, with the board's path in candidates. Re-run\n" +
			"with FURROW_DIR=<that path> to reach the board. `furrow board --json`\n" +
			"says so without a refusal: copy_of holds that path and writable is false.\n\n" +
			"A read never narrows or truncates silently: when a scope or default filter\n" +
			"hides rows, or a -n cap bites, one stderr note says so (\"N draft(s) hidden\",\n" +
			"\"showing N of M\"). `ls` and `epic ls` list what is open and count the\n" +
			"closed rows they hid (\"N closed task(s) hidden\"); --all adds them, and\n" +
			"`furrow ls --help` says which filters name closed tasks without it.\n" +
			"`ls`, `search`, `epic ls` and `epic search` count the\n" +
			"rows that the board's repo scope, or the -r that replaces it, left out (\"N\n" +
			"task(s) outside <repo> hidden\"), and so does a -q selection on\n" +
			"done/move/set; --all-repos lifts that scope on every command that reads\n" +
			"under it. `revisit` and `stats` read under the same scope and print no\n" +
			"such count — their answer is about the scope they were asked for.\n" +
			"`search` also counts the hits it left\n" +
			"in the archive (the hot board under --archived) and, unless --lane, -e or -q\n" +
			"ask about tasks, in the epics; `epic search` counts the hot board's tasks\n" +
			"unless -e names the epics to read. An explicit filter that matched nothing\n" +
			"while almost resolving — an unknown lane, an unknown repo short name, a label\n" +
			"uniquely naming a repo — is exit 2 with candidates, never a confident empty\n" +
			"result.\n\n" +
			"The board's layout version gates reads and writes, and it is an INPUT — an\n" +
			"ordinary write never raises it (only `furrow upgrade` does). A furrow reads\n" +
			"and writes only a board on its own layout. Two kinds say which side is\n" +
			"stale — branch on the kind; the exit codes differ too (2 and 3), but the\n" +
			"kind is the contract — and a third names a board too old to upgrade:\n" +
			"  schema-upgrade-required (exit 2) the BOARD is behind this binary. Nothing\n" +
			"                                   reads or writes it until `furrow upgrade`\n" +
			"                                   runs.\n" +
			"  schema-too-new          (exit 3) the BINARY is behind the board — update\n" +
			"                                   furrow (in CI: bump the pin). Note this is a\n" +
			"                                   deliberate refusal that nonetheless exits 3:\n" +
			"                                   the fix is the binary, not the input.\n" +
			"  schema-too-old          (exit 2) the board is below the layout `furrow\n" +
			"                                   upgrade` starts from. The message names\n" +
			"                                   the older furrow to run it with first.\n" +
			"All carry details {board_schema, binary_schema}. `furrow board --json` reports\n" +
			"the state (schema_state / writable) WITHOUT failing — read it as a pre-flight\n" +
			"rather than provoking an error — and so does `furrow doctor`. On a board\n" +
			"behind the binary `furrow sync` still pulls and pushes (that is how the\n" +
			"upgrade another machine ran arrives), and `furrow upgrade` converts it.\n" +
			"`furrow upgrade` is a flag day with no downgrade (git revert on the board\n" +
			"repo), in this order: release the furrow that ships the schema, bump every\n" +
			"pinned sync-task-lane.yml@vX.Y.Z caller, and only THEN `furrow upgrade\n" +
			"--yes`. `furrow config set` is the one write that works on an older-layout\n" +
			"board — it edits config.toml surgically and never writes the store — so a\n" +
			"flag day can be prepared from any binary.",
		SilenceUsage:  true,
		SilenceErrors: true,
		// An unknown TOP-LEVEL command gets the same structured error every
		// child parent (`config`, `epic`, …) already returns — kind
		// unknown-subcommand + the known names in candidates — instead of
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
			return unknownSubcommandErr(cmd, args[0])
		},
		// Record the running command for openApp's board-lock decision. No
		// subcommand defines a persistent pre-run of its own, so cobra runs
		// this one for every command.
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			runningCmd, runningArgs = cmd, args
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
			a := autoCommitApp
			autoCommitApp = nil // consume: the next command re-populates via openApp
			if a == nil {
				return nil
			}
			// The notes of the writes that have no {before,after,changed}
			// envelope to annotate (add): a no-op when an envelope path
			// already drained them.
			printNotes(a)
			noteNewLintErrors(a)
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
	root.PersistentFlags().BoolVar(&flagNDJSON, "ndjson", false, "compact JSON, one value per line — honored wherever --json is")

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
		newBoardsCmd(),
		newDoctorCmd(),
		newClaimCmd(),
		newReleaseCmd(),
		newEditCmd(),
		newNoteCmd(),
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
	usageOnArity(root)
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
// (`epic activate`) — the gate key and the autocommit subject respectively.
func topLevel(cmd *cobra.Command) (name, path string) {
	top := cmd
	for top.HasParent() && top.Parent().HasParent() {
		top = top.Parent()
	}
	return top.Name(), strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
}

// unknownSubcommandErr is the validation error a parent command returns for an
// unrecognized subcommand: exit 2 with the known subcommand names in
// candidates, so an agent branches on the array instead of the exit-0 help
// prose cobra prints by default (the root's own unknown-command path already
// exits 2 — this gives a parent like `config` the same contract).
func unknownSubcommandErr(cmd *cobra.Command, sub string) *core.Error {
	var names []string
	for _, c := range cmd.Commands() {
		if c.Hidden || c.Name() == "help" || c.Name() == "completion" {
			continue
		}
		names = append(names, c.Name())
	}
	sort.Strings(names)
	return &core.Error{
		Code:       core.CodeValidation,
		Kind:       core.KindUnknownSubcommand,
		Msg:        fmt.Sprintf("unknown subcommand %q for %q (known: %s)", sub, cmd.CommandPath(), strings.Join(names, ", ")),
		Candidates: names,
	}
}

// testClock, when set, replaces the wall clock of every App this process
// opens. The in-package tests freeze it so a `--due` written "today" and read
// back "today" cannot straddle midnight; production never sets it.
var testClock core.Clock

// openApp discovers the .furrow store from the current directory. Any
// discovery-time scope warnings (e.g. a central board activated with no
// enclosing git repo for an auto label) go to stderr, so stdout stays pure data.
//
// A writing command (lockingCommand) also takes the board lock here, before
// anything of the store is read, and holds it until the process ends: the
// write, the autocommit and the body journal all happen inside it. A wait
// that runs out is board-busy, with nothing read or written.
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
// (`make test | furrow note <id> -`, a person typing titles into `add
// --stdin`) never makes every other writer on the board wait for it. lock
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
	autoCommitApp = a // hand the resolved App to the root PersistentPostRunE autocommit hook
	for _, w := range a.ScopeWarnings {
		stderrWarn(w)
	}
	cmd := runningCmd
	lock = func() error {
		if !lockingCommand(cmd) || boardUnlock != nil {
			return nil
		}
		unlock, err := a.LockBoard(cmd.Context())
		if err != nil {
			return err
		}
		boardUnlock, boardLockCmd = unlock, cmd
		return nil
	}
	return a, lock, nil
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
	// Errors are always JSON on stderr — machine-readable for Claude/scripts,
	// still readable for humans.
	b := mustJSON(env)
	fmt.Fprintln(errOut, string(b)) // stderr-raw: the error envelope is JSON, never a prefixed line
}
