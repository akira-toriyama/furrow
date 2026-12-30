// How this checkout takes upstream's value of the fields a stop disputes, said
// as the commands to type. Each command is tried first, on a copy of the board
// that keeps nothing, so a printed one goes through and leaves no dispute
// behind. "Set it with a furrow command" sent the reader to one that refuses:
// an epic, a dep, a successor or a lane only upstream has cannot be named here
// until the pull brings it, and the pull is what the dispute stops (t-zdqh).
// For such a shard the way on is upstream's whole file.

package app

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// taking is the way this checkout gets upstream's value of every field it was
// asked for (syncRun.takeUpstream).
type taking struct {
	// commands are the furrow commands, in the order they were tried: a later
	// one may need what an earlier one wrote. archived are the tasks among
	// them that are in the archive, and so are taken out for the write.
	commands []string
	archived []string
	// undone is what the commands take back besides, "<fields> of <id>" each.
	undone []string
	// whole are the shards to take as upstream has them.
	whole []wholeShard
	// mine and own are what this checkout minted since the two sides diverged
	// (mintedSince, ownMints), read once for the stop (mints).
	mine, own map[string][]string
}

// wholeShard is one shard to take whole.
type wholeShard struct {
	ID, Path string
	// Fields are the disputed ones no furrow command here gives upstream's
	// value.
	Fields []string
	// Reverts are the other fields this checkout changed, which go back to
	// upstream's with the file; not known when Read is false.
	Reverts []string
	Read    bool
}

// dispute is one shard with fields both sides set: as they last agreed on it
// (base; nil for none), as upstream has it and as this checkout has it. added
// says that the commit the two share holds no file at the shard's path
// (core.MergeAddedShard).
type dispute struct {
	id, path             string
	kind                 core.ShardKind
	archived, added      bool
	base, upstream, mine []byte
	fields               []string
}

// takeUpstream says how to take upstream's value of fields, shard path -> the
// disputed keys. It reads the working tree as the last command left it, so it
// is called with no rebase in progress.
func (s *syncRun) takeUpstream(fields map[string][]string) taking {
	var t taking
	fork, local := s.sides()
	try := newTrial(s.a)
	for _, path := range slices.Sorted(maps.Keys(fields)) {
		rel, _ := underSpec(s.spec, path)
		d := dispute{id: ownerOf(s.spec, path), path: path, archived: strings.HasPrefix(rel, "archive/"), fields: fields[path],
			upstream: s.r.FileAt(s.ctx, s.upstream, path), mine: s.r.FileAt(s.ctx, local, path)}
		d.kind, _ = shardKindOf(s.spec, path)
		baseRead := fork != ""
		if d.base = s.r.FileAt(s.ctx, fork, path); len(d.base) == 0 {
			var err error
			d.added = true
			d.base, err = ancestorShard(s.ctx, s.r, fork, s.spec, path)
			baseRead = baseRead && err == nil
		}
		if s.forksOnTake(&t, fork, local, d) {
			t.whole = append(t.whole, wholeShard{ID: d.id, Path: path, Fields: d.fields})
			continue
		}
		if cmds, data, ok := try.take(d, d.fields); ok {
			t.commands = append(t.commands, cmds...)
			if keys := d.undone(data, baseRead); len(keys) > 0 {
				t.undone = append(t.undone, strings.Join(keys, ", ")+" of "+d.id)
			}
			if d.archived {
				t.archived = append(t.archived, d.id)
			}
			continue
		}
		w := wholeShard{ID: d.id, Path: path}
		for _, f := range d.fields {
			if !try.can(d, f) {
				w.Fields = append(w.Fields, f)
			}
		}
		if len(w.Fields) == 0 {
			// Each goes in alone, and not all of them together.
			w.Fields = d.fields
		}
		if baseRead {
			w.Reverts, w.Read = d.reverts()
		}
		t.whole = append(t.whole, w)
	}
	return t
}

