package app

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/store/fsstore"
)

// ConfigEdit is `furrow config set`'s report: which file, which key, what the
// file said before (null when the key was absent) and says now, and whether
// anything actually changed — the config twin of the task mutators'
// {before, after, changed} envelope, at key granularity because a config write
// touches one key by design.
type ConfigEdit struct {
	File    string   `json:"file"`
	Key     string   `json:"key"`
	Before  any      `json:"before"`
	After   any      `json:"after"`
	Changed []string `json:"changed"`
	// RepeatWarnings is what a change of the board's calendar owes about its
	// series (calendarChangeWarnings): the ones whose dates moved, and what this
	// machine could not tell. The bare messages, as the task writes carry theirs
	// under the same key, and absent when there are none — which is every write
	// that is not a board's due.timezone changing.
	RepeatWarnings []string `json:"repeat_warnings,omitempty"`
}

// ConfigSetBoard sets one key of the resolved BOARD's .furrow/config.toml —
// the write side of a file every other command only reads. The edit is
// surgical (config.SetInSection: comments, ordering, and every untouched byte
// survive), and the WRITER is strict where the reader is lenient: an unknown
// key is exit 2 with the key vocabulary in candidates (writing it would create
// a key nothing ever deletes), and a value a read would clamp away, or that
// makes a read clamp ANOTHER key away, is refused BEFORE the write — the edited
// document is re-parsed with the real loader, and a warning the write adds
// aborts it (guardConfigRegression). A lint code is checked here, not there:
// only core knows that vocabulary, and lint, not the loader, warns about one
// that names nothing.
//
// The file is read and written through a root on the board's directory, like
// every file of the board: a config.toml that a pull brought in as a link out
// of the board had the file it leads to edited (t-nn87), and is refused
// instead (symlink-escape) with nothing read or written. The user-level config
// is written through its link (ConfigSetUser).
//
// An empty value is refused for every key, also where a read honors one: it is
// what an unset variable leaves, and for most keys it silently put the default
// back. The refusal has the line to write by hand (emptyConfigValueErr).
//
// It writes config.toml and never a shard. A due.timezone change therefore
// re-reads every stored date in another calendar, and the edit lists the series
// whose bare dates that moves (ConfigEdit.RepeatWarnings) instead of rewriting
// them: which day each was meant for is the operator's to say.
func (a *App) ConfigSetBoard(dotted, value string) (*ConfigEdit, error) {
	if a.Dir == "" {
		return nil, core.Internalf("config", "this store is not file-backed; there is no config.toml to edit")
	}
	if err := a.refuseInCopy("config set"); err != nil {
		return nil, err
	}
	k, name, ok := config.ResolveKey(config.BoardKeys(), dotted)
	if !ok {
		return nil, unknownConfigKeyErr(dotted, config.BoardKeys())
	}
	typed, err := config.ParseCLIValue(k, value)
	if err != nil {
		return nil, core.Validationf("config", "%s: %v", dotted, err)
	}
	if err := checkConfigLintCodes(k, name, typed); err != nil {
		return nil, err.WithPrefixf("%s: ", dotted)
	}
	path := filepath.Join(a.Dir, boardConfigFile)
	data, rerr := fsstore.ReadFileIn(a.Dir, boardConfigFile)
	if fe := core.AsError(rerr); fe != nil {
		return nil, fe
	}
	if rerr != nil && !os.IsNotExist(rerr) {
		return nil, core.Internalf("config", "read %s: %v", path, rerr)
	}
	// The writer refuses a document the strict reader cannot fully parse: an
	// edit on top of a syntax error would be guesswork.
	if _, _, err := config.LoadBytes(data, path); err != nil && len(data) > 0 {
		return nil, core.Validationf("config", "config.toml does not parse — fix it before writing through it: %v", err)
	}
	res, err := config.SetInSection(string(data), k.Section, name, config.RenderTOMLValue(typed))
	if err != nil {
		return nil, core.Validationf("config", "%s: %v", path, err)
	}
	baseline := config.UnsetInSection(string(data), k.Section, name)
	if err := guardConfigRegression(path, data, []byte(baseline), []byte(res.Doc), boardWarnings); err != nil {
		return nil, err
	}
	if value == "" {
		line, table := config.EmptyLine(k, name)
		return nil, emptyConfigValueErr(dotted, line, table, path)
	}
	// Read before the write, while this App still holds the calendar the board
	// was read under.
	var warns, notes []string
	if next, _, err := config.LoadBytes([]byte(res.Doc), path); err == nil {
		warns = a.calendarChangeWarnings(next)
		notes = append(a.limitChangeNotes(next.EpicMaxActivePerRepo), a.droppedLaneNotes(next)...)
	}
	edit, err := finishConfigEdit(path, dotted, typed, res, func(doc []byte) error {
		return fsstore.WriteFileIn(a.Dir, boardConfigFile, doc)
	})
	if err != nil {
		return nil, err
	}
	edit.RepeatWarnings = warns
	for _, n := range notes {
		a.note("%s", n)
	}
	return edit, nil
}

