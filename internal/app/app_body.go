// Prose: bodies are written FIRST and every body write stamps `updated` (the
// shard cannot see a body), and every write goes through saveBody/saveBodies so
// it rides the per-checkout body journal. A replacement byte-identical to the
// stored body is not a write: it stamps nothing and journals nothing. A body
// and the shard that stamps it are one write (editProse, mutateProse).
//
// A task's body and an epic's are one kind of file in one directory
// (core.BodyPath), and the writes here are one implementation for both: all
// that differs is which shard's `updated` moves (editProse).

package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// EditPath ensures the body file of the entity ref names exists (creating an
// empty one if needed) and returns its absolute path for the CLI to hand to
// $EDITOR.
//
// ref may name a TASK or an EPIC, routed by Route — store membership,
// never the id's prefix. There is nothing to specialize beyond the lookup: both
// entities' prose lives in the one bodies/ directory (core.BodyPath), so the
// path this returns is the same kind of file either way. An unresolvable ref
// fails as the entity its prefix suggests: NotFound (exit 1) for a task-shaped
// one, the epic resolver's exit 2 + candidates for an `e-` one.
func (a *App) EditPath(ref string) (string, error) {
	id := ref
	route, err := a.Route(ref)
	if err != nil {
		return "", err
	}
	if route.Epic {
		epics, err := route.epicsRead()
		if err != nil {
			return "", err
		}
		e, err := a.epicRecordIn(ref, epics)
		if err != nil {
			return "", err
		}
		id = e.ID
	} else {
		idx, lerr := route.board()
		if lerr != nil {
			return "", lerr
		}
		id = idx.ResolveID(id)
		if _, i := idx.Find(id); i < 0 {
			return "", a.notFoundTask(id)
		}
	}
	if !a.Store.BodyExists(id) {
		if err := a.saveBody(id, ""); err != nil {
			return "", err
		}
	}
	p := a.Store.BodyFile(id)
	if p == "" {
		return "", core.Internalf(id, "this store is not file-backed; cannot edit")
	}
	return p, nil
}

// BodyWrite is what one write of a body left, of the task or the epic its
// ref names: Task for a task, Epic and EpicBefore for an epic.
type BodyWrite struct {
	// Task is the task as written. What it was before is App.Before's to say.
	Task *core.Task
	// Epic is the epic as written, EpicBefore the epic as the write found it.
	EpicBefore, Epic *core.Epic
	// Section is the section the write named, as the body holds it after the
	// write: the zero Section for a write that names none.
	Section core.Section
	// Line is the line a note went beside (AddNoteBeside), "" for every other
	// write.
	Line string
	// Wrote is false for a body the write found as it would leave it: nothing
	// was written, journaled or stamped.
	Wrote bool
}

// AddNote appends text as a new paragraph to the body of the task or the epic
// the route names AND stamps its Updated, in one write (editProse) — the body
// first, then the shard. It is the in-band way to record progress /
// stop-points / next steps across sessions, and an epic's progress record is
// not a different kind of writing, which is why `furrow note` takes either
// and there is no `epic note` verb. Where nothing undoes a write that stops
// between the two (an unguarded store), the order is the safe one: the note
// is saved without Updated advancing — it costs a timestamp, never content —
// and a re-run appends the note a second time.
//
// It differs from appendBodyOnce (the `apply` annotation helper) on one count,
// deliberately: appendBodyOnce dedupes an identical line, and only a line that lands
// stamps Updated, because a re-run of `apply` for the same PR event must be a
// true no-op. A note is the opposite — a progress note repeating an earlier one
// is still a distinct event, so it always appends — and it MUST move Updated,
// because the body is the task's content. Hand-editing the file (via EditPath)
// does not touch the shard, which lets Updated go stale and makes lint's
// reconcile-gap (a dep's Closed time vs. Updated) misfire on a task whose
// progress was recorded only in prose; a note keeps Updated honest, so that
// check stays trustworthy.
//
// An empty/whitespace-only note is a validation error (exit 2), refused
// before the ref is looked up. A ref that names no task is NotFound (exit 1);
// one that reads as an epic and names none is refused as every other epic
// reference is (ResolveEpic: exit 2 with candidates).
func (r *Route) AddNote(text string) (BodyWrite, error) {
	return r.noteProse(text, noteLast)
}