// forksOnTake reports whether upstream's values of d, set here by command,
// would leave two open tasks carrying one series: this checkout closed the
// task, minting the next occurrence, and upstream holds it open with a rule it
// set since the two diverged. The close cleared the rule here, so the merge
// takes upstream's, and the occurrence carries the one it was minted with
// (lint's repeat-fork). A rule the two sides shared stays cleared, with the
// occurrence its only carrier. Such a shard goes whole, for takeMinted, whose
// steps remove the occurrence: the commands went through, and the sync after
// them published the fork with exit 0 (t-rxzd).
func (s *syncRun) forksOnTake(t *taking, fork, local string, d dispute) bool {
	if fork == "" || d.path != specJoin(s.spec, core.TaskPath(d.id)) {
		return false
	}
	theirs, err := core.UnmarshalTask(d.upstream)
	if err != nil || theirs.Repeat == "" || theirs.Closed != nil {
		return false
	}
	if shared, err := core.UnmarshalTask(d.base); err == nil && shared.Repeat == theirs.Repeat {
		return false
	}
	_, own := s.mints(t, fork, local)
	return len(own[d.id]) > 0
}

// mints reads what this checkout minted since fork, once for t: every
// occurrence (mine), and those upstream does not hold (own).
func (s *syncRun) mints(t *taking, fork, local string) (mine, own map[string][]string) {
	if t.mine == nil {
		t.mine = mintedSince(s.ctx, s.r, s.spec, fork, local)
		t.own = ownMints(s.ctx, s.r, s.spec, s.upstream, t.mine)
	}
	return t.mine, t.own
}

// sides are the two commits a field-wise read starts from: the one this
// checkout and upstream last shared ("" for none), and what this checkout has.
func (s *syncRun) sides() (fork, local string) {
	return s.r.MergeBase(s.ctx, "HEAD", s.upstream), localSide(s.ctx, s.r, s.spec, s.pullOnly)
}

// reverts are the keys this checkout changed since base and holds at a value
// other than upstream's, but for the disputed ones and notSettable.
func (d dispute) reverts() (keys []string, read bool) {
	if len(d.base) == 0 {
		return nil, false
	}
	changed, cerr := core.ChangedShardFields(d.base, d.mine)
	differs, derr := core.ChangedShardFields(d.upstream, d.mine)
	if cerr != nil || derr != nil {
		return nil, false
	}
	return slices.DeleteFunc(changed, func(k string) bool {
		return !slices.Contains(differs, k) || slices.Contains(d.fields, k) ||
			notSettable[k]
	}), true
}

// notSettable are the keys no one sets: the clocks, and the instant a repeat
// rule counts from.
var notSettable = map[string]bool{"updated": true, "activated": true, "closed": true, "repeat_anchor": true}

// undone are the fields, other than the disputed ones, that this checkout
// changed and the commands leaving data moved off its value: one that a later
// commit of this checkout disputes, which the rebase had not come to when it
// stopped, or one that goes with a disputed one, as `follows` does with the
// task's last date.
func (d dispute) undone(data []byte, baseRead bool) []string {
	moved, err := core.ChangedShardFields(d.mine, data)
	if err != nil {
		return nil
	}
	mine, read := d.reverts()
	return slices.DeleteFunc(moved, func(k string) bool {
		if baseRead && read {
			// `closed` is taken with a lane, and says so.
			return !slices.Contains(mine, k) || k == "lane" && slices.Contains(d.fields, "closed")
		}
		return slices.Contains(d.fields, k) || notSettable[k]
	})
}

