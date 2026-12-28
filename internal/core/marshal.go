package core

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// MarshalTask is the ONE path that serializes a single task to its shard bytes
// (tasks/<id>.json); never call json.Marshal on a Task anywhere else
// (scripts/check-marshal-singlepath.sh enforces this in CI).
//
// DO NOT regress the determinism contract. Every persisted value runs
// encodeCanonicalWithExtras (passthrough.go), the one encoder, whose recipe is:
//   - key order        = struct field order (encoding/json guarantees this),
//     with any unknown keys re-emitted sorted after the known ones
//   - indent           = 2 spaces
//   - SetEscapeHTML(false) so CJK and < > & survive verbatim
//   - []  not null     (canonicalizeTask replaces nil slices with empty ones)
//   - timestamps       = UTC, whole seconds (RFC3339 "...Z", no fractional)
//   - valid UTF-8      (the canonicalizers mend every string first: validUTF8)
//   - trailing newline
//
// The payoff: shard bytes written by `furrow` equal bytes a human or Claude
// would hand-edit, so re-saving an untouched task produces zero git churn.
// (An Index-level marshaller once lived beside this one — the in-memory
// aggregate's canonical form. Nothing in production ever called it, so it was
// removed (t-eb6a); the index has no serialized form, only per-entity shards.)
//
// A shard carries NO schema_version — the store's meta.json owns the one
// board-wide version, keeping every shard free of a field that would otherwise
// be a needless merge point. canonicalizeTask mutates t in place. t must be
// non-nil — a nil task is a programmer error.
func MarshalTask(t *Task) ([]byte, error) { return TaskShards.Marshal(t) }

// Marshal is the one encoder of a shard, for both kinds: the record in the
// form its shard holds it (canon mutates rec in place), then the byte recipe.
// Any key this binary does not know came off disk in the record's extras and
// goes back out, sorted, after the known ones. Dropping it would destroy a
// field a newer furrow wrote — see passthrough.go.
func (k Shards[T]) Marshal(rec *T) ([]byte, error) {
	k.canon(rec)
	data, err := encodeCanonicalWithExtras(rec, *k.extras(rec))
	if err != nil {
		return nil, Internalf(k.ID(rec), "marshal %s: %v", k.Noun, err)
	}
	if k.note != nil {
		k.note(rec, false) // the shard holds the canonical form from here on
	}
	return data, nil
}

// Unmarshal is the one decoder of a shard, for both kinds. A parse failure is
// a validation error (malformed input), not an internal fault.
//
// It parks the keys this binary does not know instead of dropping them: this
// is what makes a round-trip through an older binary lossless
// (passthrough.go). And what it returns is canonical, for both kinds, so a
// shard that lacks a key (a hand edit) reads as the bytes its next write puts
// there: `labels` came out of every epic read as null, where the schema
// promises an array (t-mh2d). What the shard held that the canonical form does
// not show, and a reader must still see, the kind notes on the record first
// (Shards.note): a task's estimate outside the scale, which lint warns of.
func (k Shards[T]) Unmarshal(data []byte) (*T, error) {
	var rec T
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, Validationf(k.Noun, "%s shard is not valid JSON: %v", k.Noun, err)
	}
	extra, err := splitExtras(data, k.known)
	if err != nil {
		return nil, Validationf(k.Noun, "%s shard is not valid JSON: %v", k.Noun, err)
	}
	*k.extras(&rec) = extra
	if k.note != nil {
		k.note(&rec, true)
	}
	k.canon(&rec)
	return &rec, nil
}

// UnmarshalTask parses one shard's bytes into a Task (Shards.Unmarshal), in
// canonical form.
func UnmarshalTask(data []byte) (*Task, error) { return TaskShards.Unmarshal(data) }