// emptyConfigValueErr is the answer to `config set <key> ""` where the file may
// say it: line is what to write, table the header it goes under ("" for the top
// of the file). Where a read would ignore the empty value, guardConfigRegression
// or ParseCLIValue has refused it before.
func emptyConfigValueErr(dotted, line, table, path string) error {
	where := "at the top of " + path
	if table != "" {
		where = "under " + table + " in " + path
	}
	return core.Validationf("config", "%s: the value is empty, and nothing was written; pass a value — to leave the key empty, make its line `%s`, %s", dotted, line, where)
}

// limitChangeNotes is what a config write that changes
// [epic].max_active_per_repo to limit says it did: what the new number lets
// happen, then the repos already past it. They are told because a lowered limit
// moves no epic, so one opened under a limit raised for a while is easy to
// leave there. Nothing when the number in force stays the same, a default
// written out included.
//
// A board whose tasks or epics cannot be read still takes the write, as in
// calendarChangeWarnings, and is told the list could not be made.
func (a *App) limitChangeNotes(limit int) []string {
	if limit == a.Cfg.EpicMaxActivePerRepo {
		return nil
	}
	const unchecked = "furrow does not check whether they touch the same files"
	var out []string
	switch limit {
	case 0:
		return []string{"no limit any more: any number of active epics may now change the same repo at once; " + unchecked}
	case 1:
		out = append(out, "an active epic now has its repos to itself")
	default:
		out = append(out, fmt.Sprintf("up to %d active epics may now change the same repo at once; %s", limit, unchecked))
	}
	idx, err := a.load()
	var epics []core.Epic
	if err == nil {
		epics, err = a.Store.LoadEpics()
	}
	if err != nil {
		return append(out, fmt.Sprintf("the board could not be read (%v), so the repos over the new limit are not listed", err))
	}
	if over := core.OverActiveLimit(a.activeByRepo(boardState{idx, epics}), limit); len(over) > 0 {
		out = append(out, "over the new limit: "+core.OverLimitList(over)+" — they stay active")
	}
	return out
}

// ConfigSetUser sets one key of the user-level config
// (~/.config/furrow/config.toml): a key of a [[board]] entry
// (config.UserEntryKeys). boardRef picks the entry — the epic-ref contract
// carried over: exact path/scope, else unique substring over both, else exit
// 2 with the entry paths in candidates; with exactly one entry the ref may
// be omitted. Entry CREATION is deliberately out of scope (`config init` and
// the operator's editor own the file's shape; the writer edits what exists).
// Package-level, not a method: the
// user config exists independent of any resolved board, exactly like
// GlobalConfigPath/InitGlobalConfig.
func ConfigSetUser(boardRef, dotted, value string) (*ConfigEdit, error) {
	path, err := GlobalConfigPath()
	if err != nil {
		return nil, err
	}
	// #nosec G304 -- furrow's own user-level config location.
	data, rerr := os.ReadFile(path)
	if os.IsNotExist(rerr) {
		return nil, core.Validationf("config", "no user config at %s — write one with `furrow config init`", path)
	}
	if rerr != nil {
		return nil, core.Internalf("config", "read %s: %v", path, rerr)
	}
	entries, err := config.UserBoardEntries(data, path)
	if err != nil {
		return nil, core.Validationf("config", "the user config does not parse strictly — fix it before writing through it: %v", err)
	}
	k, name, ok := config.ResolveKey(config.UserEntryKeys(), dotted)
	if !ok {
		return nil, unknownConfigKeyErr(dotted, config.UserEntryKeys())
	}
	idx, err := resolveUserBoard(entries, boardRef, path)
	if err != nil {
		return nil, err
	}
	typed, err := config.ParseCLIValue(k, value)
	if err != nil {
		return nil, core.Validationf("config", "%s: %v", dotted, err)
	}
	res, err := config.SetInArrayTable(string(data), "board", idx, name, config.RenderTOMLValue(typed))
	if err != nil {
		return nil, core.Validationf("config", "%s: %v", path, err)
	}
	baseline := config.UnsetInArrayTable(string(data), "board", idx)(name)
	if err := guardConfigRegression(path, data, []byte(baseline), []byte(res.Doc), userWarnings); err != nil {
		return nil, err
	}
	if value == "" { // refused for every key, as ConfigSetBoard does
		line, _ := config.EmptyLine(k, name)
		return nil, emptyConfigValueErr(dotted, line, "the [[board]] of its entry", path)
	}
	// Through the link a dotfiles setup keeps it as (WriteFileAtomic).
	return finishConfigEdit(path, dotted, typed, res, func(doc []byte) error {
		return fsstore.WriteFileAtomic(path, doc)
	})
}