// takeMinted moves out of t.whole the tasks this checkout closed, minting the
// next occurrence, that upstream holds open with their rule. Upstream's shard
// alone would leave the rule on both, so the occurrence goes with it: they are
// closes to settle on upstream's side (closeRemedy). read is readDisputes'.
func (s *syncRun) takeMinted(t *taking) (ds []closeDispute, read bool) {
	fork, local := s.sides()
	if len(t.whole) == 0 || fork == "" {
		return nil, true
	}
	mine, own := s.mints(t, fork, local)
	t.whole = slices.DeleteFunc(t.whole, func(w wholeShard) bool {
		if len(own[w.ID]) == 0 || w.Path != specJoin(s.spec, core.TaskPath(w.ID)) {
			return false
		}
		theirs, err := core.UnmarshalTask(s.r.FileAt(s.ctx, s.upstream, w.Path))
		if err != nil || theirs.Repeat == "" || theirs.Closed != nil {
			return false
		}
		ds = append(ds, closeDispute{ID: w.ID, Path: w.Path, Take: true})
		return true
	})
	if len(ds) == 0 {
		return nil, true
	}
	read, _ = readDisputes(s.ctx, s.r, s.spec, fork, local, s.upstream, mine, mintedSince(s.ctx, s.r, s.spec, fork, s.upstream), ds)
	if read {
		// Upstream minted nothing: the task itself carries its series there.
		for i := range ds {
			ds[i].Carriers = []string{ds[i].ID}
		}
	}
	return ds, read
}

// steps words t, a sentence for the commands and one for the whole shards, each
// ending in a space. A backtick opens a command that runs as it stands, and
// nothing else (closeRemedy's rule).
func (t taking) steps(top string) string {
	var b strings.Builder
	if len(t.commands) > 0 {
		spans := make([]string, len(t.commands))
		for i, c := range t.commands {
			spans[i] = codeSpan(c)
		}
		fmt.Fprintf(&b, "To take upstream's value, set it with a furrow command on this checkout: %s. ", strings.Join(spans, ", "))
		if n := len(t.archived); n > 0 {
			is := "is"
			if n > 1 {
				is = "are"
			}
			fmt.Fprintf(&b, "(%s %s in the archive, where no furrow command sets a field, so the commands bring %s back for the "+
				"write.) ", strings.Join(t.archived, ", "), is, itOrThem(n))
		}
		if len(t.undone) > 0 {
			fmt.Fprintf(&b, "This also undoes what this checkout changed in %s: after the sync, set again what should stay. ",
				strings.Join(t.undone, "; "))
		}
	}
	if len(t.whole) == 0 {
		return b.String()
	}
	var cannot, paths, reverts, unread []string
	for _, w := range t.whole {
		cannot = append(cannot, "upstream's "+strings.Join(w.Fields, ", ")+" on "+w.ID)
		paths = append(paths, w.Path)
		switch {
		case !w.Read:
			unread = append(unread, w.ID)
		case len(w.Reverts) > 0:
			reverts = append(reverts, strings.Join(w.Reverts, ", ")+" of "+w.ID)
		}
	}
	shard := "shard"
	if len(paths) > 1 {
		shard = "shards"
	}
	fmt.Fprintf(&b, "No furrow command here can write %s, so take upstream's whole %s with `git -C %s checkout @{u} -- %s`",
		strings.Join(cannot, ", or "), shard, core.ShellQuote(top), shellWords(paths))
	if len(unread) > 0 {
		reverts = append(reverts, "any other field this checkout changed on "+strings.Join(unread, ", "))
	}
	if len(reverts) > 0 {
		fmt.Fprintf(&b, ": what this checkout also changed there (%s) goes back to upstream's value with it, and has to be set "+
			"again after the sync", strings.Join(reverts, "; "))
	}
	b.WriteString(". ")
	return b.String()
}

// codeSpan is a command between backticks, as Markdown fences one: with more of
// them than any run inside, since a title may well hold some.
func codeSpan(cmd string) string {
	run, longest := 0, 0
	for _, r := range cmd {
		if run++; r != '`' {
			run = 0
		}
		longest = max(longest, run)
	}
	fence := strings.Repeat("`", longest+1)
	return fence + cmd + fence
}

// again is the sync that stopped, as the command to type: every message that
// says to run it again names it by this, those of gitrepo too (Repo.Again).
func (s *syncRun) again() string { return syncAgain(s.pullOnly) }

// syncAgain is syncRun.again for a sync of either mode: the plain one would
// publish what the operator who passed --pull-only kept back.
func syncAgain(pullOnly bool) string {
	if pullOnly {
		return "`furrow sync --pull-only`"
	}
	return "`furrow sync`"
}