// notePlace composes a body with the note text in it: where a note lands is
// all that tells AddNote, PrependNote, AddNoteToSection and AddNoteBeside
// apart. id is the subject of a refusal, and sec the section the note went to,
// when the place names one.
type notePlace func(id, body, text string) (next string, sec core.Section, err error)

func noteLast(id, body, text string) (string, core.Section, error) {
	next, err := core.AppendNote(id, body, text)
	return next, core.Section{}, err
}

// noteFirst refuses a note that would take what follows it in the body into
// a fence or a comment it leaves open (core.RefuseLeftOpen).
func noteFirst(id, body, text string) (string, core.Section, error) {
	next, follows := prependedBody(body, text)
	if follows {
		if err := core.RefuseLeftOpen(id, text); err != nil {
			return "", core.Section{}, err
		}
	}
	return next, core.Section{}, nil
}

func noteIn(section string) notePlace {
	return func(id, body, text string) (string, core.Section, error) {
		return core.AppendToSection(id, body, section, text)
	}
}

// noteProse is the one note write: normalizeNote's refusal, then text placed
// in the stored body by place, in one write (editProse).
func (r *Route) noteProse(text string, place notePlace) (BodyWrite, error) {
	text, err := normalizeNote(r.ref, text)
	if err != nil {
		return BodyWrite{}, err
	}
	var repeated []string
	noted := ""
	w, err := r.editProse(nil, func(id, _, body string) (string, core.Section, error) {
		next, sec, err := place(id, body, text)
		if err == nil {
			noted, repeated = id, core.RepeatedHeadings(body, next)
		}
		return next, sec, err
	})
	if err == nil && w.Wrote {
		r.a.noteRepeated(nil, noted, repeated)
	}
	return w, err
}

// noteRepeated says which headings a note left the body of id holding more
// than once (core.RepeatedHeadings): the note is not refused, as a write that
// names a section is, because furrow's own record adds a section of the same
// heading again and again — but `--section` can no longer name it. idx is the
// index whose save writes the note (noteWrite), nil for a note written.
func (a *App) noteRepeated(idx *core.Index, id string, headings []string) {
	for _, h := range headings {
		msg := fmt.Sprintf("%s has the heading %q more than once now: a --section that names it is section-ambiguous until one of them reads otherwise", id, h)
		if idx == nil {
			a.note("%s", msg)
		} else {
			a.noteWrite(idx, "%s", msg)
		}
	}
}

// bodyEdit composes the body a write leaves from the one it finds, and names
// the section it wrote to (the zero Section when the write names none). id is
// the subject of a refusal, title the entity's title.
type bodyEdit func(id, title, body string) (next string, sec core.Section, err error)

