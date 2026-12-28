package core

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

// sampleTask is one deliberately-noisy task, every field chosen to pin a
// marshalling rule: CJK + HTML-ish title (must survive SetEscapeHTML(false)),
// a set value/effort, labels that are unsorted AND duplicated (must
// sort+dedupe), populated deps/refs/checklist, an open task (closed == null),
// a set due stamp (the non-null pointer path, while closed exercises the null
// one), and the optional keys from `due` to the end of the struct, which pins
// where each lands: `meta` is the last known key (board layout v14), so a
// field added later goes after it.
func sampleTask() *Task {
	mk := func(y int, mo time.Month, d int) time.Time {
		return time.Date(y, mo, d, 1, 2, 3, 0, time.UTC)
	}
	vi := func(n int) *int { return &n }
	tp := func(t time.Time) *time.Time { return &t }
	return &Task{
		ID: "t-0001", Title: "畝を一本進める <b>&amp;</b> 完了", Lane: "in-progress",
		Priority: 110, Value: vi(4), Effort: vi(2),
		Labels:    []string{"zmk", "canon", "zmk"},                                                    // unsorted + duplicated
		Repos:     []string{"akira-toriyama/furrow", "akira-toriyama/chord", "akira-toriyama/furrow"}, // unsorted + duplicated
		Deps:      []string{"t-0002"},
		Refs:      []string{"docs/x.md#L10", "https://example.com"},
		Checklist: []ChecklistItem{{Text: "design", Done: true}, {Text: "ship", Done: false}},
		Created:   mk(2026, 6, 2), Updated: mk(2026, 6, 21), Closed: nil,
		Due: tp(time.Date(2026, 7, 1, 14, 59, 59, 0, time.UTC)),
		// The v10/v11 fields: the golden must freeze their keys too, or a
		// renamed tag would silently rewrite every series on the board.
		Repeat:       "FREQ=WEEKLY;BYDAY=MO",
		RepeatAnchor: tp(time.Date(2026, 7, 1, 14, 59, 59, 123_000_000, time.UTC)), // sub-second: must truncate
		Follows:      "e-k3m9p",
		AssigneeRepo: "akira-toriyama/projects",
		Start:        tp(time.Date(2026, 6, 29, 15, 0, 0, 789_000_000, time.UTC)), // sub-second: must truncate
		// A meta value keeps its number's spelling and sorts an object's keys.
		Meta: MetaValues{"weather": json.RawMessage(`"rain"`), "paths": json.RawMessage(`["docs", "internal/app"]`),
			"estimate": json.RawMessage(`1.10`), "obj": json.RawMessage(`{"z":1,"a":2}`)},
	}
}

func TestTaskPath(t *testing.T) {
	if got := TaskPath("t-0042"); got != "tasks/t-0042.json" {
		t.Errorf("TaskPath = %q, want %q", got, "tasks/t-0042.json")
	}
	if got := TaskPath("t-k3m9p"); got != "tasks/t-k3m9p.json" {
		t.Errorf("TaskPath = %q, want %q", got, "tasks/t-k3m9p.json")
	}
}

func TestMarshalTaskGolden(t *testing.T) {
	got, err := MarshalTask(sampleTask())
	if err != nil {
		t.Fatal(err)
	}
	goldenBytes(t, "task.golden.json", got)
}

// Re-marshalling a task parsed from canonical bytes must yield byte-identical
// output: zero git churn when a shard is re-saved untouched.
func TestMarshalTaskDeterministic(t *testing.T) {
	first, err := MarshalTask(sampleTask())
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := UnmarshalTask(first)
	if err != nil {
		t.Fatal(err)
	}
	if parsed == nil {
		t.Fatal("UnmarshalTask returned nil task")
	}
	second, err := MarshalTask(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Errorf("re-marshal not byte-stable\nfirst:\n%s\nsecond:\n%s", first, second)
	}
}

func TestMarshalTaskDetails(t *testing.T) {
	got, err := MarshalTask(sampleTask())
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)

	if !bytes.HasSuffix(got, []byte("\n")) {
		t.Error("shard output must end with a trailing newline")
	}
	// A shard is a bare Task object: it must NOT carry the index's schema_version
	// (meta.json owns the board version, not each shard).
	if bytes.Contains(got, []byte("schema_version")) {
		t.Errorf("a task shard must not contain schema_version:\n%s", s)
	}
	// SetEscapeHTML(false): CJK and < > & survive literally.
	for _, lit := range []string{"畝を一本進める", "<b>&amp;</b>", "完了"} {
		if !bytes.Contains(got, []byte(lit)) {
			t.Errorf("expected literal %q to survive un-escaped:\n%s", lit, s)
		}
	}
	ci, zi := bytes.Index(got, []byte(`"canon"`)), bytes.Index(got, []byte(`"zmk"`))
	if ci < 0 || zi < 0 || ci > zi {
		t.Errorf("labels must be sorted (canon before zmk):\n%s", s)
	}
	if n := bytes.Count(got, []byte(`"zmk"`)); n != 1 {
		t.Errorf("labels must be deduped: want 1 \"zmk\", got %d:\n%s", n, s)
	}
	if !bytes.Contains(got, []byte(`"closed": null`)) {
		t.Errorf("open task must serialize closed as null:\n%s", s)
	}
	if !bytes.Contains(got, []byte(`"value": 4`)) || !bytes.Contains(got, []byte(`"effort": 2`)) {
		t.Errorf("a task with value/effort must serialize them:\n%s", s)
	}
}