// trial is a copy of the board that the commands of a remedy are tried on, one
// after the other: what each wrote is there for the next, and nothing of it
// reaches the disk.
type trial struct {
	app *App
	st  *trialStore
}

// trialStore is a preview's store that takes the writes of epics too.
type trialStore struct {
	*previewStore
	epics map[string][]byte // the shards written, by id
}

func (s *trialStore) SaveEpic(e *core.Epic) error {
	if err := s.writable(); err != nil {
		return err
	}
	data, err := core.MarshalEpic(e)
	if err != nil {
		return err
	}
	s.epics[e.ID] = data
	return nil
}

func (s *trialStore) LoadEpics() ([]core.Epic, error) {
	epics, err := s.previewStore.LoadEpics()
	if err != nil {
		return nil, err
	}
	for i := range epics {
		if data, ok := s.epics[epics[i].ID]; ok {
			e, err := core.UnmarshalEpic(data)
			if err != nil {
				return nil, err
			}
			epics[i] = *e
		}
	}
	return epics, nil
}

func (s *trialStore) LoadEpic(id string) (*core.Epic, bool, error) {
	if data, ok := s.epics[id]; ok {
		e, err := core.UnmarshalEpic(data)
		return e, err == nil, err
	}
	return s.previewStore.LoadEpic(id)
}

func newTrial(a *App) *trial {
	st := &trialStore{previewStore: newPreviewStore(a.Store, nil), epics: map[string][]byte{}}
	f := a.forkOnto(st.previewStore, frozenClock(a.Clock.Now()))
	f.Store = st
	return &trial{app: f, st: st}
}

// mark returns the way back to the board as the trial has it now.
func (tr *trial) mark() (back func()) {
	staged, bodies, epics := tr.st.staged, maps.Clone(tr.st.bodies), maps.Clone(tr.st.epics)
	return func() { tr.st.staged, tr.st.bodies, tr.st.epics = staged, maps.Clone(bodies), maps.Clone(epics) }
}

// take tries the commands that give d's shard upstream's value of fields, and
// returns them, with the shard they leave and their writes kept, when the sync
// after them would find nothing to dispute. A field they move on the way (a
// lane can bring another priority), or that a later commit disputes, is then
// set to upstream's as well, once.
func (tr *trial) take(d dispute, fields []string) (cmds []string, data []byte, ok bool) {
	back := tr.mark()
	want := slices.Clone(fields)
	for range 2 {
		cmds, data, ok := tr.write(d, want)
		if !ok {
			break
		}
		left, err := d.left(data, fields)
		if err != nil {
			break
		}
		if len(left) == 0 {
			return cmds, data, true
		}
		back()
		want = slices.Compact(slices.Sorted(slices.Values(append(want, left...))))
	}
	back()
	return nil, nil, false
}

// can says whether a command gives d's shard upstream's value of field alone.
func (tr *trial) can(d dispute, field string) bool {
	back := tr.mark()
	defer back()
	_, data, ok := tr.write(d, []string{field})
	if !ok {
		return false
	}
	differs, err := core.ChangedShardFields(d.upstream, data)
	return err == nil && !slices.Contains(differs, field)
}

// left are the keys still in the way of the next sync with data in this
// checkout: the ones of fields not at upstream's value, which is what settles
// them (core.SettleFromTip), and the ones the merge would then dispute.
func (d dispute) left(data []byte, fields []string) ([]string, error) {
	differs, err := core.ChangedShardFields(d.upstream, data)
	if err != nil {
		return nil, err
	}
	merge := core.MergeShard
	if d.added {
		merge = core.MergeAddedShard
	}
	_, left, err := merge(d.kind, d.base, d.upstream, data)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if slices.Contains(differs, f) {
			left = append(left, f)
		}
	}
	return left, nil
}