// editProse is the one write of a body, a task's or an epic's, behind every
// note and every replacement. It starts from what the route's ref was read on
// (board, epicsRead), and edit composes the body from the stored one inside
// the mutation, so a ref that names nothing is refused before a body is read.
// A body edit leaves as it stands is not a write (Wrote is false, and nothing
// is stamped or journaled). One that is written stamps Updated,
// unconditionally: the shard comparison cannot see a body.
//
// expectUpdated is SetBody's guard, nil for a write that loses nothing another
// writer made (a note). It is compared with the `updated` of the entity the
// body belongs to, before a refusal of edit's own and not at all when there
// is nothing to write, so a replacement that landed can be sent again with
// the arguments it had.
//
// The body and the shard that stamps it are one write (mutateProse, whole):
// a note is not idempotent, so a stop between the two left it for the re-run
// to write a second time.
func (r *Route) editProse(expectUpdated *time.Time, edit bodyEdit) (w BodyWrite, err error) {
	a := r.a
	// compose is the body to write for the entity id, or write=false.
	compose := func(id, title string, updated time.Time) (body string, write bool, err error) {
		cur, err := a.Store.LoadBody(id)
		if err != nil {
			return "", false, err
		}
		next, sec, err := edit(id, title, cur)
		w.Section = sec
		if err == nil && next == cur {
			return "", false, nil
		}
		if stale := staleRead(id, updated, expectUpdated); stale != nil {
			return "", false, stale
		}
		return next, err == nil, err
	}
	if r.Epic {
		epics, err := r.epicsRead()
		if err != nil {
			return BodyWrite{}, err
		}
		e, err := a.epicToWrite(r.ref, taskUse{}, epics)
		if err != nil {
			return BodyWrite{}, err
		}
		err = a.whole(func() (err error) {
			w.EpicBefore, w.Epic, err = a.mutateEpic(e, false, func(e *core.Epic) error {
				body, write, err := compose(e.ID, e.Title, e.Updated)
				if err != nil || !write {
					return err
				}
				if err := a.saveBody(e.ID, body); err != nil {
					return err
				}
				w.Wrote = true
				e.Updated = a.Clock.Now()
				return nil
			}, nil)
			return err
		})
		if err != nil {
			return BodyWrite{}, err
		}
		return w, nil
	}
	idx, err := r.board()
	if err != nil {
		return BodyWrite{}, err
	}
	id := idx.ResolveID(r.ref)
	w.Task, w.Wrote, err = a.mutateProse(idx, id, func(t *core.Task) (string, bool, error) {
		return compose(id, t.Title, t.Updated)
	})
	if err != nil {
		return BodyWrite{}, err
	}
	return w, nil
}

// mutateProse is mutateIn for the edit that writes the task's BODY. compose
// returns the body to write, or write=false when there is none to write (a
// replacement equal to the stored body, a line the body already holds); it
// runs inside the mutation, so an id that names no task is refused before its
// body is read. A body that is written stamps Updated, unconditionally: the
// shard cannot see a body. wrote reports whether one was.
//
// The body and the shard land as one write (saveProseAndIndex). In two, a
// stop between them left the note in the body for the re-run to write a
// second time, and a replacement or an `apply` line in place with a stamp the
// re-run, finding nothing to write, never made (t-h8wm).
func (a *App) mutateProse(idx *core.Index, id string, compose func(*core.Task) (body string, write bool, err error)) (task *core.Task, wrote bool, err error) {
	var prose map[string]string
	task, err = a.mutateIn(idx, id, a.Clock.Now(), func(t *core.Task) error {
		body, write, err := compose(t)
		if err != nil || !write {
			return err
		}
		prose = map[string]string{id: body}
		t.Updated = a.Clock.Now()
		return nil
	}, func(*core.Index) (map[string]string, error) { return prose, nil })
	return task, err == nil && prose != nil, err
}

// PrependNote is AddNote with the paragraph placed FIRST: right after the
// body's H1 heading (the `# <title>` line add seeds and `set --title` maintains; a
// occurrence's `previous: [[id]]` back-link stays above it), or at the very top
// of a body that has no heading. Everything else is AddNote's contract — the
// body and the shard that stamps Updated are one write, the note is never
// deduped, an empty note is exit 2 — so `furrow note --prepend` differs from `furrow note`
// in placement alone. It exists because "the latest decision goes at the top"
// is a real habit on long-lived tasks (a reader should not have to reach the
// end of a long record to find the current plan), and the only way to do it
// before was a whole-body replacement through `edit --body` with the heading
// peeled off and re-attached by hand (t-91ks).
func (r *Route) PrependNote(text string) (BodyWrite, error) {
	return r.noteProse(text, noteFirst)
}

// AddNoteToSection is AddNote with the paragraph placed at the END of one
// section of the body: the section `section` names as core.FindSection reads
// it, which the write reports so the caller can say which heading a prefix
// reached. Nothing outside that section changes (core.AppendToSection). A
// heading the body does not have, or has several of, is refused with nothing
// written and no stamp: a note never makes the section it names.
func (r *Route) AddNoteToSection(section, text string) (BodyWrite, error) {
	return r.noteProse(text, noteIn(section))
}

