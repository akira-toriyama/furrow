package core

import (
	"maps"
	"slices"
)

// Error kinds — the closed vocabulary behind Error.Kind, the field consumers
// branch on (never the message prose, never the exit code alone). Every failure
// furrow returns carries exactly one of these kebab-case classes.
//
// The generic trio classifies the long tail by remedy, mirroring the exit-code
// contract (not-found = fix the reference; validation = fix the input, do not
// retry; internal = report / fix the environment). A named kind exists exactly
// where the remedy is MORE specific than the exit code says — retry, run
// `furrow upgrade`, update furrow, resolve a conflict, pick a candidate — or
// where docs/CI already branch on the class (the sync family).
//
// Discipline (same as lintCodes, plus the compiler):
//   - EVERY Kind* constant is registered in errorKinds below;
//     TestErrorKindListMatchesConstants pins the two together.
//   - Emission sites use the constants, never a string literal, so an
//     unregistered kind cannot compile; TestErrorKindEmissionUsesConstants
//     (internal/cli) greps the tree for stray literals.
//   - `furrow vocab error-kinds` prints this list — the docs drift guard
//     (scripts/check-docs-vocab.sh) reads it, so prose enumerations can be
//     claimed instead of hand-maintained.
const (
	KindNotFound   = "not-found"  // a specifically requested id/name does not exist (exit 1)
	KindValidation = "validation" // bad usage or invalid input — fix the args, do not retry (exit 2)
	KindInternal   = "internal"   // an unclassified internal / IO failure (exit 3)

	KindApplyFailed           = "apply-failed"            // `furrow apply` ran and at least one directive failed; stdout's report names each (exit 1)
	KindBoardBusy             = "board-busy"              // the board is another's for now: another furrow process on this machine held the board's write lock past the wait (or, for a sync, the fetch of its checkout), a git rebase or git am is in progress in the checkout (a write under it goes with `git rebase --abort`; one a killed furrow sync left is sync-op-in-progress), or a sync's pull kept rewriting the files a read was answering from; nothing was written, except by a sync that had committed before its push was refused, and candidates holds the re-run of a command that had read stdin — retryable (exit 3)
	KindBodyConflictMarker    = "body-conflict-marker"    // a body still carries git conflict markers; refuse to commit it
	KindDoctorUnhealthy       = "doctor-unhealthy"        // `furrow doctor` ran and found problems (exit 1)
	KindEpicActiveClash       = "epic-active-clash"       // the move would take a repo past [epic].max_active_per_repo; details.held names the active epics there (exit 2)
	KindEpicAmbiguous         = "epic-ambiguous"          // an epic ref matched several epics; candidates carries them
	KindEpicNotFound          = "epic-not-found"          // an epic ref resolved to no epic
	KindGitFailed             = "git-failed"              // a git invocation failed; the message names the command — retryable only when a pre-push hook kept refusing sync's push while the board changed under it
	KindGitMissing            = "git-missing"             // git itself is not on PATH
	KindLintErrors            = "lint-errors"             // `furrow lint` ran and found errors; stdout lists them (exit 1)
	KindMetaMissing           = "meta-missing"            // the board, or its archive, holds shards and its meta.json is gone or declares no schema version, so their layout is unknown; nothing was read or written through it — restore the file from git (exit 2)
	KindNoGitRepo             = "no-git-repo"             // the board dir is not inside a git repository
	KindQueryParse            = "query-parse"             // -q query failed to parse
	KindQueryType             = "query-type"              // -q term used a value form the field does not take
	KindQueryUnknownField     = "query-unknown-field"     // -q named an unknown qualifier; candidates carries the vocabulary
	KindQueryUnknownFlag      = "query-unknown-flag"      // -q is: named an unknown flag; candidates carries the vocabulary
	KindReadyBlocked          = "ready-blocked"           // the write would leave a task in a lane `next` reads with a dep that is not done, which is lint's error of the same name; nothing was written, and details.blocked names each task, its lane and those deps (exit 2)
	KindReferenced            = "referenced"              // `rm` target still referenced (deps, [[links]], members), or an `archive <id>` target a staying task depends on; details.references names them — `rm --force` severs, archive has no force
	KindRepoAmbiguous         = "repo-ambiguous"          // a repo short name matched several repos; candidates carries them
	KindRepoUnknown           = "repo-unknown"            // a repo arg matched no known repo
	KindSchemaTooNew          = "schema-too-new"          // the BOARD is ahead of this binary — update furrow (exit 3)
	KindSchemaTooOld          = "schema-too-old"          // the board is below the layout `furrow upgrade` starts from — raise it with an older furrow first (exit 2)
	KindSchemaUpgradeRequired = "schema-upgrade-required" // the board is behind this binary — run `furrow upgrade` (exit 2)
	KindSectionAmbiguous      = "section-ambiguous"       // `--section` matched several headings of the body, or one it holds twice, or a write to a section would make the body hold a heading twice; candidates carries them (exit 2)
	KindSectionNotFound       = "section-not-found"       // `--section` matched no heading of the body; candidates carries its headings, and a write never makes the section (exit 2)
	KindStaleRead             = "stale-read"              // `edit --expect-updated`: the task's or epic's `updated` is not the stamp the caller read; nothing was written — read it again and redo the edit; details carries {expected, actual} (exit 2)
	KindSymlinkEscape         = "symlink-escape"          // a file or a directory of the board is a symbolic link that leads out of it (or an absolute one); nothing was read or written through it, and subject names the link — remove it, or restore the file from git (exit 2)
	KindSyncBusy              = "sync-busy"               // a rebase or git am sync did not start is in progress (a concurrent writer's, mostly; one a killed furrow sync left is sync-op-in-progress), or the checkout's branch changed while sync fetched — retryable
	KindSyncConflict          = "sync-conflict"           // the pull rebase hit real conflicts; details.paths names them
	KindSyncDetachedHead      = "sync-detached-head"      // HEAD is not on a branch: a sync commit would be orphaned; check one out
	KindSyncInterrupted       = "sync-interrupted"        // a signal cancelled the in-flight git — retryable
	KindSyncLockStale         = "sync-lock-stale"         // a git lock/fetch race outlived the retry budget; remove the stale .git/*.lock
	KindSyncNoUpstream        = "sync-no-upstream"        // the branch tracks no upstream: nothing to pull from or push to
	KindSyncOpInProgress      = "sync-op-in-progress"     // a git operation no wait ends blocks sync: a merge, cherry-pick, revert or bisect of yours, or the rebase of a furrow sync that was killed in the middle of its pull, which refuses a write in that checkout too; the message names the git command that ends it (exit 2)
	KindSyncPushRejected      = "sync-push-rejected"      // co-writers won the push race through every retry — retryable (a push the remote refuses by a rule of its own is git-failed); not retryable when git push goes to another place than the branch pulls from, whose commits no re-run fetches
	KindSyncStashStranded     = "sync-stash-stranded"     // the autostash could not re-apply. Its conflict is in the working tree, with a copy in the stash, and the next sync is sync-unmerged; or your edits sit in the stash alone, and until `git stash pop` a write or a sync in that checkout is refused with this kind. The message names the way out of either
	KindSyncUnmerged          = "sync-unmerged"           // unmerged paths with no operation in progress block sync
	KindUnknownLane           = "unknown-lane"            // a lane token is outside the configured vocabulary; candidates carries it, the near lanes first
	KindUnknownSubcommand     = "unknown-subcommand"      // an unknown subcommand; the message lists the known ones, and candidates carries the command to type when the word is near one
	KindWorktreeCopy          = "worktree-copy"           // the store is a git worktree's copy of a configured board; candidates carries the board (exit 2)
)

