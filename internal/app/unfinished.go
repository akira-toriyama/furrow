package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// The app's half of the unfinished-write record. The store keeps the record
// and undoes it (fsstore's unfinished.go has the reasons); this file decides
// when: the record is undone and the store guarded the moment the board lock
// is held, and a write that spans several store calls is made one (whole).

// unfinishedWrite is the record's name under localDir.
const unfinishedWrite = "unfinished-write"

// guardWrites is the first thing the holder of the board lock does: undo the
// write an earlier process left unfinished, then have the store record this
// process's own. Both need the lock — a record found without it may be one
// another process is still writing under — so a store whose lock cannot be
// had is left as it was before the record existed.
//
// An unfinished write that cannot be undone refuses the command: reading on
// would compute this write from a half-written board, which is the failure
// the record is there to end. outcome is lockBoard's: what the refused
// command leaves behind and what to run next.
func (a *App) guardWrites(outcome func() string) error {
	st, ok := a.Store.(*fsstore.Store)
	if !ok {
		return nil
	}
	record := localName(unfinishedWrite)
	undone, err := st.UndoUnfinished(record)
	if err != nil {
		// A link out of the board, at the record or at a file it names, is
		// refused as such a link is anywhere (symlink-escape): no record is
		// read through it, nor a file put back (bodyjournal.go has why).
		if refusal := escapedLocal(err, outcome); refusal != nil {
			return refusal
		}
		why := err.Error()
		if fe := core.AsError(err); fe != nil {
			why = fe.Msg
		}
		return core.Internalf("", "an earlier furrow write to this board stopped before it finished, and it could not be undone (%s) — that has to be put right first, so %s", why, outcome())
	}
	a.noteUndone(undone)
	st.GuardWrites(record, func() error {
		// KeepStdin's rule: a .local/ alone in a directory is what a removed
		// board leaves. The writes that can be a board's first stamp it
		// before they are recorded (makeBoard), so this refuses only one that
		// did not.
		if storeToBe(a.Dir) {
			return fmt.Errorf("%s holds no board yet", a.Dir)
		}
		return ensureLocalDir(a.Dir)
	})
	return nil
}

// unguardWrites ends guardWrites when the lock is given up.
func (a *App) unguardWrites() {
	if st, ok := a.Store.(*fsstore.Store); ok {
		st.Unguard()
	}
}

// noteUndone tells the caller that an unfinished write was undone, and what to
// do about it: nothing says so otherwise, and the command that stopped is one
// its caller believes ran. A record that named no changed file is not worth a
// line — that write changed nothing.
func (a *App) noteUndone(u *fsstore.Unfinished) {
	if u == nil || len(u.Restored)+len(u.Kept) == 0 {
		return
	}
	var parts []string
	if n := len(u.Restored); n > 0 {
		parts = append(parts, fmt.Sprintf("%s (%s)", plural(n, "the file it had changed is back as it was", "the %d files it had changed are back as they were"), nameSome(u.Restored)))
	}
	next := "that write did not happen, so run its command again"
	if n := len(u.Kept); n > 0 {
		what := plural(n, "one file it had changed", "%d files it had changed")
		if len(u.Restored) > 0 {
			what = plural(n, "one more", "%d more")
		}
		parts = append(parts, fmt.Sprintf("%s %s since and %s (%s)", what, plural(n, "was changed again", "were changed again"), plural(n, "is left as it is", "are left as they are"), nameSome(u.Kept)))
		next = fmt.Sprintf("read %s, then run that write's command again", plural(n, "it", "them"))
	}
	a.note("an earlier furrow write to this board stopped before it finished (%s): %s — %s",
		u.At.UTC().Format(time.RFC3339), strings.Join(parts, "; "), next)
}

// plural picks the wording for n things; many may hold one %d for n.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	if strings.Contains(many, "%d") {
		return fmt.Sprintf(many, n)
	}
	return many
}

// nameSome lists up to five names and counts the rest.
func nameSome(names []string) string {
	const most = 5
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
}

// whole runs write — the store writes of ONE change of the board, more than
// one store call — so that it lands whole or not at all: an error undoes the
// files it had changed before it is returned, and a process that dies inside
// leaves them for the next writer to undo (guardWrites). A single store call
// needs no whole: the store records a call that changes several files by
// itself.
//
// On a store that is not guarded (no board lock, the in-memory store of the
// tests, a preview's fork) it only calls write.
//
// What this process remembers of an undone write goes with it: the bodies it
// counts as its own (the autocommit and the journal would publish a body that
// is back to what an operator left there), the board it believes it wrote
// (WriteFindings would report on it), and the notes that said what the write
// did.
//
// A write that can be a board's first calls makeBoard before this.
func (a *App) whole(write func() error) error {
	if !a.landsWhole() {
		return write()
	}
	st := a.Store.(*fsstore.Store)
	touched := maps.Clone(a.bodiesTouched)
	postWrite, postEpics, epicsWritten := a.postWrite, slices.Clone(a.postEpics), a.epicsWritten
	notes := len(a.notes)
	err := st.Whole(write)
	if err != nil {
		a.bodiesTouched = touched
		a.postWrite, a.postEpics, a.epicsWritten = postWrite, postEpics, epicsWritten
		a.notes = a.notes[:min(notes, len(a.notes))]
	}
	return err
}

// makeBoard stamps a directory that is not a board yet, ahead of the recorded
// write that makes its first task or epic. Left to that write, the stamp is
// its first file, and the record is made before it: in .local/, which alone in
// a directory is what a removed board leaves (boardRemoved). A kill before
// meta.json, or the undo of a write that failed, then left a directory that
// discovery passes over, and the same command run again wrote to the central
// board instead. Stamped first, the directory is a board whatever becomes of
// the write.
//
// Only `add` and `epic add` call it: every other write is of a task or an
// epic that is there already. It is not part of whole, which also wraps
// writes that can still be refused, and a refused command stamps nothing.
func (a *App) makeBoard() error {
	st, ok := a.Store.(*fsstore.Store)
	if !ok || !st.Guarded() {
		return nil
	}
	if v, err := st.BoardVersion(); err != nil || v != 0 {
		return err
	}
	// Init's stamp: the store stamps a fresh board at its first write, and
	// refuses one that holds shards and no meta.json as that write would.
	return st.Save(&core.Index{Tasks: []core.Task{}})
}

// landsWhole reports whether whole undoes a write that fails or stops.
func (a *App) landsWhole() bool {
	st, ok := a.Store.(*fsstore.Store)
	return ok && st.Guarded()
}

// saveProseAndIndex lands the bodies and then the index of one change of the
// board. The prose goes first: it is the half that can fail for a reason the
// index cannot. With any prose at all the two are one write (whole), since a
// note is not idempotent and an occurrence's body without its shard is a file
// nothing owns.
//
// Before the first file, it refuses a write that would put a task in the
// ready-blocked error (refuseReadyBlocked).
func (a *App) saveProseAndIndex(idx *core.Index, bodies map[string]string) error {
	if err := a.refuseReadyBlocked(idx); err != nil {
		return err
	}
	if len(bodies) == 0 {
		return a.saveIndex(idx)
	}
	return a.whole(func() error {
		if err := a.saveBodies(bodies); err != nil {
			return err
		}
		return a.saveIndex(idx)
	})
}