// AddNoteBeside is AddNote with the paragraph placed right before the one line
// of the body that line names, or right after it (core.InsertBeside, which says
// how a line is named and which places are refused). The write reports the line
// as the body has it, so the caller can say which one a part of it reached.
func (r *Route) AddNoteBeside(line string, after bool, text string) (BodyWrite, error) {
	reached := ""
	w, err := r.noteProse(text, func(id, body, text string) (next string, _ core.Section, err error) {
		next, reached, err = core.InsertBeside(id, body, line, after, text)
		return next, core.Section{}, err
	})
	if err == nil {
		w.Line = reached
	}
	return w, err
}

// normalizeNote trims a note's trailing newlines and rejects an
// empty/whitespace note as bad usage (never a silent no-op append). Shared by
// AddNote and the done --note paths so the two can never diverge on what
// counts as a note.
func normalizeNote(id, text string) (string, error) {
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return "", core.Validationf(id, "note text is empty")
	}
	return text, nil
}

// SetBody replaces the ENTIRE body of the task or the epic the route names AND
// stamps its Updated, in one call — the non-interactive replacement path
// (`furrow edit <id> --body`). AddNote covers the append case; this is the
// substitute for hand-editing the file EditPath hands out, which leaves
// `updated` stale and makes the staleness signals (revisit/lint
// reconcile-gap) blind to real progress. It is one write, in AddNote's order:
// body first, shard second.
//
// Wrote is false when the normalized text equals the stored body byte for
// byte: then nothing is written, journaled or stamped (t-3zyn) — a front-end
// that writes back an unchanged $EDITOR buffer must not reset the staleness
// clock. The comparison is on stored bytes, not on both sides normalized: a
// hand-edited body that differs only in trailing newlines is rewritten,
// because that rewrite is a real diff.
//
// An empty/whitespace-only body is a validation error (exit 2), refused
// before the ref is looked up, as a note's is — a caller piping an unset
// variable or a closed stream means a bug, and a body is never cleared by
// accident.
//
// expectUpdated, when non-nil, is the `updated` stamp of the read the
// replacement was written from (`edit --expect-updated`): a task or an epic
// stamped otherwise is refused with stale-read and nothing written (see
// staleRead), unless there is nothing to write.
func (r *Route) SetBody(text string, expectUpdated *time.Time) (BodyWrite, error) {
	text, err := normalizeBody(r.ref, text)
	if err != nil {
		return BodyWrite{}, err
	}
	return r.editProse(expectUpdated, wholeBody(text))
}

// wholeBody is the edit that leaves text, whatever the body was.
func wholeBody(text string) bodyEdit {
	return func(_, _, _ string) (string, core.Section, error) { return text, core.Section{}, nil }
}

// sectionBody is the edit that replaces one section (core.ReplaceSection).
func sectionBody(section, text string) bodyEdit {
	return func(id, _, body string) (string, core.Section, error) {
		return core.ReplaceSection(id, body, section, text)
	}
}

// SetSection is SetBody for ONE section of the body (`furrow edit --section`):
// text replaces the section `section` names, and nothing outside it changes
// (core.ReplaceSection, which also says when text carries the heading). The
// section is reported as it stands after the write, so the caller can say
// which heading a prefix reached and what a reworded one reads now.
//
// Wrote and expectUpdated are SetBody's: a section that already reads so is
// left alone with the clock, and an entity written since the read is refused.
// A heading the body does not have, or has several of, is refused with
// nothing written — a section is never made by naming it.
func (r *Route) SetSection(section, text string, expectUpdated *time.Time) (BodyWrite, error) {
	return r.editProse(expectUpdated, sectionBody(section, text))
}

// ReplaceInBody makes every one of reps in the body, or none
// (`furrow edit --replace`; core.ReplaceText says what is refused): the body is
// read, changed and written inside one mutation, so a note another writer made
// since the caller's read stays.
//
// The title line is the title's second home. A task's is changed only by
// `furrow set --title`, along with the shard. An epic's is held only while it
// reads the title, when `furrow epic set --title` changes both: a heading of
// the epic's own words is changed in the body and nowhere else
// (renameHeading).
//
// Wrote and expectUpdated are SetBody's.
func (r *Route) ReplaceInBody(reps []core.Replacement, expectUpdated *time.Time) (BodyWrite, error) {
	return r.editProse(expectUpdated, func(id, title, body string) (string, core.Section, error) {
		rename := "furrow set " + id + " --title"
		if r.Epic {
			rename = ""
			if _, ln := core.TitleLine(body); ln == "# "+title {
				rename = "furrow epic set " + id + " --title"
			}
		}
		next, err := core.ReplaceText(id, body, rename, reps)
		return next, core.Section{}, err
	})
}

