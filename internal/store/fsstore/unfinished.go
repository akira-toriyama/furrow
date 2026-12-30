package fsstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The unfinished-write record: how a write of several files lands whole.
//
// Every file is written tmp+rename, so no FILE is ever half-written. A write
// is often several files, though — the close of a repeating task is the closed
// shard and the next occurrence's, an anchor move is every follower and the
// epic — and a kill, a power cut or a full disk between two of them left the
// first on disk and the rest not. The same command, run again, then met a
// board it had half-changed: a closed task carries no rule, so its series
// ended at exit 0, and followers that had moved were moved a second time
// (t-0b42, items 8 and 7).
//
// The write order alone cannot close that. For the series a better order
// exists and Save uses it (a new shard before a changed one). For a move by a
// number of days none does: a follower carries its dates and no trace of the
// day they were counted from, so whichever of the followers and the epic lands
// first, a re-run reads a board that does not say which followers are done.
// Saying it in a shard is a field every binary must agree on, which is a new
// layout.
//
// So a write of several files is recorded while it runs: what each file held
// before the write changed it, durable before that file changes, removed
// after the last one has. A record that outlives its write is an unfinished
// write, and the next writer undoes it — the app, once it holds the board
// lock and before it reads anything (App.lockBoard) — by putting those files
// back. The write then did not happen, and its command, run again, does what
// it would have done the first time. Undone, not finished: finishing needs
// the intent of the write, which only its command has, and a command that
// adds to what it finds (a note, a shift by days) would then be applied twice
// by the re-run its caller owes it anyway.
//
// The record belongs to one checkout: the app keeps it in .local/, which git
// ignores. It is reached through the store's root like every file of the
// store (root.go): a .local/ that a pull brought in as a link out of the board
// had the record read from there, files put back from what it said, and the
// record written there (t-nn87). It needs no reader in another clone, because
// the half-written board does not leave the checkout through furrow: `sync`
// takes the board lock as every writer does, so it undoes first and commits
// the board the write found. Whoever runs the command again after that sync,
// here or in another clone, starts from that board. A mark the board tracks
// instead (a line in a body, a file beside the shards) would be seen
// everywhere, and would be one more thing every binary has to read the same
// way. What the record does not cover:
//   - a half-written board committed by hand (`git commit`, `git push`) is
//     what other clones get, with nothing to say what it is;
//   - a store whose lock cannot be had is not guarded: without the lock, a
//     record another process is still writing under cannot be told from an
//     unfinished one;
//   - a read takes no lock and undoes nothing, so it shows the half-written
//     board until the next write;
//   - a power cut, beyond what the filesystem gives: the record's bytes are
//     fsynced, but its directory entry, like the renames of the files
//     themselves, is durable only in the order the filesystem commits its
//     metadata in. A write whose record's removal was lost with the power is
//     undone although its command had exited 0.
//
// Only what the write left is put back. A file that holds neither what the
// record found there nor what the write put there was changed by someone
// since (a hand edit, a `git checkout`); it is left as it is and reported.

// writeGuard is the record a store keeps while it is guarded.
type writeGuard struct {
	record  string       // the record's name in the store; "" = not guarded
	prepare func() error // makes the record's directory, before the record
	rec     *recording   // the write being recorded; nil between writes
}

// recording is one write being recorded.
type recording struct {
	f *os.File // the record; nil until the write changes its first file
	// unseen puts an index's Seen marks back, oldest first: Save marks what it
	// wrote, and an index that outlives an undone write must not believe the
	// store holds it.
	unseen []func()
}

func (r *recording) close() {
	if r.f != nil {
		_ = r.f.Close()
	}
}

// recordHeader opens a record. The version is for a later furrow: one that
// writes another shape must not have this one parse it.
const recordHeader = "furrow unfinished write v1\n"

// GuardWrites makes every write of more than one file a recorded one: a call
// that changes several files (Save, SaveBodies), and whatever runs inside
// Whole. record is where the record goes, a slash-separated name under the
// store's directory, and prepare makes its directory.
//
// The caller must hold the board lock from here until Unguard, and must have
// called UndoUnfinished first: a record at this path is then this process's
// own, and one found there by the next holder of the lock is unfinished.
func (s *Store) GuardWrites(record string, prepare func() error) {
	s.guard.record, s.guard.prepare = record, prepare
}