// MarshalEpic is the per-epic twin of MarshalTask: the ONE path that serializes
// an Epic to its shard bytes (epics/<id>.json). It shares the byte recipe
// (encodeCanonicalWithExtras) and per-epic normalization (canonicalizeEpic) so an
// epic shard written by furrow equals a hand-edit byte-for-byte, exactly as a
// task shard does, and — like it — carries no schema_version. e must be
// non-nil.
func MarshalEpic(e *Epic) ([]byte, error) { return EpicShards.Marshal(e) }

// canonicalizeEpic enforces the per-epic determinism invariants in place:
// valid UTF-8 strings, non-nil collections, sorted+deduped sets, whole-second
// UTC timestamps.
//
// Meta is emptied to {} rather than left nil for the same reason Labels becomes
// []: the on-disk shape must not flip between null and an empty container
// depending on how the value reached the marshaller. Its KEYS need no sorting —
// encoding/json already emits a map's keys in sorted order — and each value is
// put in its canonical form (CanonicalMetaValue), so a hand edit's spacing or
// key order is not a change.
func canonicalizeEpic(e *Epic) {
	for _, s := range []*string{&e.ID, &e.Title, &e.Goal, &e.Anchor, &e.Successor, &e.Lane} {
		*s = validUTF8(*s)
	}
	if e.Labels == nil {
		e.Labels = []string{}
	}
	e.Meta = canonicalMeta(e.Meta)
	if e.Deps == nil {
		e.Deps = []string{}
	}
	e.Labels = sortDedup(validUTF8s(e.Labels))
	e.Deps = sortDedup(validUTF8s(e.Deps))

	e.Created = normTime(e.Created)
	e.Updated = normTime(e.Updated)
	e.Closed = normTimePtr(e.Closed)
	e.Activated = normTimePtr(e.Activated)
}

// UnmarshalEpic parses one epic shard's bytes into an Epic, the per-epic twin
// of UnmarshalTask (Shards.Unmarshal). What it returns is canonical.
func UnmarshalEpic(data []byte) (*Epic, error) { return EpicShards.Unmarshal(data) }

// MarshalMeta serializes the board-wide Meta (schema version) to its meta.json
// bytes. It shares encodeCanonicalWithExtras so meta.json obeys the same byte recipe as
// the shards (2-space indent, no HTML escaping, trailing newline) — a hand-edit
// equals a furrow write. This is the ONE path that serializes Meta.
func MarshalMeta(m *Meta) ([]byte, error) {
	data, err := encodeCanonicalWithExtras(m, m.extras)
	if err != nil {
		return nil, Internalf("meta", "marshal meta: %v", err)
	}
	return data, nil
}

// UnmarshalMeta parses meta.json bytes into a Meta. A parse failure is a
// validation error (malformed input), not an internal fault.
func UnmarshalMeta(data []byte) (*Meta, error) {
	var m Meta
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, Validationf("meta", "meta.json is not valid JSON: %v", err)
	}
	extra, err := splitExtras(data, metaKnownKeys)
	if err != nil {
		return nil, Validationf("meta", "meta.json is not valid JSON: %v", err)
	}
	m.extras = extra
	return &m, nil
}

// Canonicalize enforces the determinism invariants in place: non-nil slices,
// whole-second UTC timestamps, sorted per-task string slices, and the stable
// lane->priority->id task order. It is the in-memory index's normal form —
// list reads canonicalize before rendering, and tests and the lint command
// assert "this is already canonical" against it.
func Canonicalize(idx *Index, laneOrder []string) {
	if idx.Tasks == nil {
		idx.Tasks = []Task{}
	}

	for i := range idx.Tasks {
		canonicalizeTask(&idx.Tasks[i])
	}

	// SliceStable, not Slice, and it must stay that way: TaskOrder is total only
	// while ids are unique, and a board CAN carry duplicates — lint errors
	// `duplicate-id`, but nothing stops one arriving by hand-edit, by `cp` of a
	// shard, or by a merge landing a renamed one. On such a board this tie picks
	// which of the two the next Save keeps: measured, one ordinary `furrow add`
	// rewrote the survivor and deleted the loser's shard at exit 0. Stability is
	// then what keeps two machines from choosing different victims and fighting
	// in git. The destruction itself is Save's to refuse, not this comparator's.
	order := TaskOrder(laneOrder)
	sort.SliceStable(idx.Tasks, func(a, b int) bool {
		return order(&idx.Tasks[a], &idx.Tasks[b]) < 0
	})
}

