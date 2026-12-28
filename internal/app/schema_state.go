package app

import (
	"os"
	"path/filepath"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/store/fsstore"
)

// A board is not one store: once anything has been archived it is TWO — the hot
// `.furrow/` and the sibling `.furrow/archive/` — and BOTH carry a meta.json,
// so both have a layout version and both are gated on write.
//
// Everything that REPORTS the board's schema state has to say so about the whole
// board, not just the hot half — and has to say which half it means. The two
// stores are gated apart: with archive/ alone behind, every read and write of
// the hot store passes, and only what opens archive/ is refused. So the state is
// the worst across the two, while `writable` — the key the sync-task-lane.yml
// pre-flight branches on — is the hot store's own answer. It used to be false
// there too, and stopped CI in front of a write that would have landed
// (t-mh2d). Refusing those writes instead was the other way to make the two
// agree. It was not taken: the hot shards are on this binary's layout, so
// nothing is misread, and an archive one stale clone pushed would stop every
// other clone. This file is the one place that folds the stores together, so
// the answer cannot diverge between the commands that report it.
//
// A symbolic link that leads out of the hot store makes `writable` false too,
// where it halts more than what is behind it (haltingLink, t-ayjw). A link at
// one body, one attached file or one epic shard does not: only the commands that
// open that file are refused, and false would stop the lane sync of every repo
// on the board for it. `doctor` names each of those links as an error. A link in
// archive/ is archive/'s, as its layout is.

// storeVersion is one store of a board and the layout version it declares.
type storeVersion struct {
	Path    string
	Store   Store
	Version int
	Archive bool  // the archive/ store, not the hot one
	Board   int   // the version the hot store declares (its own, for the hot one)
	Err     error // meta.json unreadable — reported, never guessed
}

// refusal is the error a command that loads this store ends with because of its
// meta.json, word for word; nil when the store loads. A store the write gate
// would stamp (no version, no shard) loads too.
func (s storeVersion) refusal() error {
	err := s.Err
	if err == nil {
		err = s.Store.Writable()
		if ce := core.AsError(err); ce != nil && ce.Kind == core.KindSchemaUpgradeRequired {
			err = core.CheckReadable(s.Version)
		}
	}
	if err != nil && s.Archive {
		return inArchive(archiveFloor(err, s.Path, s.Board))
	}
	return err
}

// loadRefusal is the error a command that loads this store's tasks and epics
// ends with: its meta.json's refusal, else the first shard that does not
// decode; nil when the store loads.
func (s storeVersion) loadRefusal() error {
	if err := s.refusal(); err != nil {
		return err
	}
	_, err := s.Store.Load()
	if err == nil {
		_, err = s.Store.LoadEpics()
	}
	if err != nil && s.Archive {
		return inArchive(err)
	}
	return err
}

// boardStores returns every store this board is made of, hot first, each with the
// version it declares. The archive store is included only when it exists on disk
// (a board that has never archived is one store). A non-file-backed store (the
// in-memory one used by tests) is just itself.
func (a *App) boardStores() []storeVersion {
	out := make([]storeVersion, 0, 2)
	v, err := a.Store.BoardVersion()
	out = append(out, storeVersion{Path: a.Dir, Store: a.Store, Version: v, Board: v, Err: err})

	if a.Dir == "" {
		return out
	}
	arcDir := filepath.Join(a.Dir, "archive")
	if fi, err := os.Stat(arcDir); err != nil || !fi.IsDir() {
		return out
	}
	arc, err := a.archiveStore()
	if err != nil {
		return out
	}
	av, aerr := arc.BoardVersion()
	return append(out, storeVersion{Path: arcDir, Store: arc, Version: av, Archive: true, Board: v, Err: aerr})
}

// Writable is the hot store's write gate as a read: nil when this binary may
// write the board, else the schema-upgrade-required / schema-too-new error a
// write would fail with — for a caller that must know before it starts
// whether a write can land (sync's shard merge).
func (a *App) Writable() error { return a.Store.Writable() }

// linksOut is the refusals that wait in the store s at the links out of it
// (fsstore's LinksOut), the hot store's .local/ included; nil for a store with
// no files.
func (a *App) linksOut(s storeVersion) []*core.Error {
	st, ok := s.Store.(*fsstore.Store)
	if !ok {
		return nil
	}
	links := st.LinksOut()
	if !s.Archive {
		links = append(links, fsstore.LinksOutIn(a.Dir, localDir)...)
	}
	return links
}

// haltingLink is the refusal of the first link out of the hot store that halts
// its writes, nil when there is none: the store's own (fsstore's HaltingLink),
// then .local/ or a record in it that lockBoard reads before any write starts.
func (a *App) haltingLink() error {
	st, ok := a.Store.(*fsstore.Store)
	if !ok {
		return nil
	}
	if link := st.HaltingLink(); link != nil {
		return link
	}
	for _, record := range []string{unfinishedWrite, unfinishedPull, strandedStashRecord} {
		if _, err := fsstore.StatIn(a.Dir, localName(record)); core.AsError(err) != nil {
			return err
		}
	}
	return nil
}

// schemaState folds the board's stores into the one answer `furrow board` and
// `doctor` print: the WORST state across them, the version to
// report with it (the oldest store's — that is the one holding the board back),
// and the refusal behind it.
//
// It never fails. A board whose meta.json cannot be read is REPORTED as
// unreadable, not raised — `board` is the last command that still works when the
// board and the binary disagree, and CI reads it precisely then.
func (a *App) schemaState() SchemaTriple {
	stores := a.boardStores()
	hot := stores[0].refusal() == nil
	out := schemaTriple(core.SchemaVersion, SchemaCurrent, nil)
	out.Writable = hot
	if out.LinkErr = a.haltingLink(); out.LinkErr != nil {
		out.Writable = false
	}
	worst := func(s storeVersion, state string) {
		out.SchemaVersion, out.SchemaState, out.SchemaErr = s.Version, state, s.refusal()
		out.ArchiveOnly = hot
	}
	for _, s := range stores {
		switch {
		case s.Err != nil, s.Version < 1 && s.refusal() != nil:
			// Unreadable dominates everything: we cannot even say what it is. A
			// store that has shards and declares no version is in the same state.
			worst(s, SchemaUnreadable)
			return out
		case s.Version > core.SchemaVersion:
			// Too-new dominates outdated: the binary, not the board, is the problem.
			worst(s, SchemaTooNew)
			return out
		case s.refusal() != nil:
			// Behind. Report the OLDEST such version, so `upgrade`'s from/to and
			// `board`'s schema_version name the same number.
			if out.SchemaState == SchemaCurrent || s.Version < out.SchemaVersion {
				worst(s, SchemaOutdated)
			}
		case out.SchemaState == SchemaCurrent && s.Version < out.SchemaVersion:
			// All stores current so far; keep the lowest declared version (they agree).
			out.SchemaVersion = s.Version
		}
	}
	return out
}