func TestUnmarshalTaskRoundTrip(t *testing.T) {
	orig := sampleTask()
	data, err := MarshalTask(orig)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalTask(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != orig.ID || got.Title != orig.Title || got.Lane != orig.Lane {
		t.Errorf("round-trip lost scalar fields: got %+v", got)
	}
	if got.Value == nil || *got.Value != 4 || got.Effort == nil || *got.Effort != 2 {
		t.Errorf("round-trip lost value/effort: %s/%s", fmtIntp(got.Value), fmtIntp(got.Effort))
	}
	// canonicalization applied on marshal: labels came back sorted+deduped.
	if len(got.Labels) != 2 || got.Labels[0] != "canon" || got.Labels[1] != "zmk" {
		t.Errorf("labels not canonical after round-trip: %v", got.Labels)
	}
	if len(got.Checklist) != 2 || got.Checklist[0].Text != "design" || !got.Checklist[0].Done {
		t.Errorf("round-trip lost checklist: %v", got.Checklist)
	}
}

// UnmarshalTask reports a parse failure as a validation error (malformed input).
func TestUnmarshalTaskRejectsGarbage(t *testing.T) {
	if _, err := UnmarshalTask([]byte("{not json")); err == nil {
		t.Error("expected a validation error for malformed shard bytes")
	}
}

// A shard with nil slices must serialize them as [] (not null) — the single most
// load-bearing determinism rule (see Marshal's doc and CLAUDE.md). sampleTask
// populates every slice, so this is the ONLY shard test that exercises
// canonicalizeTask's nil-guards; Refs and Checklist rely on them alone (Labels
// and Deps have sortDedup as a second backstop). Deleting a guard here must fail.
func TestMarshalTaskFillsNilSlices(t *testing.T) {
	epoch := time.Unix(0, 0).UTC()
	bare := &Task{
		ID: "t-bare", Title: "bare", Lane: "ready", Priority: 10,
		Created: epoch, Updated: epoch,
		// Labels, Deps, Refs, Checklist deliberately left nil.
	}
	got, err := MarshalTask(bare)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	for _, key := range []string{"labels", "deps", "refs", "checklist"} {
		if !bytes.Contains(got, []byte(`"`+key+`": []`)) {
			t.Errorf("nil %s must marshal as [], not null:\n%s", key, s)
		}
		if bytes.Contains(got, []byte(`"`+key+`": null`)) {
			t.Errorf("%s serialized as null; nil slices must become []:\n%s", key, s)
		}
	}
}

// Timestamps are coerced to the on-disk contract: UTC, whole seconds. sampleTask
// already supplies canonical times, so feed a fractional-second, non-UTC time
// here and assert the shard drops the fraction and offset (ends in Z) — a
// regression in normTime would otherwise pass every other shard test.
func TestMarshalTaskNormalizesTimestamps(t *testing.T) {
	jst := time.FixedZone("JST", 9*60*60)
	// 2026-06-02 10:02:03.5 +09:00 == 2026-06-02T01:02:03Z once UTC + truncated.
	ts := time.Date(2026, 6, 2, 10, 2, 3, 500_000_000, jst)
	tk := &Task{
		ID: "t-ts", Title: "ts", Lane: "ready", Priority: 10,
		Created: ts, Updated: ts,
	}
	got, err := MarshalTask(tk)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if !bytes.Contains(got, []byte(`"created": "2026-06-02T01:02:03Z"`)) {
		t.Errorf("created must normalize to whole-second UTC (…Z):\n%s", s)
	}
	if bytes.Contains(got, []byte(".5")) || bytes.Contains(got, []byte("+09:00")) {
		t.Errorf("fractional seconds / zone offset must not survive normalization:\n%s", s)
	}
}

// CloneTask shares nothing with its source: every slice, pointer and the
// unknown-key carrier is fresh.
func TestCloneTaskSharesNothing(t *testing.T) {
	due := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	v := 3
	src, err := UnmarshalTask([]byte(`{"id":"t-00001","title":"x","lane":"inbox","priority":10,"labels":["a"],"deps":["t-00002"],"checklist":[{"text":"one","done":false}],"value":3,"due":"2026-03-01T00:00:00Z","repeat_anchor":"2026-03-01T00:00:00Z","future_key":{"k":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	src.Value = &v
	cp := CloneTask(*src)
	cp.Labels[0] = "b"
	cp.Deps = append(cp.Deps, "t-00003")
	cp.Checklist[0].Done = true
	*cp.Value = 9
	*cp.Due = due.Add(time.Hour)
	*cp.RepeatAnchor = due.Add(time.Hour)
	cp.ClearExtras()
	if src.Labels[0] != "a" || len(src.Deps) != 1 || src.Checklist[0].Done || *src.Value != 3 || !src.Due.Equal(due) || !src.RepeatAnchor.Equal(due) || len(src.ExtraKeys()) != 1 {
		t.Errorf("the source moved under the copy: %+v", src)
	}
}