// write runs the commands for fields on the trial's board, and returns them
// with the shard they leave. Not ok: a field no command writes, a command that
// refuses, or one that takes more than the line the message has for it.
func (tr *trial) write(d dispute, fields []string) (cmds []string, data []byte, ok bool) {
	if d.kind == core.ShardEpic {
		cmds, data, ok = tr.writeEpic(d, fields)
	} else {
		cmds, data, ok = tr.writeTask(d, fields)
	}
	return cmds, data, ok && !slices.ContainsFunc(cmds, func(c string) bool { return strings.ContainsAny(c, "\r\n") })
}

func (tr *trial) writeTask(d dispute, fields []string) (cmds []string, data []byte, ok bool) {
	theirs, err := core.UnmarshalTask(d.upstream)
	if err != nil {
		return nil, nil, false
	}
	idx, err := tr.st.Load()
	if err != nil {
		return nil, nil, false
	}
	if d.archived {
		// As `furrow unarchive` leaves it. A lane would have to be left for it
		// again: `furrow archive` takes a done task only.
		mine, err := core.UnmarshalTask(d.mine)
		if err != nil || idx.Has(d.id) || slices.Contains(fields, "lane") || slices.Contains(fields, "closed") {
			return nil, nil, false
		}
		idx.Tasks = append(idx.Tasks, *mine)
		if err := tr.st.Save(idx); err != nil {
			return nil, nil, false
		}
	}
	mine, at := idx.Find(d.id)
	if at < 0 {
		return nil, nil, false
	}
	var o SetOpts
	var w flagWords
	var checklist bool
	for _, f := range fields {
		switch f {
		case "title":
			o.Title = w.text("--title", theirs.Title)
		case "lane", "closed":
			if o.Lane == nil {
				o.Lane = w.text("--lane", theirs.Lane)
			}
		case "priority":
			o.Priority = &theirs.Priority
			w.add("--priority", strconv.Itoa(theirs.Priority))
		case "value":
			o.Value, o.ClearValue = w.estimate("value", theirs.Value)
		case "effort":
			o.Effort, o.ClearEffort = w.estimate("effort", theirs.Effort)
		case "labels":
			o.AddLabels, o.RmLabels = w.members("label", mine.Labels, theirs.Labels)
		case "repos":
			o.AddRepos, o.RmRepos = w.members("repo", mine.Repos, theirs.Repos)
		case "deps":
			o.AddDeps, o.RmDeps = w.members("dep", mine.Deps, theirs.Deps)
		case "refs":
			o.AddRefs, o.RmRefs = w.lines("ref", mine.Refs, theirs.Refs)
		case "epic":
			o.Epic, o.ClearEpic = w.orClear("epic", theirs.Epic)
		case "due":
			o.Due, o.ClearDue = w.orClear("due", dateFlag(theirs.Due))
		case "start":
			o.Start, o.ClearStart = w.orClear("start", dateFlag(theirs.Start))
		case "repeat":
			o.Repeat, o.ClearRepeat = w.orClear("repeat", theirs.Repeat)
		case "repeat_anchor": // --repeat writes it
		case "follows":
			o.Follows, o.ClearFollows = w.orClear("follows", theirs.Follows)
		case "assignee_repo":
			o.AssigneeRepo, o.ClearAssigneeRepo = w.orClear("assignee-repo", theirs.AssigneeRepo)
		case "checklist":
			checklist = true
		default:
			key, isMeta := strings.CutPrefix(f, "meta.")
			if !isMeta {
				return nil, nil, false
			}
			w.meta(key, theirs.Meta, &o.SetMeta, &o.RmMeta)
		}
	}
	if w.unspeakable {
		return nil, nil, false
	}
	if !o.empty() {
		cmds = append(cmds, "furrow set "+d.id+" "+strings.Join(w.words, " "))
		// A report is a close that mints: not this field's value alone.
		if _, _, minted, err := tr.app.Set(d.id, o); err != nil || minted != nil {
			return nil, nil, false
		}
	}
	if checklist {
		checks, ok := tr.writeChecklist(d.id, mine.Checklist, theirs.Checklist)
		if !ok {
			return nil, nil, false
		}
		cmds = append(cmds, checks...)
	}
	if len(cmds) == 0 {
		return nil, nil, false
	}
	if idx, err = tr.st.Load(); err != nil {
		return nil, nil, false
	}
	after, at := idx.Find(d.id)
	if at < 0 {
		return nil, nil, false
	}
	if data, err = core.MarshalTask(after); err != nil {
		return nil, nil, false
	}
	if d.archived {
		cmds = slices.Concat([]string{"furrow unarchive " + d.id}, cmds, []string{"furrow archive " + d.id + " --yes"})
	}
	return cmds, data, true
}