// Unguard ends GuardWrites.
func (s *Store) Unguard() { s.guard.record, s.guard.prepare = "", nil }

// Guarded reports whether a write of several files would be recorded.
func (s *Store) Guarded() bool { return s.guard.record != "" }

// Whole runs write as one write of the board. On a guarded store, an error
// from write undoes every file it changed before Whole returns that error, and
// a process that dies inside leaves the record for the next writer to undo.
// On an unguarded store it only calls write, which is what every write was
// before the record existed.
//
// It nests: inside a recorded write it only calls write, and the outermost
// Whole decides.
func (s *Store) Whole(write func() error) error {
	if !s.Guarded() || s.guard.rec != nil {
		return write()
	}
	g := s.guard
	rec := &recording{}
	g.rec = rec
	returned := false
	defer func() {
		// A panic leaves the record where a kill would.
		if !returned {
			g.rec = nil
			rec.close()
		}
	}()
	err := write()
	returned = true
	g.rec = nil
	rec.close()
	if rec.f == nil {
		return err // no file was changed
	}
	undo := func() error {
		_, undoErr := s.UndoUnfinished(g.record)
		if undoErr == nil {
			for _, putBack := range slices.Backward(rec.unseen) {
				putBack()
			}
		}
		return undoErr
	}
	if err != nil {
		if undoErr := undo(); undoErr != nil {
			return notUndone(err, undoErr)
		}
		return err
	}
	kept := s.unlink(g.record)
	if kept == nil {
		return nil
	}
	// A record left behind makes the next writer undo a write its caller was
	// told had landed. Undo it now and say so instead — in one account of
	// where the board stands. An undo that fails here most often fails on that
	// same record, after the files are back, so the error does not say which
	// state they are in: the next write settles it either way.
	if undoErr := undo(); undoErr != nil {
		return core.Internalf("", "the write landed, but the record kept while it ran could not be removed (%v), and undoing the write here failed too (%v) — the next furrow write on this board undoes it before it starts, so run this command again", kept, undoErr)
	}
	return core.Internalf("", "the write landed, but the record kept while it ran could not be removed (%v), and the next furrow write undoes whatever that record names — so the write has been undone and nothing is changed", kept)
}

// notUndone is err, the failure of a write, with what it leaves behind when
// the files it had changed could not be put back either.
func notUndone(err, undoErr error) error {
	left := fmt.Sprintf("the files this write had already changed could not be put back (%v); the next furrow write on this board puts them back before it starts", undoErr)
	if fe := core.AsError(err); fe != nil {
		c := *fe
		c.Msg += " — " + left
		return &c
	}
	return core.Internalf("", "%v — %s", err, left)
}

// change is one file a write is about to change: the bytes it puts at path,
// or gone when it removes the file. path is the file's name in the store,
// relative to its directory and slash-separated.
type change struct {
	path string
	data []byte
	gone bool
}

// recordBefore records what each file holds now, before the caller changes
// it, and returns once the record is durable. It does nothing outside a
// recorded write. Every change of a file under the store goes through it or
// through a helper that does (atomicWrite, remove).
func (s *Store) recordBefore(changes ...change) error {
	if s.guard.rec == nil || len(changes) == 0 {
		return nil
	}
	g := s.guard
	var buf bytes.Buffer
	if g.rec.f == nil {
		buf.WriteString(recordHeader)
	}
	for _, c := range changes {
		if !recordable(c.path) {
			return core.Internalf("", "cannot record a write to %s: not a file of the store at %s", c.path, s.root)
		}
		had := "-"
		before, err := s.readFile(c.path)
		switch {
		case err == nil:
			had = strconv.Itoa(len(before))
		case !os.IsNotExist(err):
			return failed(err, "", "read %s before changing it: %v", c.path, err)
		}
		after := "-"
		if !c.gone {
			after = digest(c.data)
		}
		buf.WriteString(c.path + "\t" + had + "\t" + after + "\n")
		if had != "-" {
			buf.Write(before)
			buf.WriteByte('\n')
		}
	}
	if g.rec.f == nil {
		// Refused, not written unrecorded: the caller asked for a write that
		// lands whole, and without the record a stop part-way is the silent
		// half-write again.
		unrecorded := func(err error) error {
			if fe := core.AsError(err); fe != nil && fe.Kind == core.KindSymlinkEscape {
				return fe
			}
			return core.Internalf("", "a write of several files is recorded at %s while it runs, and that record could not be written (%v) — nothing was changed; furrow has to be able to write there", s.abs(g.record), err)
		}
		if g.prepare != nil {
			if err := g.prepare(); err != nil {
				return unrecorded(err)
			}
		}
		f, err := s.createRecord(g.record)
		if os.IsExist(err) {
			return core.Internalf("", "a write to this board that could not be undone is still on record at %s — nothing was changed; the next furrow command that writes the board undoes it first, so run this one again", s.abs(g.record))
		}
		if err != nil {
			return unrecorded(err)
		}
		g.rec.f = f
	}
	if _, err := g.rec.f.Write(buf.Bytes()); err != nil {
		return core.Internalf("", "write the record of this write: %v", err)
	}
	if err := g.rec.f.Sync(); err != nil {
		return core.Internalf("", "fsync the record of this write: %v", err)
	}
	return nil
}

