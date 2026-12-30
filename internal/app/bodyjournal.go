package app

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v12/internal/store/fsstore"
)

// The touched-bodies journal makes "furrow itself wrote this body" durable
// across processes, so a plain `furrow sync` can commit the prose that `furrow
// note` / `edit --body` / `done --note` / `apply` wrote WITHOUT ever sweeping a
// co-located operator's hand edits. App.bodiesTouched already knows the ids
// within one process; this file carries that knowledge to the next one — as a
// recorded fact, never an inference from file content or mtime.
//
// The journal is the file .local/touched-bodies inside the store directory,
// one body per line, sorted: its id and the blob git makes of the text furrow
// wrote (bodyWrite). It is per-checkout local state, and its place has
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
// be CLEARED still lists bodies that are published. A later sync tells that
// from the record's blob (written); a record without one commits its body
// again once it is modified, a hand edit included, and the sync that could not
// clear it says so (journalNotCleared). The
// read-modify-write runs inside the board lock (the CLI holds it through the
// post-run journal, Sync through its commit stage); where no lock can be had
// the worst case is a dropped id, i.e. a pending body.

// localDir is the directory inside the store that belongs to this checkout
// and is never committed: the journal, and the stdin of commands that failed
// (KeepStdin). git leaves it behind when the board's own files go
// (boardRemoved).
const localDir = ".local"

// touchedBodiesJournal is the journal's name under localDir.
const touchedBodiesJournal = "touched-bodies"

// localIgnore is localDir's .gitignore. Its one pattern matches the file
// itself, so the directory needs no entry in a .gitignore the board tracks.
const localIgnore = "# furrow's own record for this checkout, never committed: `furrow sync --help`.\n*\n"

// Every file of localDir is reached through a root on the board's directory
// (fsstore's WriteFileIn and the rest), never by a path: git writes a link
// where a commit holds one, and `git add -f` commits one in localDir as well as
// localDir itself. Followed, a localDir that leads out of the board had its
// records and its .gitignore written there, and its records read from there —
// the record of an unfinished write puts files of the board back from what it
// says (t-nn87). A name that leads out is refused (kind symlink-escape) and
// nothing is read or written there.

// localName is name, a file of localDir, as the board's root names it.
func localName(name string) string { return localDir + "/" + name }

// readLocal reads the file name of the local directory of the board at dir.
func readLocal(dir, name string) ([]byte, error) {
	return fsstore.ReadFileIn(dir, localName(name))
}

// writeLocal writes the file name of the local directory of the board at dir,
// atomically, and makes the directory first (ensureLocalDir).
func writeLocal(dir, name string, data []byte) error {
	if err := ensureLocalDir(dir); err != nil {
		return err
	}
	return fsstore.WriteFileIn(dir, localName(name), data)
}

// removeLocal removes the file name of the local directory of the board at
// dir; one that is not there is not an error.
func removeLocal(dir, name string) error {
	return fsstore.RemoveIn(dir, localName(name))
}

// hasLocal reports whether the local directory of the board at dir holds the
// file name, as far as a read can tell: a name that cannot be reached, one
// that leads out of the board included, is not there.
func hasLocal(dir, name string) bool {
	_, err := fsstore.StatIn(dir, localName(name))
	return err == nil
}

// escapedLocal is err when it refuses a name that leads out of the board
// (symlink-escape), with clause — what the refused command left behind and
// what to run next — added after it; nil for any other error, which the caller
// handles as it did.
func escapedLocal(err error, clause func() string) error {
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSymlinkEscape {
		return nil
	}
	c := *fe
	c.Msg += "; " + clause()
	return &c
}

// bodyWrite is one line of the journal: furrow wrote the body of ID, and Blob
// is the id of the blob git makes of the file as that write left it.
//
// The blob is what ends the record without a sync. A commit made by hand
// publishes furrow's text as well as a sync does, and the journal never hears
// of it: the id stayed, and the next plain sync committed whatever had been
// typed into the body since, under no name (t-b8c8). With the blob, sync can
// see that the text it was to publish is in the history already (written).
//
// Blob is "" in a line an older furrow wrote, which had the id alone, and for
// a body git could not hash. Such a record stands until a sync settles it, as
// every record did.
type bodyWrite struct {
	ID   string
	Blob string
}

// readBodyJournal returns the journal, sorted by id (empty on any failure: a
// body that is not read is a pending body, which sync discloses).
func readBodyJournal(dir string) []bodyWrite {
	data, err := readLocal(dir, touchedBodiesJournal)
	if err != nil {
		return nil
	}
	var journal []bodyWrite
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		switch len(fields) {
		case 1:
			journal = append(journal, bodyWrite{ID: fields[0]})
		case 2:
			journal = append(journal, bodyWrite{ID: fields[0], Blob: fields[1]})
		}
	}
	sort.Slice(journal, func(i, j int) bool { return journal[i].ID < journal[j].ID })
	return journal
}

// writeBodyJournal replaces the journal, and removes the file when it is
// empty. The error is the caller's to report (journalNotWritten,
// journalNotCleared): a journal failure never fails the command, and is never
// dropped.
func writeBodyJournal(dir string, journal []bodyWrite) error {
	if len(journal) == 0 {
		return removeLocal(dir, touchedBodiesJournal)
	}
	lines := make([]string, len(journal))
	for i, w := range journal {
		lines[i] = strings.TrimSpace(w.ID + " " + w.Blob)
	}
	sort.Strings(lines)
	return writeLocal(dir, touchedBodiesJournal, []byte(strings.Join(lines, "\n")+"\n"))
}