// checkConfigLintCodes refuses a lint code that names no check, in the two keys
// that take one: the entry of [lint.severity] being set, and every member of
// [lint].ignore_codes.
func checkConfigLintCodes(k config.Key, name string, typed any) *core.Error {
	var codes []string
	switch {
	case k.Section == "lint.severity":
		codes = []string{name}
	case k.Section == "lint" && k.Name == "ignore_codes":
		codes, _ = typed.([]string)
	}
	if err := core.CheckLintCodes(codes); err != nil {
		fe := core.AsError(err)
		fe.Subject = "config"
		return fe
	}
	return nil
}

// boardWarnings is every warning a READ of this document would raise: the
// config layer's clamps plus the app layer's (default_repo's shape), so the
// regression guard refuses exactly what a read would ignore.
func boardWarnings(data []byte, path string) ([]string, error) {
	cfg, warn, err := config.LoadBytes(data, path)
	if err != nil {
		return warn, err
	}
	if cfg.DefaultRepo != "" {
		if w := defaultRepoWarning(cfg.DefaultRepo); w != "" {
			warn = append(warn, config.Located(data, path, w))
		}
	}
	return warn, nil
}

func userWarnings(data []byte, path string) ([]string, error) {
	global, warn, err := config.LoadGlobalBytes(data, path)
	if err != nil {
		return warn, err
	}
	return append(warn, userRepoWarnings(global, path)...), nil
}

// guardConfigRegression re-parses the edited document with the REAL loader and
// refuses the write when it fails to parse or carries a clamp warning that one
// of two documents does not: the moment "a read would ignore this" becomes an
// exit 2 instead of a note in some later lint. The two answer different
// questions, and each alone let something through:
//
//   - baseline, the document WITHOUT the key: is the value itself honored? A
//     key whose current value is already clamped carried its warning before the
//     edit too, so against the old document a bogus value over the same bogus
//     value passed as "unchanged".
//   - old, the document as it was: does every OTHER key still say what it said?
//     Dropping a lane from lanes.order while lanes.terminal names it looked
//     innocent against the baseline alone, where the lane is missing too (the
//     default order never had it).
//
// A document that is already broken stays repairable one key at a time: what
// each key was warned about before the edit is in both comparisons.
//
// A document that no longer parses is validation (exit 2): the input made it
// so (a key or value TOML cannot carry in that spelling), and nothing was
// written.
func guardConfigRegression(path string, old, baseline, newData []byte, warnings func([]byte, string) ([]string, error)) error {
	newWarn, err := warnings(newData, path)
	if err != nil {
		return core.Validationf("config", "the edit would produce a document that does not parse (%v) — nothing was written", err)
	}
	oldWarn, _ := warnings(old, path)
	baseWarn, _ := warnings(baseline, path)
	gained := gainedWarnings(baseWarn, newWarn)
	for _, w := range gainedWarnings(oldWarn, newWarn) {
		if !slices.Contains(gained, w) {
			gained = append(gained, w)
		}
	}
	if len(gained) > 0 {
		return core.Validationf("config", "refused, nothing written — a read of the edited file would clamp:\n  %s", strings.Join(gained, "\n  "))
	}
	return nil
}

// gainedWarnings returns the warnings of after that before does not account for,
// matched by subject and counted: two warnings about one subject need two.
func gainedWarnings(before, after []string) []string {
	seen := map[string]int{}
	for _, w := range before {
		seen[warningSubject(w)]++
	}
	var gained []string
	for _, w := range after {
		s := warningSubject(w)
		if seen[s] > 0 {
			seen[s]--
			continue
		}
		gained = append(gained, w)
	}
	return gained
}

var (
	lineNumberRe = regexp.MustCompile(`:\d+:`)
	// subjectRe is a warning up to its first quoted value.
	subjectRe = regexp.MustCompile(`^[^"]*"(?:[^"\\]|\\.)*"`)
)