// staleRead is the one refusal behind `edit --expect-updated`: the caller
// replaces a WHOLE body with text it built from a read, so whatever anyone
// wrote into that body after the read is not in the replacement and would be
// gone. expect is the `updated` stamp that read carried; a task or epic whose
// stamp is another instant has been written since, and the replacement is
// refused with nothing written — the body and the shard stay as the other
// writer left them. nil expect is no guard.
//
// Only a replacement can lose another writer's change this way, which is why
// only it takes the stamp: an append (note), a field edit (set) or a lane move
// made from an old read leaves the other write in place.
//
// Instants are compared (time.Equal), so a +09:00 spelling of the stored UTC
// stamp is the same read, and ANY other instant is refused — one ahead of the
// stored stamp too (another entity's, or a board that was rolled back), which
// is why the message says what the stamp is and not that someone wrote. The
// guard sees what moves the stamp and nothing else: `updated` has one-second
// resolution, so a write in the second of the stamp the caller read is not
// seen, and neither is a body changed with no stamp — a hand edit of
// bodies/<id>.md, or the [[id]] links `rm --force` rewrites in it.
//
// expected is printed with its fraction when it has one (RFC3339Nano drops a
// zero fraction), so a stamp no read emitted is not echoed as the stored one.
func staleRead(id string, actual time.Time, expect *time.Time) error {
	if expect == nil || actual.Equal(*expect) {
		return nil
	}
	act, exp := actual.UTC().Format(time.RFC3339), expect.UTC().Format(time.RFC3339Nano)
	return &core.Error{
		Code:    core.CodeValidation,
		Kind:    core.KindStaleRead,
		Subject: id,
		Msg: fmt.Sprintf("%s is at updated %s, not the %s you read: nothing was written. "+
			"Read it again with `furrow show %s --json`, redo the edit on that body, and pass its `updated`", id, act, exp, id),
		Details: map[string]any{"expected": exp, "actual": act},
	}
}

// normalizeBody normalizes a REPLACEMENT body: trailing newlines collapse to
// exactly one (the marshaller's trailing-newline discipline, applied to
// prose), and an empty/whitespace-only body is bad usage — replacing is never
// clearing.
func normalizeBody(id, text string) (string, error) {
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return "", core.Validationf(id, "replacement body is empty; a body is never cleared this way (append progress with `furrow note` instead)")
	}
	return text + "\n", nil
}

// appendBody appends text to a task's body as a new paragraph, separated from
// existing content by exactly one blank line, whatever the body's current
// trailing whitespace.
func (a *App) appendBody(id, text string) error {
	next, err := a.appendedBody(id, text)
	if err != nil {
		return err
	}
	return a.saveBody(id, next)
}

// appendedBody composes what appendBody would write — the body with text as a
// new paragraph — without writing it, so a batch can compose every body first
// and land them all in one SaveBodies.
func (a *App) appendedBody(id, text string) (string, error) {
	body, err := a.Store.LoadBody(id)
	if err != nil {
		return "", err
	}
	return core.AppendParagraph(body, text), nil
}

// prependedBody composes body with text as its first paragraph: after the
// title line when it has one (core.TitleLine), else at the very top. The
// paragraph is separated from the heading and from what follows by exactly one
// blank line each, whatever blank lines the body had there; the rest of the
// body is otherwise preserved byte-for-byte. follows says whether any of the
// body comes after text.
func prependedBody(body, text string) (next string, follows bool) {
	eol := core.BodyEOL(body)
	var b strings.Builder
	rest := body
	if heading, _ := core.TitleLine(body); heading >= 0 {
		lines := strings.Split(body, "\n")
		b.WriteString(strings.TrimSuffix(strings.Join(lines[:heading+1], "\n"), "\r"))
		b.WriteString(eol + eol)
		rest = strings.Join(lines[heading+1:], "\n")
	}
	b.WriteString(strings.TrimRight(text, "\r\n"))
	b.WriteString(eol)
	if rest = strings.TrimLeft(rest, "\r\n"); strings.TrimSpace(rest) != "" {
		follows = true
		b.WriteString(eol)
		b.WriteString(rest)
		if !strings.HasSuffix(rest, "\n") {
			b.WriteString(eol)
		}
	}
	return b.String(), follows
}