// ensureLocalDir creates the local directory of the board at dir and the
// .gitignore that hides it. The .gitignore goes in before any other file does,
// so nothing in the directory is ever a file git reports.
func ensureLocalDir(dir string) error {
	if err := fsstore.MkdirAllIn(dir, localDir); err != nil {
		return err
	}
	ignore := localName(".gitignore")
	if _, err := fsstore.StatIn(dir, ignore); err == nil {
		return nil
	}
	return fsstore.WriteFileIn(dir, ignore, []byte(localIgnore))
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
// after a sync: drop is published and still listed. The warning is for the
// records that name no text, the only ones sync cannot tell are over.
func (a *App) journalNotCleared(drop []bodyWrite, err error) {
	ids := make([]string, len(drop))
	risk := ""
	for i, w := range drop {
		ids[i] = w.ID
		if w.Blob == "" && risk == "" {
			risk = "until it is cleared, a plain `furrow sync` commits a recorded body whenever it is modified, a hand edit included; "
		}
	}
	a.note("could not drop %d published id(s) (%s) from the record of the bodies furrow wrote: %v — %sfurrow keeps this "+
		"record in the board directory's %s/ and has to be able to write there",
		len(ids), strings.Join(ids, ", "), err, risk, localDir)
}

// JournalTouchedBodies persists the bodies THIS process wrote (and that
// nothing has committed yet — AutoCommitFlush removes what it commits from
// bodiesTouched first) into the checkout's journal, beside what earlier
// processes left there; a body written again gets the blob of this write. The
// CLI calls it after every successful mutating
// command, and after a failed one that changed a body (settleWrites), and
// prints the note this queues when the journal could not be written; on
// a board outside git it is a silent no-op, since there is no sync
// to hand the knowledge to.
func (a *App) JournalTouchedBodies(ctx context.Context) {
	if len(a.bodiesTouched) == 0 {
		return
	}
	r, err := gitrepo.Open(ctx, a.Dir)
	if err != nil {
		return
	}
	mine := make([]string, 0, len(a.bodiesTouched))
	for id := range a.bodiesTouched {
		mine = append(mine, id)
	}
	sort.Strings(mine)
	blobs := map[string]string{}
	paths := make([]string, len(mine))
	for i, id := range mine {
		paths[i] = specJoin(r.DirSpec(), core.BodyPath(id))
	}
	found := r.WorktreeBlobs(ctx, paths...)
	for i, id := range mine {
		blobs[id] = found[paths[i]]
	}
	journal := make([]bodyWrite, 0, len(mine))
	for _, id := range mine {
		journal = append(journal, bodyWrite{ID: id, Blob: blobs[id]})
	}
	for _, w := range readBodyJournal(a.Dir) {
		if !a.bodiesTouched[w.ID] {
			journal = append(journal, w)
		}
	}
	if err := writeBodyJournal(a.Dir, journal); err != nil {
		a.journalNotWritten(mine, err)
	}
}

// written names the bodies of the journal that are still furrow's to publish:
// the ids a plain sync commits as if they were named with --include-body.
// changes is the board's dirty paths.
//
// A record ends when the text furrow wrote has been committed, by whoever:
// what the file holds beyond it was typed by hand afterwards, and is its
// author's to publish. HEAD holding that text says so. So does an earlier
// commit, when the file is no longer as furrow left it: without that, a second
// commit made by hand would bring the record back. A file that is still as
// furrow left it is furrow's whatever the history holds, since an edit can
// write a text the body had before.
//
// A hand edit over a write that nothing has committed goes out with it, as it
// always did: the two are one file, and furrow's half is not to be held back.
func (s *syncRun) written(journal []bodyWrite, changes []gitrepo.Change) []string {
	modified := make(map[string]bool, len(changes))
	for _, ch := range changes {
		modified[ch.Path] = !ch.Untracked && !ch.Deleted
	}
	ids := make([]string, 0, len(journal))
	var ask []bodyWrite
	var paths []string
	for _, w := range journal {
		path := specJoin(s.spec, core.BodyPath(w.ID))
		if w.Blob == "" || !modified[path] {
			ids = append(ids, w.ID)
			continue
		}
		ask = append(ask, w)
		paths = append(paths, path)
	}
	if len(ask) == 0 {
		return ids // in the journal's order, which is sorted
	}
	head := s.r.TreeBlobs(s.ctx, "HEAD", paths...)
	now := s.r.WorktreeBlobs(s.ctx, paths...)
	for i, w := range ask {
		switch path := paths[i]; {
		case head[path] == w.Blob:
		case now[path] == w.Blob:
			ids = append(ids, w.ID)
		case s.r.HadBlob(s.ctx, path, w.Blob):
		default:
			ids = append(ids, w.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

// settleBodyJournal is a sync's half of the journal: of the records the sync
// read (journal), the ones that still stand (written) and whose bodies are
// still pending stay, and the rest — committed just now, by hand before, or
// already clean — are dropped. A journal that drops nothing is left as it is.
func (a *App) settleBodyJournal(journal []bodyWrite, written, pending []string) {
	still := make(map[string]bool, len(pending))
	for _, id := range pending {
		still[id] = slices.Contains(written, id)
	}
	var keep, drop []bodyWrite
	for _, w := range journal {
		if still[w.ID] {
			keep = append(keep, w)
		} else {
			drop = append(drop, w)
		}
	}
	if len(drop) == 0 {
		return
	}
	if err := writeBodyJournal(a.Dir, keep); err != nil {
		a.journalNotCleared(drop, err)
	}
}