// recordable reports whether rel, a slash-separated path, names a file inside
// the store that a record may hold: nothing above the store, no name the
// record's own line format cannot carry.
func recordable(rel string) bool {
	return rel != "" && filepath.IsLocal(filepath.FromSlash(rel)) && !strings.ContainsAny(rel, "\t\n")
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// remark sets the Seen mark of id on idx — data, or nil for a shard that is
// gone — and remembers the mark it replaced for a write that is undone.
func (s *Store) remark(idx marks, id string, data []byte) {
	prev, met := idx.Seen(id)
	if data == nil {
		idx.Forget(id)
	} else {
		idx.MarkSeen(id, data)
	}
	if s.guard.rec == nil {
		return
	}
	s.guard.rec.unseen = append(s.guard.rec.unseen, func() {
		if met {
			idx.MarkSeen(id, prev)
		} else {
			idx.Forget(id)
		}
	})
}

// remove deletes a file of the store, recorded like a write. A file that is
// not there is not an error.
func (s *Store) remove(path string) error {
	if err := s.recordBefore(change{path: path, gone: true}); err != nil {
		return err
	}
	if err := s.reach(path); err != nil {
		return err
	}
	return s.unlink(path)
}

// createRecord creates the record of a write, name under the store's
// directory, for appending. O_EXCL: a record already there is an unfinished
// write nobody undid, and writing over it would lose what it holds — the
// caller tells that error by os.IsExist. The file outlives the root it was
// opened through.
func (s *Store) createRecord(name string) (*os.File, error) {
	return in(s, func(t *tree) (*os.File, error) {
		// #nosec G304 G302 -- a name under the store's root, which refuses any other.
		f, err := t.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o644)
		return f, t.leaves(name, err)
	})
}

// abs is name, a file of the store, as a path: for a message.
func (s *Store) abs(name string) string {
	return filepath.Join(s.root, filepath.FromSlash(name))
}

// unlink is tree.remove on the store's directory, opened for this call. A
// store with no directory holds no file to remove.
func (s *Store) unlink(path string) error {
	t, err := s.open()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer t.close()
	return t.remove(path)
}

// CutWrites has the store ask cut before it changes each file, which is how a
// test stops a write between two files: an error from cut fails the write
// there, and a panic leaves the board as a kill there would. Only tests call
// it.
func (s *Store) CutWrites(cut func(path string) error) { s.cut = cut }

// reach is called with each file the store is about to change, by its name in
// the store; cut is given the file's path.
func (s *Store) reach(path string) error {
	if s.cut == nil {
		return nil
	}
	return s.cut(s.abs(path))
}

// Unfinished is what UndoUnfinished found and did. The paths are relative to
// the store, slash-separated, in the order the write changed them.
type Unfinished struct {
	// At is when the write last added to its record.
	At time.Time
	// Restored are the files put back as the write found them.
	Restored []string
	// Kept are the files the write had changed that hold something else now.
	// They are left as they are.
	Kept []string
}

// entry is one line of a record with the bytes that follow it.
type entry struct {
	path   string
	had    bool   // the file existed
	before []byte // what it held
	after  string // digest of what the write put there, "-" for a removal
}