// maxChecks is how many `furrow check` commands a remedy prints. A checklist
// further from upstream's than that is quicker taken whole.
const maxChecks = 6

// writeChecklist turns the checklist mine into theirs with `furrow check`,
// which edits an item at its index and adds at the end only. The items before
// the first difference stay; so do the ones after the last, unless upstream's
// list is the longer one.
func (tr *trial) writeChecklist(id string, mine, theirs []core.ChecklistItem) (cmds []string, ok bool) {
	from := 0
	for from < len(mine) && from < len(theirs) && mine[from] == theirs[from] {
		from++
	}
	end, theirEnd := len(mine), len(theirs)
	for end >= theirEnd && end > from && theirEnd > from && mine[end-1] == theirs[theirEnd-1] {
		end, theirEnd = end-1, theirEnd-1
	}
	run := func(err error, words ...string) {
		ok = ok && err == nil
		cmds = append(cmds, "furrow check "+id+" "+strings.Join(words, " "))
	}
	ok = true
	tick := func(i int, done bool) {
		_, err := tr.app.Check(id, i, done)
		if done {
			run(err, strconv.Itoa(i))
		} else {
			run(err, strconv.Itoa(i), "--off")
		}
	}
	shared := min(end, theirEnd)
	for i := from; i < shared; i++ {
		if mine[i].Text != theirs[i].Text {
			_, err := tr.app.RewordCheck(id, i, theirs[i].Text)
			run(err, strconv.Itoa(i), flagWord("--reword", theirs[i].Text))
		}
		if mine[i].Done != theirs[i].Done {
			tick(i, theirs[i].Done)
		}
	}
	for i := end - 1; i >= shared; i-- {
		_, err := tr.app.RemoveCheck(id, i)
		run(err, strconv.Itoa(i), "--rm")
	}
	if theirEnd > shared {
		var texts, words []string
		for _, item := range theirs[shared:theirEnd] {
			texts = append(texts, item.Text)
			words = append(words, flagWord("--add", item.Text))
		}
		_, err := tr.app.AddChecks(id, texts)
		run(err, words...)
		for i := shared; i < theirEnd; i++ {
			if theirs[i].Done {
				tick(i, true)
			}
		}
	}
	return cmds, ok && len(cmds) <= maxChecks
}