// canonicalizeTask enforces the per-task determinism invariants in place:
// valid UTF-8 strings, non-nil slices, sorted+deduped sets, whole-second UTC
// timestamps, and clamped estimates. It is the single per-task recipe — the
// index's Canonicalize loop and MarshalTask both call it — so a shard and a
// task-inside-the-index normalize identically and the rules never drift
// between the two paths.
func canonicalizeTask(t *Task) {
	for _, s := range []*string{&t.ID, &t.Title, &t.Lane, &t.Epic, &t.Repeat, &t.Follows, &t.AssigneeRepo} {
		*s = validUTF8(*s)
	}
	t.Refs = validUTF8s(t.Refs)
	t.Checklist = validChecklist(t.Checklist)
	if t.Labels == nil {
		t.Labels = []string{}
	}
	if t.Repos == nil {
		t.Repos = []string{}
	}
	if t.Deps == nil {
		t.Deps = []string{}
	}
	if t.Refs == nil {
		t.Refs = []string{}
	}
	if t.Checklist == nil {
		t.Checklist = []ChecklistItem{}
	}
	t.Meta = canonicalMeta(t.Meta)
	// Labels, repos, and deps are sets — sort AND dedupe them so reordering or
	// repeating inputs (e.g. `add -l x -l x`) can't churn the diff and a
	// furrow-written set equals a hand-written one byte-for-byte. Refs and
	// checklist are user-ordered sequences, so leave them.
	t.Labels = sortDedup(validUTF8s(t.Labels))
	t.Repos = sortDedup(validUTF8s(t.Repos))
	t.Deps = sortDedup(validUTF8s(t.Deps))

	t.Created = normTime(t.Created)
	t.Updated = normTime(t.Updated)
	t.Closed = normTimePtr(t.Closed)
	t.Due = normTimePtr(t.Due)
	t.Start = normTimePtr(t.Start)
	t.RepeatAnchor = normTimePtr(t.RepeatAnchor)

	// value/effort are clamp-don't-reject: an out-of-range estimate (from a
	// hand-edit) is rounded into 1..5 so furrow never writes a stray. The
	// decoder notes the stray first (noteTaskShard), and lint warns of it
	// (EstimateProblems).
	clampEstimate(t.Value)
	clampEstimate(t.Effort)
}

// noteTaskShard is the task's Shards.note: on a read (read true), before the
// task is put in canonical form, it keeps what the shard held that the form
// does not show — an estimate outside the scale, which the form clamps and
// lint warns of (EstimateProblems), and the absence of `meta`, which the form
// fills with {} and `furrow upgrade` converts (Task.ShardLacksMeta). A write
// forgets both: the shard then holds the canonical form.
func noteTaskShard(t *Task, read bool) {
	if !read {
		t.asRead = taskAsRead{}
		return
	}
	t.asRead = taskAsRead{value: strayEstimate(t.Value), effort: strayEstimate(t.Effort), noMeta: t.Meta == nil}
}

// strayEstimate is a copy of an estimate outside [EstimateMin, EstimateMax],
// nil for one inside it or unset.
func strayEstimate(p *int) *int {
	if p == nil || (*p >= EstimateMin && *p <= EstimateMax) {
		return nil
	}
	v := *p
	return &v
}

// canonicalMeta is a record's meta as its shard holds it: {} for none, each
// value in its canonical form (MetaValues.canonical).
func canonicalMeta(m MetaValues) MetaValues {
	if m == nil {
		return MetaValues{}
	}
	m.canonical()
	return m
}