// errorKinds is the registry ErrorKindList reads. Every Kind*
// constant above appears here exactly once (pinned by
// TestErrorKindListMatchesConstants).
var errorKinds = map[string]bool{
	KindNotFound:   true,
	KindValidation: true,
	KindInternal:   true,

	KindApplyFailed:           true,
	KindBoardBusy:             true,
	KindBodyConflictMarker:    true,
	KindDoctorUnhealthy:       true,
	KindEpicActiveClash:       true,
	KindEpicAmbiguous:         true,
	KindEpicNotFound:          true,
	KindGitFailed:             true,
	KindGitMissing:            true,
	KindLintErrors:            true,
	KindMetaMissing:           true,
	KindNoGitRepo:             true,
	KindQueryParse:            true,
	KindQueryType:             true,
	KindQueryUnknownField:     true,
	KindQueryUnknownFlag:      true,
	KindReadyBlocked:          true,
	KindReferenced:            true,
	KindRepoAmbiguous:         true,
	KindRepoUnknown:           true,
	KindSchemaTooNew:          true,
	KindSchemaTooOld:          true,
	KindSchemaUpgradeRequired: true,
	KindSectionAmbiguous:      true,
	KindSectionNotFound:       true,
	KindStaleRead:             true,
	KindSymlinkEscape:         true,
	KindSyncBusy:              true,
	KindSyncConflict:          true,
	KindSyncDetachedHead:      true,
	KindSyncInterrupted:       true,
	KindSyncLockStale:         true,
	KindSyncNoUpstream:        true,
	KindSyncOpInProgress:      true,
	KindSyncPushRejected:      true,
	KindSyncStashStranded:     true,
	KindSyncUnmerged:          true,
	KindUnknownLane:           true,
	KindUnknownSubcommand:     true,
	KindWorktreeCopy:          true,
}

// ErrorKindList returns every registered error kind, sorted — the machine
// source behind `furrow vocab error-kinds` and the docs drift guard.
func ErrorKindList() []string { return slices.Sorted(maps.Keys(errorKinds)) }
