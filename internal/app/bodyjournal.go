package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// The touched-bodies journal makes "furrow itself wrote this body" durable
// across processes, so a plain `furrow sync` can commit the prose that `furrow
// note` / `edit --body` / `done --note` / `apply` wrote WITHOUT ever sweeping a
// co-located operator's hand edits. App.bodiesTouched already knows the ids
// within one process; this file carries that knowledge to the next one — as a
// recorded fact, never an inference from file content or mtime.
//
// The journal is the file .local/touched-bodies inside the store directory,
// one id per line, sorted. It is per-checkout local state, and its place has
// to keep three things true: the file never appears in `git status`, it never
// syncs to the shared board, and no other checkout of the board reads it —
// the ids are the same in every clone, and another checkout's hand edit of
// one is not furrow's write. .local/ holds a .gitignore that ignores every
// file in it, itself included, so git reports nothing there and no file the
// board tracks has to name it; the directory is the checkout's own, and goes
// where the checkout goes.
//
// The journal used to be in the checkout's git directory, which kept the same
// three. A sandbox that lets furrow write the board and nothing else of the
// repository cannot write there: the journal was lost without a word, and
// every body written inside such a sandbox stayed pending (measured
// 2026-12-20). Inside the store, the journal can be written wherever the body
// it records can be. The user's state directory ($XDG_STATE_HOME) was
// rejected for it: a checkout that is deleted or moved leaves its journal
// behind there, a sandbox has one more path to allow, and every test or
// script that runs furrow writes under the developer's own home (measured
// 2026-12-20: one run of scripts/check.sh left nine journals there).
//
// The journal is best-effort, and it says when it fails. A journal that
// cannot be WRITTEN leaves the body pending — what happened before there was
// a journal, and sync discloses it — and the writing command names the ids
// and the sync that publishes them (journalNotWritten). A journal that cannot
// be CLEARED still lists ids whose bodies are published, and a later plain
// sync commits such a body again once it is modified, a hand edit included;
// the sync that could not clear it says so (journalNotCleared). The
// read-modify-write runs inside the board lock (the CLI holds it through the
// post-run journal, Sync through its commit stage); where no lock can be had
// the worst case is a dropped id, i.e. a pending body.

// localDir is the directory inside the store that belongs to this checkout
// and is never committed: the journal, and the stdin of commands that never got
// the board lock (keepStdin). git leaves it behind when the board's own files
// go (boardRemoved).
const localDir = ".local"

// touchedBodiesJournal is the journal's name under localDir.
const touchedBodiesJournal = "touched-bodies"

// localIgnore is localDir's .gitignore. Its one pattern matches the file
// itself, so the directory needs no entry in a .gitignore the board tracks.
const localIgnore = "# furrow's own record for this checkout, never committed: `furrow sync --help`.\n*\n"

// journalPath is the journal of the store at dir.
func journalPath(dir string) string {
	return filepath.Join(dir, localDir, touchedBodiesJournal)
}

// readBodyJournal returns the journaled ids, sorted (empty on any failure: an
// id that is not read is a pending body, which sync discloses).
func readBodyJournal(dir string) []string {
	data, err := os.ReadFile(journalPath(dir)) // #nosec G304 -- a fixed name inside the store directory
	if err != nil {
		return nil
	}
	var ids []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			ids = append(ids, line)
		}
	}
	sort.Strings(ids)
	return ids
}

// writeBodyJournal replaces the journal with ids, and removes the file when
// there are none. The error is the caller's to report (journalNotWritten,
// journalNotCleared): a journal failure never fails the command, and is never
// dropped.
func writeBodyJournal(dir string, ids []string) error {
	p := journalPath(dir)
	if len(ids) == 0 {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := ensureLocalDir(filepath.Dir(p)); err != nil {
		return err
	}
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	return fsstore.WriteFileAtomic(p, []byte(strings.Join(sorted, "\n")+"\n"))
}

// ensureLocalDir creates the local directory and the .gitignore that hides
// it. The .gitignore goes in before any other file does, so nothing in the
// directory is ever a file git reports.
func ensureLocalDir(local string) error {
	if err := os.MkdirAll(local, 0o755); err != nil {
		return err
	}
	ignore := filepath.Join(local, ".gitignore")
	if _, err := os.Lstat(ignore); err == nil {
		return nil
	}
	return fsstore.WriteFileAtomic(ignore, []byte(localIgnore))
}

// journalNotWritten queues the note for a journal that could not be written:
// ids are the bodies this process wrote, which a plain sync will now leave
// pending.
func (a *App) journalNotWritten(ids []string, err error) {
	a.note("could not record %d body write(s) (%s): %v — a plain `furrow sync` will leave them uncommitted, so publish them "+
		"with `furrow sync --include-body %s`; furrow keeps this record in the board directory's %s/ and has to be able to "+
		"write there", len(ids), strings.Join(ids, ", "), err, strings.Join(ids, ","), localDir)
}

// journalNotCleared queues the note for a journal that could not be rewritten
// after a sync: ids are published and still listed.
func (a *App) journalNotCleared(ids []string, err error) {
	a.note("could not drop %d published id(s) (%s) from the record of the bodies furrow wrote: %v — until it is cleared, a "+
		"plain `furrow sync` commits a recorded body whenever it is modified, a hand edit included; furrow keeps this "+
		"record in the board directory's %s/ and has to be able to write there",
		len(ids), strings.Join(ids, ", "), err, localDir)
}

// JournalTouchedBodies persists the ids of bodies THIS process wrote (and that
// nothing has committed yet — AutoCommitFlush removes what it commits from
// bodiesTouched first) into the checkout's journal, unioned with what earlier
// processes left there. The CLI calls it after every successful mutating
// command, and after a failed one that changed a body (settleWrites), and
// prints the note this queues when the journal could not be written; on
// a board outside git it is a silent no-op, since there is no sync
// to hand the knowledge to.
func (a *App) JournalTouchedBodies(ctx context.Context) {
	if len(a.bodiesTouched) == 0 {
		return
	}
	if _, err := gitrepo.Open(ctx, a.Dir); err != nil {
		return
	}
	mine := make([]string, 0, len(a.bodiesTouched))
	set := map[string]bool{}
	for id := range a.bodiesTouched {
		mine = append(mine, id)
		set[id] = true
	}
	sort.Strings(mine)
	for _, id := range readBodyJournal(a.Dir) {
		set[id] = true
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	if err := writeBodyJournal(a.Dir, ids); err != nil {
		a.journalNotWritten(mine, err)
	}
}

// settleBodyJournal is a sync's half of the journal: of the ids the sync read
// (journal), the ones whose bodies are still pending stay and the rest —
// committed just now, or already clean — are dropped. A journal that drops
// nothing is left as it is.
func (a *App) settleBodyJournal(journal, pending []string) {
	still := make(map[string]bool, len(pending))
	for _, id := range pending {
		still[id] = true
	}
	var keep, drop []string
	for _, id := range journal {
		if still[id] {
			keep = append(keep, id)
		} else {
			drop = append(drop, id)
		}
	}
	if len(drop) == 0 {
		return
	}
	if err := writeBodyJournal(a.Dir, keep); err != nil {
		a.journalNotCleared(drop, err)
	}
}