// validUTF8 is s with each byte that is not valid UTF-8 replaced by U+FFFD.
// encoding/json makes the same replacement, but how it writes the result
// depends on the Go that built furrow: Go 1.26 escaped it (`\ufffd`), and Go
// 1.27's encoder, json v2 underneath, writes it raw (`�`). A `--ref` with a
// stray byte then filed different bytes from two builds, and the older
// build's shard changed on the next unrelated write (t-s6qr). Mended before
// the encoder sees it, the string encodes the same on either. One U+FFFD per
// byte, not strings.ToValidUTF8's one per run: that is what both encoders
// write and what NormalizeTitle's range over a title gives, so a Go 1.27
// build writes the bytes it always did.
func validUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s { // a range yields utf8.RuneError for each bad byte
		b.WriteRune(r)
	}
	return b.String()
}

// validUTF8s is validUTF8 over a list. It copies the list before mending it,
// so a caller's slice is never written through; one with nothing to mend
// comes back as it is.
func validUTF8s(ss []string) []string {
	i := slices.IndexFunc(ss, func(s string) bool { return !utf8.ValidString(s) })
	if i < 0 {
		return ss
	}
	out := slices.Clone(ss)
	for ; i < len(out); i++ {
		out[i] = validUTF8(out[i])
	}
	return out
}

// validChecklist is validUTF8s for a checklist's texts.
func validChecklist(items []ChecklistItem) []ChecklistItem {
	i := slices.IndexFunc(items, func(c ChecklistItem) bool { return !utf8.ValidString(c.Text) })
	if i < 0 {
		return items
	}
	out := slices.Clone(items)
	for ; i < len(out); i++ {
		out[i].Text = validUTF8(out[i].Text)
	}
	return out
}

// normTime coerces a timestamp to the on-disk contract: UTC, whole seconds. A
// zero time stays zero (encoding/json emits "0001-01-01T00:00:00Z").
func normTime(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// normTimePtr is normTime for an optional stamp: nil stays nil (-> null), and
// a set one comes back as a fresh pointer so the caller's value is never
// aliased. Eight copies of the three-line form preceded it (t-2xqp).
func normTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	n := normTime(*t)
	return &n
}

// clampEstimate rounds a non-nil value/effort into [EstimateMin, EstimateMax]
// in place. A nil pointer (unset) is left untouched so absent stays absent.
func clampEstimate(p *int) {
	if p == nil {
		return
	}
	if *p < EstimateMin {
		*p = EstimateMin
	} else if *p > EstimateMax {
		*p = EstimateMax
	}
}

// laneRank maps each lane to its rank by FIRST occurrence (0,1,2,…), not by raw
// slice index. This keeps ranks contiguous in 0..len(unique)-1 even if laneOrder
// contains duplicates, so the unknown-lane sentinel (len(rank)+1 in laneRankOf)
// can never collide with a real lane's rank.
func laneRank(laneOrder []string) map[string]int {
	rank := make(map[string]int, len(laneOrder))
	next := 0
	for _, l := range laneOrder {
		if _, ok := rank[l]; !ok {
			rank[l] = next
			next++
		}
	}
	return rank
}

// laneRankOf returns a lane's rank, or a sentinel past the end so unknown lanes
// sort last (they are also flagged by lint).
func laneRankOf(rank map[string]int, lane string) int {
	if r, ok := rank[lane]; ok {
		return r
	}
	return len(rank) + 1
}

// sortDedup returns the input sorted with duplicates removed. nil-safe; returns
// a non-nil empty slice for an empty/nil input so the marshaller's [] invariant
// holds. It sorts IN PLACE and returns a prefix of the same backing array — the
// caller's slice is reordered and must not be relied on afterward (a copy per
// call would be an allocation on every shard write, and memstore's Load already
// clones what the store hands out).
func sortDedup(ss []string) []string {
	if len(ss) == 0 {
		return []string{}
	}
	sort.Strings(ss)
	out := ss[:1]
	for _, s := range ss[1:] {
		if s != out[len(out)-1] {
			out = append(out, s)
		}
	}
	return out
}