func (tr *trial) writeEpic(d dispute, fields []string) (cmds []string, data []byte, ok bool) {
	theirs, err := core.UnmarshalEpic(d.upstream)
	if err != nil {
		return nil, nil, false
	}
	mine, there, err := tr.st.LoadEpic(d.id)
	if err != nil || !there {
		return nil, nil, false
	}
	var o EpicSetOpts
	var w flagWords
	move := false
	for _, f := range fields {
		switch f {
		case "title":
			o.Title = w.text("--title", theirs.Title)
		case "goal":
			o.Goal, o.ClearGoal = w.orClear("goal", theirs.Goal)
		case "labels":
			o.AddLabels, o.RmLabels = w.members("label", mine.Labels, theirs.Labels)
		case "deps":
			o.AddDeps, o.RmDeps = w.members("dep", mine.Deps, theirs.Deps)
		case "successor":
			o.Successor, o.ClearSuccessor = w.orClear("successor", theirs.Successor)
		case "anchor":
			o.Anchor, o.ClearAnchor = w.orClear("anchor", theirs.Anchor)
		case "lane", "closed":
			move = true
		default:
			key, isMeta := strings.CutPrefix(f, "meta.")
			if !isMeta {
				return nil, nil, false
			}
			w.meta(key, theirs.Meta, &o.SetMeta, &o.RmMeta)
		}
	}
	if w.unspeakable {
		return nil, nil, false
	}
	if !o.empty() {
		cmds = append(cmds, "furrow epic set "+d.id+" "+strings.Join(w.words, " "))
		// A day that moves the dates of the epic's followers writes more shards
		// than this one.
		if _, _, plan, err := tr.app.EpicSet(d.id, o); err != nil || plan != nil && len(plan.Moves) > 0 {
			return nil, nil, false
		}
	}
	if move {
		cmds = append(cmds, "furrow epic move "+d.id+" "+core.ShellQuote(theirs.Lane))
		if _, err := tr.app.EpicMove([]string{d.id}, theirs.Lane, EpicMoveOpts{}); err != nil {
			return nil, nil, false
		}
	}
	after, there, err := tr.st.LoadEpic(d.id)
	if err != nil || !there {
		return nil, nil, false
	}
	data, err = core.MarshalEpic(after)
	return cmds, data, err == nil && len(cmds) > 0
}

// flagWords collects the flags of one printed command, each value one shell
// word, beside the options the trial runs.
type flagWords struct {
	words []string
	// unspeakable: a value its flag cannot carry.
	unspeakable bool
}

// flagWord is a flag and its value. A value that opens with "-" goes in one
// word with its flag, so that it is not read as the next one.
func flagWord(flag, value string) string {
	if strings.HasPrefix(value, "-") {
		return core.ShellQuote(flag + "=" + value)
	}
	return flag + " " + core.ShellQuote(value)
}

func (w *flagWords) add(flag, value string) { w.words = append(w.words, flagWord(flag, value)) }

func (w *flagWords) text(flag, value string) *string {
	w.add(flag, value)
	return &value
}

// orClear is a field that is unset when it is empty: --<name> with the value,
// or --clear-<name>.
func (w *flagWords) orClear(name, value string) (set *string, clear bool) {
	if value == "" {
		w.words = append(w.words, "--clear-"+name)
		return nil, true
	}
	return w.text("--"+name, value), false
}

func (w *flagWords) estimate(name string, value *int) (set *int, clear bool) {
	if value == nil {
		w.words = append(w.words, "--clear-"+name)
		return nil, true
	}
	w.add("--"+name, strconv.Itoa(*value))
	return value, false
}

// lines is a list taken from mine to theirs with --add-<name> and --rm-<name>.
func (w *flagWords) lines(name string, mine, theirs []string) (add, rm []string) {
	for _, v := range theirs {
		if !slices.Contains(mine, v) {
			add = append(add, v)
			w.add("--add-"+name, v)
		}
	}
	for _, v := range mine {
		if !slices.Contains(theirs, v) {
			rm = append(rm, v)
			w.add("--rm-"+name, v)
		}
	}
	return add, rm
}

// members is lines for a flag that splits its value at commas, as CSV does.
func (w *flagWords) members(name string, mine, theirs []string) (add, rm []string) {
	add, rm = w.lines(name, mine, theirs)
	for _, v := range slices.Concat(add, rm) {
		w.unspeakable = w.unspeakable || strings.ContainsAny(v, ",\"\r\n")
	}
	return add, rm
}

// meta is one of the board's own items, set to theirs or removed.
func (w *flagWords) meta(key string, theirs core.MetaValues, set *map[string]string, rm *[]string) {
	v, ok := theirs[key]
	if !ok {
		w.words = append(w.words, RmMetaFlag(key))
		*rm = append(*rm, key)
		return
	}
	text := string(v)
	if core.MetaType(v) == config.MetaString {
		text = core.MetaText(v)
	}
	w.add("--meta", key+"="+text)
	if *set == nil {
		*set = map[string]string{}
	}
	(*set)[key] = text
}

// dateFlag is a date as its shard holds it, "" for none.
func dateFlag(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