// UndoUnfinished puts back every file the record at record (its name in the
// store, as GuardWrites takes it) names and removes the record. It returns nil
// when there is no record. The caller holds the board lock: only then is a
// record nobody is writing under.
//
// A file is put back only while it holds what the write put there; one that
// already holds what the record found is done, and any other content is kept
// (Unfinished.Kept). So it can be run again after it failed part-way, and a
// record that is older than a later change of the same file takes nothing
// from that change.
func (s *Store) UndoUnfinished(record string) (*Unfinished, error) {
	data, err := s.readFile(record)
	// ENOTDIR: a file stands where the record's directory would be, so no
	// record was ever kept there.
	if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err != nil {
		return nil, failed(err, "", "read the record of an unfinished write at %s: %v", s.abs(record), err)
	}
	entries, ok := parseRecord(data)
	if !ok {
		return nil, core.Internalf("", "%s is not a record this furrow can read, so an unfinished write on this board cannot be undone here — a newer furrow wrote it; run that furrow, or remove the file to keep the board as it is", s.abs(record))
	}
	out := &Unfinished{}
	if fi, err := s.stat(record); err == nil {
		out.At = fi.ModTime()
	}
	// A file the write changed twice has two entries: the first holds what
	// the write found, and either digest is the write's own.
	first := map[string]entry{}
	afters := map[string]map[string]bool{}
	var order []string
	for _, e := range entries {
		if _, seen := first[e.path]; !seen {
			first[e.path] = e
			afters[e.path] = map[string]bool{}
			order = append(order, e.path)
		}
		afters[e.path][e.after] = true
	}
	var t *tree
	if len(order) > 0 {
		// The store's own root, not the record's word, is what keeps a path
		// the record names inside the store.
		if t, err = s.open(); err != nil {
			return nil, failed(err, "", "open %s to undo an unfinished write: %v", s.root, err)
		}
		defer t.close()
	}
	for _, rel := range slices.Backward(order) {
		e := first[rel]
		path := t.abs(rel)
		cur, err := t.readFile(rel)
		exists := err == nil
		if err != nil && !os.IsNotExist(err) {
			return nil, failed(err, "", "read %s to undo an unfinished write: %v", path, err)
		}
		if exists == e.had && bytes.Equal(cur, e.before) {
			continue
		}
		now := "-"
		if exists {
			now = digest(cur)
		}
		if !afters[rel][now] {
			out.Kept = append(out.Kept, rel)
			continue
		}
		if e.had {
			if dir := dirOf(rel); dir != "." {
				if err := t.mkdirAll(dir); err != nil {
					return nil, failed(err, "", "put %s back: %v", path, err)
				}
			}
			if err := t.write(rel, e.before); err != nil {
				return nil, err
			}
		} else if err := t.remove(rel); err != nil {
			return nil, failed(err, "", "remove %s to undo an unfinished write: %v", path, err)
		}
		out.Restored = append(out.Restored, rel)
	}
	if err := s.unlink(record); err != nil {
		return nil, failed(err, "", "remove the record of an unfinished write at %s: %v", s.abs(record), err)
	}
	reverse(out.Restored)
	reverse(out.Kept)
	return out, nil
}

func reverse(s []string) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}

// parseRecord reads the entries of a record. ok is false for a file that is
// not a record of this version.
//
// It stops at the first entry that is not whole and keeps the ones before it.
// recordBefore appends the entries of one call in one write and returns only
// after an fsync, and no file changes before it returns: an entry that is cut
// short, and every entry after it, names a file the write never reached.
func parseRecord(data []byte) (entries []entry, ok bool) {
	if len(data) < len(recordHeader) {
		// The header and the first entries go out in one write, so a file cut
		// inside the header is a record with no entry.
		return nil, strings.HasPrefix(recordHeader, string(data))
	}
	if string(data[:len(recordHeader)]) != recordHeader {
		return nil, false
	}
	rest := data[len(recordHeader):]
	for len(rest) > 0 {
		nl := bytes.IndexByte(rest, '\n')
		if nl < 0 {
			break
		}
		fields := strings.Split(string(rest[:nl]), "\t")
		rest = rest[nl+1:]
		if len(fields) != 3 || !recordable(fields[0]) {
			break
		}
		e := entry{path: fields[0], after: fields[2]}
		if fields[1] != "-" {
			n, err := strconv.Atoi(fields[1])
			if err != nil || n < 0 || len(rest) < n+1 || rest[n] != '\n' {
				break
			}
			e.had, e.before = true, rest[:n]
			rest = rest[n+1:]
		}
		entries = append(entries, e)
	}
	return entries, true
}