// bodyState is one body file as git sees it: whether it exists, and its
// content.
type bodyState struct {
	exists  bool
	content string
}

// noteBodyBefore keeps the body of id as it stood before THIS process's first
// write to it. Every body write goes through it (saveBody, saveBodies,
// deleteBody), so settleBodyTouched can tell a body this process changed from
// one it wrote and then put back.
func (a *App) noteBodyBefore(id string) {
	if _, seen := a.bodyBefore[id]; seen {
		return
	}
	if a.bodyBefore == nil {
		a.bodyBefore = map[string]bodyState{}
	}
	st := bodyState{exists: a.Store.BodyExists(id)}
	if st.exists {
		// An unreadable body compares unequal to whatever is written next,
		// which is the safe side: the write counts as a change.
		st.content, _ = a.Store.LoadBody(id)
	}
	a.bodyBefore[id] = st
}

// settleBodyTouched records the body of id as touched when now differs from
// what this process found, and as untouched when a write left it as that: a
// body marked although the command changed nothing in it was committed or
// journaled with whatever an operator had written into it by hand — prose
// that was not the command's own (t-xcty). A write that is put back whole
// takes its marks with it (App.whole). bodiesTouched is the set
// AutoCommitFlush passes as SyncOpts.Bodies so autocommit commits the
// command's OWN body edits even when the file is already tracked.
func (a *App) settleBodyTouched(id string, now bodyState) {
	if before, seen := a.bodyBefore[id]; seen && before == now {
		delete(a.bodiesTouched, id)
		return
	}
	if a.bodiesTouched == nil {
		a.bodiesTouched = map[string]bool{}
	}
	a.bodiesTouched[id] = true
}

// TouchedBodies reports whether this process changed a body and nothing has
// committed it yet. The CLI's failure path asks it: a command can fail AFTER
// a body write landed (an `apply` with one bad directive beside a good one,
// an I/O error between two saves), and that body is owed the commit or the
// journal entry a successful command's gets.
func (a *App) TouchedBodies() bool { return len(a.bodiesTouched) > 0 }

// saveBody persists a task's or an epic's body through the store AND records
// the id as touched. It is the app-layer funnel for every HOT-store body write;
// the archive substore's bodies land as machine-written archive/ paths (outside
// bodies/) and so need no tracking.
func (a *App) saveBody(id, body string) error {
	a.noteBodyBefore(id)
	if err := a.Store.SaveBody(id, body); err != nil {
		return err
	}
	a.settleBodyTouched(id, bodyState{exists: true, content: body})
	return nil
}

// saveBodies is saveBody over a batch, through the store's one-step write: a
// failure leaves every body as it was (see core.Store.SaveBodies), which is
// what lets a batch close carry a note without breaking all-or-nothing.
func (a *App) saveBodies(bodies map[string]string) error {
	for id := range bodies {
		a.noteBodyBefore(id)
	}
	if err := a.Store.SaveBodies(bodies); err != nil {
		return err
	}
	for id, body := range bodies {
		a.settleBodyTouched(id, bodyState{exists: true, content: body})
	}
	return nil
}

// deleteBody removes a task's or an epic's body through the store AND records
// the id as touched, so an archive's hot-side body deletion rides in the SAME
// autocommit as the archive/ copy it was moved to — rather than being
// classified as a tracked-dirty pending body and left out of the commit.
func (a *App) deleteBody(id string) error {
	a.noteBodyBefore(id)
	if err := a.Store.DeleteBody(id); err != nil {
		return err
	}
	a.settleBodyTouched(id, bodyState{})
	return nil
}
