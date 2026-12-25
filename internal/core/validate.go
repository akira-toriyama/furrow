package core

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Problem is one lint finding, shared by `furrow lint` and `furrow doctor`.
// For LINT, Severity is "error" (breaks an invariant) or "warn" (suspicious but
// tolerated) and the CLI exits non-zero only on errors; doctor reuses this
// struct with a third severity ("info") and exits non-zero on error OR warn, so
// neither the vocabulary nor the exit rule is universal to the type.
//
// Code is a stable kebab-case classifier for machine triage — the id field is
// contextual (a task id, an epic id, a shard filename stem, an asset name, an
// owner/repo, or a literal like "config"/"global-config"/"archive"/
// "meta"/"board"), so an agent branches on
// Code, never regexes the message prose. The closed vocabulary is lintCodes in
// lint_filter.go — read it with LintCodeList(). It is deliberately NOT
// re-listed here: the copy that used to live in this comment had drifted three
// codes behind the registry, which is the exact failure this Code field exists
// to prevent.
type Problem struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	ID       string `json:"id"`
	Msg      string `json:"message"`
}

const (
	SevError = "error"
	SevWarn  = "warn"
)

// repoShapeRe is the owner/repo shape for a Task.Repos entry: a GitHub-style
// owner (alphanumeric and inner hyphens) + "/" + a repo name (word chars, dots,
// hyphens). Kept permissive on purpose — it guards against obvious typos (bare
// names, URLs, spaces), not against every invalid GitHub name.
var repoShapeRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$`)

// CheckSave is the prelude every Store.Save runs before it touches anything:
// the write gate (writable, the store's own Writable) and then the refusals
// about the ids (CheckUniqueIDs). One function so the stores — and the app's
// preview store, which must refuse exactly what the real Save would — cannot
// drift apart.
func CheckSave(idx *Index, writable func() error) error {
	if err := writable(); err != nil {
		return err
	}
	return CheckUniqueIDs(idx)
}

// CheckSaveEpic is CheckSave for Store.SaveEpic: the write gate, then the
// refusal of an epic with no id. A store files an epic under its id, so that
// one would be written to epics/.json — a hidden shard under no id, beside the
// shard it was read from (t-ayx8).
func CheckSaveEpic(e *Epic, writable func() error) error {
	if err := writable(); err != nil {
		return err
	}
	switch {
	case e.ID == "":
		return Validationf("", "epic %q has no id — a save files each epic under epics/<id>.json, so nothing was written", e.Title)
	case idNamesPath(e.ID):
		return Validationf(e.ID, "epic id %q names a path — a save files each epic under epics/<id>.json, which is not a file in epics/ for such an id, so nothing was written", e.ID)
	}
	return nil
}

// idNamesPath reports an id that holds a path separator. A store joins the id
// into the shard's path, so such an id files the shard in another directory,
// where no load reads it.
func idNamesPath(id string) bool { return strings.ContainsAny(id, `/\`) }

// CheckUniqueIDs is what Save asks of an index's ids: every task has one, and
// no two tasks share one — the write-side twin of lint's empty-id and
// duplicate-id errors. Save keys shards by id, so an index carrying one id
// twice would collapse the two into one file — and the stale-shard sweep then
// DELETES the loser's file: measured on such a board (a hand-copied shard,
// same inner id under another filename), a single ordinary `furrow add`
// destroyed one task and removed its shard at exit 0. A task with no id it
// would file as tasks/.json and sweep the shard it read: measured, an `add` of
// another task moved it there at exit 0, away from its body (t-ayx8). A task
// whose id names a path it would file outside tasks/: a shard holding `../x`
// was moved to <store>/x.json the same way, and no load read it again. Both
// stores call this before touching anything, so each becomes a refusal. Reads
// stay open on purpose — show/lint must keep working to diagnose the board —
// and a misnamed shard whose id is UNIQUE is deliberately not caught here:
// Save rewriting it under its canonical filename is repair, not loss.
func CheckUniqueIDs(idx *Index) error {
	if err := checkNoEmptyID(idx); err != nil {
		return err
	}
	if err := checkNoPathID(idx); err != nil {
		return err
	}
	count := make(map[string]int, len(idx.Tasks))
	for i := range idx.Tasks {
		count[idx.Tasks[i].ID]++
	}
	var dups []string
	for id, n := range count {
		if n > 1 {
			dups = append(dups, id)
		}
	}
	if len(dups) == 0 {
		return nil
	}
	sort.Strings(dups)
	plural := ""
	if len(dups) > 1 {
		plural = "s"
	}
	return Validationf(dups[0],
		"duplicate task id%s %s — a save keeps one shard per id and DELETES the rest, so nothing was written; repair the extra shard by hand (give it its own id, or remove the file) — `furrow lint` flags every duplicate",
		plural, strings.Join(dups, ", "))
}

// checkNoEmptyID is CheckUniqueIDs' refusal of a task with no id. It names
// the shards to repair: the ones the index met (Index.Seen) that hold no id.
// An index that met none — one never loaded — is named by the task's title.
func checkNoEmptyID(idx *Index) error {
	var titles []string
	for i := range idx.Tasks {
		if idx.Tasks[i].ID == "" {
			titles = append(titles, fmt.Sprintf("%q", idx.Tasks[i].Title))
		}
	}
	if len(titles) == 0 {
		return nil
	}
	const why = "a save files each task under tasks/<id>.json, so nothing was written"
	stems := seenStemsHolding(idx, func(id string) bool { return id == "" })
	if len(stems) == 0 {
		return Validationf("", "task with no id (%s) — %s", strings.Join(titles, ", "), why)
	}
	files := make([]string, len(stems))
	for i, stem := range stems {
		files[i] = TaskPath(stem)
	}
	// The name is the id the shard lost, except where an earlier write already
	// moved it to tasks/.json.
	hint := " (the file's name without .json)"
	if slices.Contains(stems, "") {
		hint = ""
	}
	return Validationf(stems[0],
		"task shard with no id: %s — %s; repair each file by hand: write its `id`%s, or remove it — `furrow lint` reports each one",
		strings.Join(files, ", "), why, hint)
}

// checkNoPathID is CheckUniqueIDs' refusal of a task whose id names a path
// (idNamesPath), with the shards that hold such an id where the index met them.
func checkNoPathID(idx *Index) error {
	var ids []string
	for i := range idx.Tasks {
		if idNamesPath(idx.Tasks[i].ID) {
			ids = append(ids, idx.Tasks[i].ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	const why = "a save files each task under tasks/<id>.json, which is not a file in tasks/ for such an id, so nothing was written"
	stems := seenStemsHolding(idx, idNamesPath)
	if len(stems) == 0 {
		return Validationf(ids[0], "task id that names a path: %s — %s", strings.Join(ids, ", "), why)
	}
	files := make([]string, len(stems))
	for i, stem := range stems {
		data, _ := idx.Seen(stem)
		t, _ := UnmarshalTask(data)
		files[i] = fmt.Sprintf("%s (id %s)", TaskPath(stem), t.ID)
	}
	return Validationf(stems[0],
		"task shard whose id names a path: %s — %s; repair each file by hand: correct its `id`, or remove it — `furrow lint` reports each one",
		strings.Join(files, ", "), why)
}

// seenStemsHolding returns the stems of the shards idx met whose id satisfies
// holds, sorted: the files a refusal about those ids names.
func seenStemsHolding(idx *Index, holds func(id string) bool) []string {
	var stems []string
	for _, stem := range idx.SeenStems() {
		data, _ := idx.Seen(stem)
		if t, err := UnmarshalTask(data); err == nil && holds(t.ID) {
			stems = append(stems, stem)
		}
	}
	return stems
}

// SameTask reports whether a and b, found under one id in the hot store and in
// archive/, are copies of ONE task — what an archive or unarchive stopped
// between its two writes leaves — rather than two tasks sharing an id, which a
// mint that consulted only the hot index once produced (t-erd6). The identity is
// the creation instant: the write that mints the id stamps it once and nothing
// rewrites it, so an edit made to one copy after the interruption does not split
// the pair, while a reused id belongs to a task created at another instant. A
// copy without the stamp (a hand-made shard) proves nothing and compares
// different, so the caller refuses instead of guessing.
func SameTask(a, b *Task) bool {
	return !a.Created.IsZero() && a.Created.Equal(b.Created)
}

// IDProblems is the shape of every id in idx: a task without one (empty-id) and
// an id that idPattern does not match (id-pattern; nil skips it). It is apart
// from Validate because archive/ is asked it too, whose other rules are its own.
//
// An empty-id finding names the shards, where idx met them: the finding's id is
// blank, and a shard called tasks/.json is not even misnamed.
func IDProblems(idx *Index, idPattern *regexp.Regexp) []Problem {
	var out []Problem
	for i := range idx.Tasks {
		id := idx.Tasks[i].ID
		switch {
		case id == "" && !slices.ContainsFunc(out, func(p Problem) bool { return p.Code == "empty-id" }):
			msg := "task has an empty id"
			if stems := seenStemsHolding(idx, func(id string) bool { return id == "" }); len(stems) > 0 {
				files := make([]string, len(stems))
				for i, stem := range stems {
					files[i] = TaskPath(stem)
				}
				msg += " (" + strings.Join(files, ", ") + ")"
			}
			out = append(out, Problem{SevError, "empty-id", id, msg})
		case id != "" && idPattern != nil && !idPattern.MatchString(id):
			out = append(out, Problem{SevError, "id-pattern", id, fmt.Sprintf("id %q does not match the configured id pattern", id)})
		}
	}
	return out
}

// Validate runs the in-memory consistency rules that need only the Index plus
// the configured lane order and id pattern. The filesystem-level check (the
// index<->body 1:1 mapping) lives in the app layer, which has the store; it
// appends its findings to these.
//
// An unknown lane is a warn, not an error: the task still loads, and sorts
// after every configured lane.
//
// The epic-membership rules are NOT here: they need the epic set, which is a
// second store read, so they live in EpicProblems (epic_lint.go) beside the rest
// of the epic vocabulary rather than being smuggled in through another parameter.
func Validate(idx *Index, laneOrder []string, idPattern *regexp.Regexp) []Problem {
	out := IDProblems(idx, idPattern)
	seen := map[string]int{}
	ids := map[string]bool{}
	for _, t := range idx.Tasks {
		ids[t.ID] = true
	}

	for _, t := range idx.Tasks {
		seen[t.ID]++
		if seen[t.ID] == 2 { // report each duplicate id once
			out = append(out, Problem{SevError, "duplicate-id", t.ID, fmt.Sprintf("duplicate id: %s", t.ID)})
		}

		if Unlaned(t.Lane, laneOrder) {
			// The finding named no way out, unlike its neighbours (t-25cv): the
			// lane left [lanes], or a hand-edit wrote one that was never there.
			out = append(out, Problem{SevWarn, "unknown-lane", t.ID, fmt.Sprintf("lane %q is not a configured lane (%s) — `furrow move %s <lane>` puts the task in one, or add %q to [lanes] in config.toml", t.Lane, strings.Join(laneOrder, ", "), t.ID, t.Lane)})
		}

		for _, dep := range t.Deps {
			if !ids[dep] {
				out = append(out, Problem{SevError, "dep-missing", t.ID, fmt.Sprintf("dep %q does not exist", dep)})
			}
		}

		// repos entries are owner/repo identifiers (e.g. akira-toriyama/furrow).
		// A malformed entry still loads and filters — hence warn, not error —
		// but it will never match a derived repo, so surface it.
		for _, r := range t.Repos {
			if !repoShapeRe.MatchString(r) {
				out = append(out, Problem{SevWarn, "repo-shape", t.ID, fmt.Sprintf("repo %q is not owner/repo-shaped", r)})
			}
		}
		// The assignee is one more owner/repo, held to the same shape for the
		// same reason: a malformed one names no checkout.
		if t.AssigneeRepo != "" && !repoShapeRe.MatchString(t.AssigneeRepo) {
			out = append(out, Problem{SevWarn, "repo-shape", t.ID, fmt.Sprintf("assignee_repo %q is not owner/repo-shaped", t.AssigneeRepo)})
		}
	}

	// Deterministic order: errors before warns, then by id, then by message —
	// so two runs over the same index print identically.
	sortProblems(out)
	return out
}

// Unlaned reports whether lane names no lane in laneOrder — a shard left
// behind when [lanes] dropped or renamed its lane. It is lint's unknown-lane
// test and `-q is:unlaned` calls it too, so the filter and the warning cannot
// disagree.
func Unlaned(lane string, laneOrder []string) bool {
	return !slices.Contains(laneOrder, lane)
}

// EstimateProblems warns about any value/effort outside the 1..5 scale. It is a
// backstop for hand-edits: the marshaller clamps on every write (Canonicalize),
// so an out-of-range estimate can only reach disk by hand-editing a task shard
// (tasks/<id>.json — there is no index.json)
// — and would be silently rounded on the next write. Run this on the RAW index
// (before Canonicalize) so the stray is still visible. Findings are warnings,
// not errors: the data still loads and the clamp keeps it sane.
func EstimateProblems(idx *Index) []Problem {
	var out []Problem
	for _, t := range idx.Tasks {
		if t.Value != nil && (*t.Value < EstimateMin || *t.Value > EstimateMax) {
			out = append(out, Problem{SevWarn, "value-range", t.ID, fmt.Sprintf("value %d is outside %d..%d; it will be clamped on the next write", *t.Value, EstimateMin, EstimateMax)})
		}
		if t.Effort != nil && (*t.Effort < EstimateMin || *t.Effort > EstimateMax) {
			out = append(out, Problem{SevWarn, "effort-range", t.ID, fmt.Sprintf("effort %d is outside %d..%d; it will be clamped on the next write", *t.Effort, EstimateMin, EstimateMax)})
		}
	}
	return out
}

// HasErrors reports whether any problem is an error (vs. only warnings).
func HasErrors(ps []Problem) bool {
	for _, p := range ps {
		if p.Severity == SevError {
			return true
		}
	}
	return false
}