// warningSubject is WHAT a clamp warning is about: the key and the value it
// opens with, or the whole text when it quotes none. The rest is left out
// because an edit elsewhere rewords it with the subject as broken as before:
// the line number (an insertion shifts every line below it), the reason (a lane
// that was missing from the order is now there, and not a terminal one), and the
// fallback (`using "inbox"`, from an order that has just changed).
func warningSubject(w string) string {
	w = lineNumberRe.ReplaceAllString(w, ":")
	if m := subjectRe.FindString(w); m != "" {
		return m
	}
	return w
}

// finishConfigEdit writes the document with write (skipping a no-op
// byte-identically, the Save discipline) and shapes the envelope; path is the
// file's, for the envelope.
func finishConfigEdit(path, dotted string, typed any, res config.SetResult, write func(doc []byte) error) (*ConfigEdit, error) {
	edit := &ConfigEdit{File: path, Key: dotted, After: typed, Changed: []string{}}
	if res.Existed {
		edit.Before = config.ParseTOMLValueText(res.OldText)
	}
	if res.Unchanged {
		return edit, nil
	}
	if err := write([]byte(res.Doc)); err != nil {
		return nil, err
	}
	edit.Changed = []string{dotted}
	return edit, nil
}

// resolveUserBoard picks the [[board]] entry a --board ref names, in FILE
// order: exact match on path or a scope wins, else a unique substring over
// both; "" resolves only when one entry exists. A miss or ambiguity is exit 2
// with the entry paths in candidates — the did-you-mean contract.
//
// Both sides are folded to NFC first. An editor types a [[board]] precomposed
// while a path tab-completed from a directory Finder wrote arrives decomposed,
// and the two spellings matched nothing, the candidates printing the ref back
// (t-gce1). The fold is textual, not the disk's (canonicalPath): the ref picks
// an entry and opens no file, it may be a substring, and the entry most worth
// editing may name a directory that is gone. Two entries that differ only in
// the spelling are both exact, so they are named, never one edited silently.
func resolveUserBoard(entries []config.UserBoardEntry, ref, path string) (int, error) {
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	if len(entries) == 0 {
		return 0, core.Validationf("config", "%s declares no [[board]] entry — add one first (furrow config init)", path)
	}
	if ref == "" {
		if len(entries) == 1 {
			return 0, nil
		}
		return 0, &core.Error{
			Code: core.CodeValidation, Kind: core.KindValidation, Subject: "config",
			Msg:        fmt.Sprintf("%d [[board]] entries — pick one with --board <ref>", len(entries)),
			Candidates: paths,
		}
	}
	// Exact first — but two entries that declare the same path (or scope) are
	// both exact, and the first used to win silently; name them instead.
	var exact, hits []int
	folded := norm.NFC.String(ref)
	for i, e := range entries {
		p, scopes := norm.NFC.String(e.Path), make([]string, len(e.Scopes))
		for j, s := range e.Scopes {
			scopes[j] = norm.NFC.String(s)
		}
		if p == folded || slices.Contains(scopes, folded) {
			exact = append(exact, i)
			continue
		}
		if strings.Contains(p, folded) || slices.ContainsFunc(scopes, func(s string) bool { return strings.Contains(s, folded) }) {
			hits = append(hits, i)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		hits = exact
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return 0, &core.Error{
			Code: core.CodeValidation, Kind: core.KindValidation, Subject: "config",
			Msg:        fmt.Sprintf("--board %q matches no [[board]] entry (by path or scope)", ref),
			Candidates: paths,
		}
	default:
		var amb []string
		for _, i := range hits {
			amb = append(amb, fmt.Sprintf("%s (entry #%d, scopes %s)", entries[i].Path, i+1, strings.Join(entries[i].Scopes, ", ")))
		}
		msg := fmt.Sprintf("--board %q is ambiguous", ref)
		if len(exact) > 1 {
			msg = fmt.Sprintf("--board %q names %d [[board]] entries exactly — merge the duplicate entries in %s, then re-run", ref, len(exact), path)
		}
		return 0, &core.Error{
			Code: core.CodeValidation, Kind: core.KindValidation, Subject: "config",
			Msg:        msg,
			Candidates: amb,
		}
	}
}

func unknownConfigKeyErr(dotted string, keys []config.Key) *core.Error {
	return &core.Error{
		Code: core.CodeValidation, Kind: core.KindValidation, Subject: "config",
		Msg:        fmt.Sprintf("unknown config key %q", dotted),
		Candidates: config.KeyVocabulary(keys),
	}
}
