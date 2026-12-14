package config

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// raw mirrors config.toml's structure for decoding. Every field is optional;
// an absent or invalid value clamps to the package default. Decoding is STRICT
// (DisallowUnknownFields) so a key the parser does not know — a typo'd
// `[lanse]`, a retired section — surfaces as a clamp warning WITH its line
// number instead of being silently ignored: go-toml/v2's default lenient mode
// made `furrow lint` blind to exactly the mistake the template promised it
// would report. The key is still ignored (clamp-don't-reject — a stray key
// never errors); strictness only buys the warning.
type raw struct {
	Lanes struct {
		Order    []string `toml:"order"`
		Default  string   `toml:"default"`
		Done     string   `toml:"done"`
		Terminal []string `toml:"terminal"`
	} `toml:"lanes"`
	Priority struct {
		Step    *int `toml:"step"`
		Default *int `toml:"default"`
	} `toml:"priority"`
	IDs struct {
		Prefix     string `toml:"prefix"`
		EpicPrefix string `toml:"epic_prefix"`
		Width      *int   `toml:"width"`
	} `toml:"ids"`
	Archive struct {
		OlderThanDays *int `toml:"older_than_days"`
	} `toml:"archive"`
	Next struct {
		Lanes []string `toml:"lanes"`
	} `toml:"next"`
	Labels struct {
		Required *bool `toml:"required"`
	} `toml:"labels"`
	Revisit struct {
		StaleDays  *int     `toml:"stale_days"`
		WatchLanes []string `toml:"watch_lanes"`
	} `toml:"revisit"`
	Review struct {
		StaleAfterDays *int `toml:"stale_after_days"`
	} `toml:"review"`
	Lint struct {
		ArchiveDone       *int     `toml:"archive_done"`
		IgnoreCodes       []string `toml:"ignore_codes"`
		ProvenanceMarkers []string `toml:"provenance_markers"`
		// TitleScopeMarkers and StaleInboxDays are opt-in hygiene checks (empty /
		// 0 = off): a title substring that means "this task's scope was narrowed
		// in place — retire or split it", and a days threshold for work stuck in
		// the intake lane. The marker words are the operator's vocabulary, like
		// provenance_markers; the days are only a number — which lane is intake
		// is [lanes].default, furrow's own role.
		TitleScopeMarkers []string `toml:"title_scope_markers"`
		StaleInboxDays    *int     `toml:"stale_inbox_days"`
		// Severity is the [lint.severity] table: lint code -> "error" | "warn",
		// a per-board override of a code's shipped level. A map decodes any code
		// name; the LEVEL vocabulary is this package's to check (two literals),
		// while the CODE vocabulary is core's — app.Lint warns about an entry
		// naming no real code, exactly as it does for ignore_codes.
		Severity map[string]string `toml:"severity"`
	} `toml:"lint"`
	// Due is the [due] section: which lanes a due date says nothing in. A slice
	// (not a *bool) because the answer is board vocabulary, not a switch — the
	// done lane is skipped structurally, and this names the PARKED lanes on top of
	// it (default: icebox).
	Due struct {
		IgnoreLanes []string `toml:"ignore_lanes"`
		Timezone    string   `toml:"timezone"`
	} `toml:"due"`
	// Alias is the board-level [alias] table: name -> a command string that
	// `furrow <name> …` expands to, git-style. A map decodes any [alias] key.
	Alias map[string]string `toml:"alias"`
	// Mode is the board's MODE axis (ModeShared | ModeStandalone): does this
	// board have a remote and co-writers? A string enum, not a bool, so BOTH
	// poles have a name — the nameless half of the old `standalone` switch is
	// what let five spellings of "shared board" into the docs. An unrecognized
	// value clamps to defaultMode with a warning, like every other read.
	//
	// A POINTER so "absent" is distinguishable from `mode = ""`: with a plain
	// string the two are the same zero value, and an explicit empty string would
	// be read as "unset" — silently, which is also what let `furrow config set
	// mode ""` through the strict writer (its guard refuses only what the reader
	// WARNS about).
	Mode *string `toml:"mode"`
	// DefaultRepo is the board's OWN repo scope: the owner/repo that `add`
	// attaches and reads filter by when discovery supplied none (a local
	// `.furrow`, or FURROW_DIR). Stored verbatim — shape validation lives in the
	// app layer, which owns core.IsRepoShaped, exactly like [lint].ignore_codes
	// defers the code vocabulary. config stays core-free.
	DefaultRepo string `toml:"default_repo"`
}

// Load reads config.toml at path and returns the effective config plus any
// clamp warnings (each a human-readable string). A missing file is not an
// error: it returns Default() with no warnings. A malformed file IS an error
// (the user wrote broken TOML — that is worth stopping for). An UNKNOWN key is
// neither: it is ignored with a warning naming the file, line, and key.
func Load(path string) (*Config, []string, error) {
	// #nosec G304 -- path is furrow's own config location, resolved by the
	// app layer from the store dir / XDG (never attacker-supplied).
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Default(), nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return LoadBytes(data, path)
}

// LoadBytes is Load over in-memory content — the validation half of `config
// set`, which must know what a document WOULD mean before writing it.
func LoadBytes(data []byte, path string) (*Config, []string, error) {
	var r raw
	unknown, err := decodeSalvaging(data, &r, path)
	if err != nil {
		return nil, nil, fmt.Errorf("config.toml: %w", err)
	}
	c, warn, err := fromRaw(r)
	if err != nil {
		return nil, nil, err
	}
	return c, append(boardTombstones(unknown), warn...), nil
}

// boardTombstones rewrites the unknown-key warning for a key that USED to
// live in the board config and moved: a `[session]` table here is the
// pre-#458 layout (the write guard's mode is per machine, so it lives in the
// user-level config now), and a bare "unknown key" sent the operator to look
// for a typo. A tombstone names where the key went, as label="auto"'s does.
func boardTombstones(warn []string) []string {
	for i, w := range warn {
		if strings.Contains(w, `unknown key "session"`) || strings.Contains(w, `unknown key "session.`) {
			warn[i] = w + " — [session] moved to the user-level config: `furrow config set --user session.<key> <value>` (furrow config path)"
		}
	}
	return warn
}

// decodeSalvaging is decodeStrict with the clamp-don't-reject policy applied to
// WRONG-TYPED values too: one `step = "10"` used to make every board command —
// including `furrow board` (the diagnosis) and `furrow config set` (the repair)
// — exit 2, relaying go-toml's struct-tag prose, while the user-level loader
// salvaged the same class of damage. A wrong-typed KEY now falls back to its
// default with a warning naming file:line and the dotted key (symmetric with
// the unknown-key path), and everything else keeps its written value.
//
// Mechanics: on a type error, blank out exactly the offending LINE (keeping the
// newline, so every later warning still carries the ORIGINAL line number) and
// decode again. A document whose damage cannot be isolated that way — a type
// error without a position, or one inside a multi-line value whose blanked
// first line breaks the TOML syntax — falls back to the original hard error:
// salvage must never guess. Malformed TOML stays fatal as before.
func decodeSalvaging(data []byte, v any, path string) ([]string, error) {
	work := append([]byte(nil), data...)
	var typeWarn []string
	// first is the error the ORIGINAL document raised: every bail-out below
	// reports it, never the error a blanked copy raises — the operator never
	// wrote that document, and its syntax error named a line they could not
	// find.
	var first error
	// One iteration per bad key; the bound only stops a pathological document.
	for range 128 {
		unknown, err := decodeStrict(work, v, path)
		if err == nil {
			return append(typeWarn, unknown...), nil
		}
		if first == nil {
			first = err
		}
		var de *toml.DecodeError
		if !errors.As(err, &de) {
			return nil, first // malformed TOML, not a value of the wrong type
		}
		row, _ := de.Position()
		key := strings.Join(de.Key(), ".")
		lines := bytes.Split(work, []byte("\n"))
		if key == "" || row < 1 || row > len(lines) {
			return nil, first // cannot isolate the damage — fail honestly
		}
		blanked := append([]byte(nil), lines[row-1]...)
		if bytes.HasPrefix(bytes.TrimSpace(blanked), []byte("[")) {
			// The offending line is a TABLE HEADER — a `[lanes]` defined twice.
			// Blanking it would not drop the table: its keys would fall into
			// whatever table stands above, so `[lanes].default = "nope"` under
			// a stray second `[lanes]` became the alias `default`, runnable,
			// while the warning blamed "alias.names" (t-ge22). A document that
			// says a table twice is malformed, and stays fatal.
			return nil, fmt.Errorf("%s:%d: %w — a table defined twice cannot be salvaged; merge the two %s sections", path, row, err, strings.TrimSpace(string(blanked)))
		}
		// go-toml points at the VALUE that failed, which for a multi-line
		// array is the element's line, not the key's: blanking that one line
		// kept the rest of the array — `order = [inbox, 1, done]` read as
		// [inbox, done] while the warning said "using the default". Blank the
		// key's whole value span instead, so the warning is true.
		from, to := valueSpan(lines, row-1, de.Key())
		for i := from; i <= to; i++ {
			lines[i] = nil
		}
		next := bytes.Join(lines, []byte("\n"))
		if bytes.Equal(next, work) {
			return nil, first // no progress (already-blank line) — fail, don't loop
		}
		work = next
		typeWarn = append(typeWarn, fmt.Sprintf("%s:%d: key %q has the wrong type (%s); using the default", path, from+1, key, strings.TrimSpace(string(blanked))))
	}
	return nil, fmt.Errorf("%s: too many wrong-typed values to salvage", path)
}

// valueSpan finds the line range [from, to] of the value whose decode failed
// at line row (0-based): the nearest line at or above row that starts the
// key (its last dotted segment, bare or quoted, before `=`), through the end
// of that value as scanValue reads it. When no key line is found, or the
// value does not scan, the span is row alone.
func valueSpan(lines [][]byte, row int, key []string) (from, to int) {
	if len(key) == 0 {
		return row, row
	}
	last := key[len(key)-1]
	for i := row; i >= 0; i-- {
		t := strings.TrimSpace(string(lines[i]))
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "[") {
			continue
		}
		eq := strings.IndexByte(t, '=')
		if eq < 0 {
			continue
		}
		segs := strings.Split(strings.TrimSpace(t[:eq]), ".")
		if unquoteKey(strings.TrimSpace(segs[len(segs)-1])) != last {
			continue
		}
		strs := make([]string, len(lines))
		for j := range lines {
			strs[j] = string(lines[j])
		}
		eqAbs := strings.IndexByte(strs[i], '=')
		if _, _, lastLine, err := scanValue(strs, i, eqAbs+1, len(strs)); err == nil && lastLine >= row {
			return i, lastLine
		}
		return row, row
	}
	return row, row
}

// decodeStrict decodes data into v with unknown keys DISALLOWED, then converts
// the unknown-key hits back into clamp warnings ("path:line: unknown key ...")
// and reports every other decode failure as the error it is. On a pure
// unknown-key miss v is still fully populated — go-toml collects the misses and
// finishes the decode — so the caller can proceed exactly as if the keys were
// absent, which is what clamp-don't-reject promises.
func decodeStrict(data []byte, v any, path string) ([]string, error) {
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		return nil, nil
	}
	var missing *toml.StrictMissingError
	if !errors.As(err, &missing) {
		return nil, err
	}
	warn := make([]string, 0, len(missing.Errors))
	for i := range missing.Errors {
		e := &missing.Errors[i]
		row, _ := e.Position()
		warn = append(warn, fmt.Sprintf("%s:%d: unknown key %q; ignored", path, row, strings.Join(e.Key(), ".")))
	}
	return warn, nil
}

// fromRaw applies the clamp-don't-reject policy, collecting a warning for every
// value it had to correct.
func fromRaw(r raw) (*Config, []string, error) {
	c := Default()
	var warn []string

	if len(r.Lanes.Order) > 0 {
		c.Lanes = dedupeNonEmpty(r.Lanes.Order)
		if len(c.Lanes) == 0 {
			c.Lanes = append([]string(nil), defaultLanes...)
			warn = append(warn, "lanes.order was empty after cleaning; using defaults")
		}
	}

	// The default lane must always exist in the lane order.
	defaultFallback := defaultLane
	if !slices.Contains(c.Lanes, defaultFallback) {
		defaultFallback = c.Lanes[0]
	}
	c.DefaultLane = clampLane(r.Lanes.Default, defaultFallback, c.Lanes, "lanes.default", &warn)
	// done lane: prefer config, else "done" if present, else the last lane.
	doneFallback := defaultDoneLane
	if !slices.Contains(c.Lanes, doneFallback) {
		doneFallback = c.Lanes[len(c.Lanes)-1]
	}
	c.DoneLane = clampLane(r.Lanes.Done, doneFallback, c.Lanes, "lanes.done", &warn)

	if r.Lanes.Terminal != nil {
		var keep []string
		for _, l := range r.Lanes.Terminal {
			if slices.Contains(c.Lanes, l) {
				keep = append(keep, l)
			} else {
				warn = append(warn, fmt.Sprintf("lanes.terminal entry %q is not a lane; ignored", l))
			}
		}
		c.Terminal = setOf(keep)
	} else {
		var keep []string
		for _, l := range defaultTerminal {
			if slices.Contains(c.Lanes, l) {
				keep = append(keep, l)
			}
		}
		c.Terminal = setOf(keep)
	}

	// [due].ignore_lanes: the lanes where a due date raises no signal, kept to
	// real lanes exactly like terminal. An EXPLICIT empty list is honored (it
	// means "nag everywhere"), which is why the nil check is on the raw slice —
	// absent falls back to the default parked lane.
	if r.Due.IgnoreLanes != nil {
		var keep []string
		for _, l := range r.Due.IgnoreLanes {
			if slices.Contains(c.Lanes, l) {
				keep = append(keep, l)
			} else {
				warn = append(warn, fmt.Sprintf("due.ignore_lanes entry %q is not a lane; ignored", l))
			}
		}
		c.DueIgnoreLanes = setOf(keep)
	} else {
		var keep []string
		for _, l := range defaultDueIgnoreLanes {
			if slices.Contains(c.Lanes, l) {
				keep = append(keep, l)
			}
		}
		c.DueIgnoreLanes = setOf(keep)
	}

	// [due].timezone: the board's calendar. Unset keeps the process zone, which
	// is what every board did before the key existed, so adding it rewrites no
	// behaviour until someone declares one.
	//
	// "Local" is the one name that loads and declares nothing: Go resolves it to
	// the RUNNING MACHINE's zone, so a config.toml — a file that is committed and
	// shared — carrying it still binds a different instant on every machine, and
	// a UTC CI runner still settles a different day than the operator. Worse, it
	// set DueTimezone non-nil, which is exactly the test `lint` reads to decide
	// whether a shared board declared a calendar at all: the key silenced
	// repeat-no-timezone while changing nothing it warns about. It is clamped
	// away like any other value the reader cannot honour, leaving the board
	// undeclared and the lint loud.
	if r.Due.Timezone != "" {
		loc, err := time.LoadLocation(r.Due.Timezone)
		switch {
		case err != nil:
			warn = append(warn, fmt.Sprintf("due.timezone %q is not a loadable IANA zone name; using the process zone", r.Due.Timezone))
		case loc == time.Local:
			warn = append(warn, fmt.Sprintf("due.timezone %q names the zone of whichever machine runs the command, not a calendar a board can declare; name an IANA zone (or UTC) — the board is read as declaring none", r.Due.Timezone))
		default:
			c.DueTimezone = loc
			c.DueTimezoneName = r.Due.Timezone
		}
	}

	if r.Next.Lanes != nil {
		var keep []string
		for _, l := range r.Next.Lanes {
			if slices.Contains(c.Lanes, l) {
				keep = append(keep, l)
			} else {
				warn = append(warn, fmt.Sprintf("next.lanes entry %q is not a lane; ignored", l))
			}
		}
		if len(keep) == 0 {
			keep = fallbackNextLanes(c.Lanes, c.Terminal)
			warn = append(warn, "next.lanes was empty after cleaning; using the default actionable lanes")
		}
		c.NextLanes = keep
	} else {
		c.NextLanes = fallbackNextLanes(c.Lanes, c.Terminal)
	}

	c.PriorityStep = clampPositive(r.Priority.Step, defaultPriorityStep, "priority.step", &warn)
	c.PriorityDefault = clampPositive(r.Priority.Default, defaultPriorityDefault, "priority.default", &warn)

	// An id prefix is a filename stem: shards and bodies are written at
	// tasks/<prefix><suffix>.json, so a prefix carrying a path separator or
	// anything outside the id alphabet put files outside the store (`../`
	// wrote .furrow/<suffix>.json, which no read listed — t-9e0x). Clamp to
	// the default with a warning, like every other config value; the strict
	// writer (`config set`) then refuses it outright.
	c.IDPrefix = clampIDPrefix(r.IDs.Prefix, defaultIDPrefix, "ids.prefix", &warn)
	c.EpicIDPrefix = clampIDPrefix(r.IDs.EpicPrefix, defaultEpicIDPrefix, "ids.epic_prefix", &warn)
	// The two prefixes must differ, or ids stop naming their entity kind: epics
	// share the task bodies/ directory, so a collision would make bodies/<id>.md
	// ambiguous and the orphan-body lint unable to say which store owns a file.
	// Clamp rather than reject, like every other config value — to a prefix
	// that actually differs (the default epic prefix, unless that is the one
	// the tasks took).
	if c.EpicIDPrefix == c.IDPrefix {
		fallback := defaultEpicIDPrefix
		if fallback == c.IDPrefix {
			fallback = defaultIDPrefix
		}
		warn = append(warn, fmt.Sprintf("ids.epic_prefix %q equals ids.prefix; using %q", c.EpicIDPrefix, fallback))
		c.EpicIDPrefix = fallback
	}
	c.IDWidth = clampPositive(r.IDs.Width, defaultIDWidth, "ids.width", &warn)

	if r.Archive.OlderThanDays != nil {
		if *r.Archive.OlderThanDays < 0 {
			warn = append(warn, fmt.Sprintf("archive.older_than_days %d < 0; using %d", *r.Archive.OlderThanDays, defaultArchiveOlderThanDays))
		} else {
			c.ArchiveOlderThanDays = *r.Archive.OlderThanDays
		}
	}

	if r.Labels.Required != nil {
		c.LabelsRequired = *r.Labels.Required
	}

	// stale_days: a "days" knob like archive.older_than_days — 0 is valid (it
	// disables the stale signal); only a negative value clamps to the default.
	if r.Revisit.StaleDays != nil {
		if *r.Revisit.StaleDays < 0 {
			warn = append(warn, fmt.Sprintf("revisit.stale_days %d < 0; using %d", *r.Revisit.StaleDays, defaultRevisitStaleDays))
		} else {
			c.RevisitStaleDays = *r.Revisit.StaleDays
		}
	}

	// [revisit].watch_lanes: the parked lanes revisit keeps reading (Config's
	// RevisitWatchLanes says for what). Kept to lanes that ARE parked — terminal
	// and not the done lane — so each entry names a lane whose tasks would
	// otherwise be skipped: an open lane is read already, and a closed task has
	// nothing left to wait for.
	if len(r.Revisit.WatchLanes) > 0 {
		var keep []string
		for _, l := range r.Revisit.WatchLanes {
			switch {
			case !slices.Contains(c.Lanes, l):
				warn = append(warn, fmt.Sprintf("revisit.watch_lanes entry %q is not a lane; ignored", l))
			case l == c.DoneLane:
				warn = append(warn, fmt.Sprintf("revisit.watch_lanes entry %q is the done lane (a closed task is never revisited); ignored", l))
			case !c.Terminal[l]:
				warn = append(warn, fmt.Sprintf("revisit.watch_lanes entry %q is not a terminal lane (revisit already reads it); ignored", l))
			default:
				keep = append(keep, l)
			}
		}
		c.RevisitWatchLanes = setOf(keep)
	}

	// [review].stale_after_days: a "days" knob like revisit.stale_days — 0 is
	// valid (it disables the per-repo unreviewed nudge); only a negative value
	// clamps to the default.
	if r.Review.StaleAfterDays != nil {
		if *r.Review.StaleAfterDays < 0 {
			warn = append(warn, fmt.Sprintf("review.stale_after_days %d < 0; using %d", *r.Review.StaleAfterDays, defaultReviewStaleAfterDays))
		} else {
			c.ReviewStaleAfterDays = *r.Review.StaleAfterDays
		}
	}

	// [lint].archive_done: a count knob — 0 (default) disables the archive nudge;
	// a negative value clamps to 0 (disabled) with a warning.
	if r.Lint.ArchiveDone != nil {
		if *r.Lint.ArchiveDone < 0 {
			warn = append(warn, fmt.Sprintf("lint.archive_done %d < 0; disabling (0)", *r.Lint.ArchiveDone))
		} else {
			c.LintArchiveDone = *r.Lint.ArchiveDone
		}
	}

	// [lint].ignore_codes: lint codes to suppress everywhere `furrow lint` runs.
	// Trimmed + deduped only — config stays core-free, so it cannot know the code
	// vocabulary; an entry naming no real code is a harmless no-op that app.Lint
	// warns about (clamp-don't-reject, deferred to the layer that knows the codes).
	if len(r.Lint.IgnoreCodes) > 0 {
		var codes []string
		for _, code := range r.Lint.IgnoreCodes {
			if c := strings.TrimSpace(code); c != "" {
				codes = append(codes, c)
			}
		}
		c.LintIgnoreCodes = dedupeNonEmpty(codes)
	}

	// [lint].title_scope_markers: the board's scope-narrowing title vocabulary.
	// Trimmed + deduped like provenance_markers; empty (the default) keeps the
	// check off — the words ("残り:", "only:") are a board convention, not furrow's.
	if len(r.Lint.TitleScopeMarkers) > 0 {
		var markers []string
		for _, m := range r.Lint.TitleScopeMarkers {
			if t := strings.TrimSpace(m); t != "" {
				markers = append(markers, t)
			}
		}
		c.LintTitleScopeMarkers = dedupeNonEmpty(markers)
	}

	// [lint].stale_inbox_days: a "days" knob like revisit.stale_days — 0 (the
	// default) keeps the check off; only a negative value clamps.
	if r.Lint.StaleInboxDays != nil {
		if *r.Lint.StaleInboxDays < 0 {
			warn = append(warn, fmt.Sprintf("lint.stale_inbox_days %d < 0; disabling (0)", *r.Lint.StaleInboxDays))
		} else {
			c.LintStaleInboxDays = *r.Lint.StaleInboxDays
		}
	}

	// [lint.severity]: per-code level overrides. The level vocabulary (error |
	// warn) is validated HERE — it is two literals this file owns, so a typo'd
	// level is refused at `config set` time by the regression guard instead of
	// surfacing only in a later lint. Whether the CODE names a real check is
	// core's vocabulary and therefore app.Lint's job (the ignore_codes split).
	for _, code := range slices.Sorted(maps.Keys(r.Lint.Severity)) {
		level := r.Lint.Severity[code]
		sc, sl := strings.TrimSpace(code), strings.TrimSpace(level)
		if sc == "" {
			warn = append(warn, "lint.severity entry with an empty code; ignored")
			continue
		}
		if sl != "error" && sl != "warn" {
			warn = append(warn, fmt.Sprintf("lint.severity.%s %q is not a level (error|warn); ignored", sc, level))
			continue
		}
		if c.LintSeverity == nil {
			c.LintSeverity = map[string]string{}
		}
		c.LintSeverity[sc] = sl
	}

	// [lint].provenance_markers: the board's own provenance vocabulary. Trimmed +
	// deduped like ignore_codes; empty (the default) keeps the check off, so a
	// board that never opts in sees no new warning.
	if len(r.Lint.ProvenanceMarkers) > 0 {
		var markers []string
		for _, m := range r.Lint.ProvenanceMarkers {
			if t := strings.TrimSpace(m); t != "" {
				markers = append(markers, t)
			}
		}
		c.LintProvenanceMarkers = dedupeNonEmpty(markers)
	}

	// [alias]: keep only entries with a non-blank name AND a non-blank command
	// (clamp-don't-reject — a half-written alias never breaks furrow, just drops
	// with a warning `furrow lint` surfaces). Builtin-shadow refusal is the CLI's
	// job (it owns the command set): a shadowing alias is inert because expansion
	// checks builtins first, and lint warns about it there.
	for _, name := range slices.Sorted(maps.Keys(r.Alias)) {
		cmd := r.Alias[name]
		if strings.TrimSpace(name) == "" {
			warn = append(warn, "alias with an empty name; ignored")
			continue
		}
		if strings.TrimSpace(cmd) == "" {
			warn = append(warn, fmt.Sprintf("alias %q has an empty command; ignored", name))
			continue
		}
		if c.Alias == nil {
			c.Alias = map[string]string{}
		}
		c.Alias[name] = cmd
	}

	// mode: absent -> defaultMode (shared). An unrecognized value is clamped to
	// the default with a warning — the same clamp-don't-reject read policy every
	// other key follows, and what makes `furrow config set mode <junk>` an exit 2
	// (the writer refuses any value the reader would clamp away).
	if r.Mode != nil {
		v := strings.TrimSpace(*r.Mode)
		if slices.Contains(Modes(), v) {
			c.Mode = v
		} else {
			warn = append(warn, fmt.Sprintf("mode %q is not one of %s; using %q",
				v, strings.Join(Modes(), ", "), c.Mode))
		}
	}

	// default_repo: trimmed and stored verbatim. Whether it is owner/repo-shaped
	// is the app layer's call (core.IsRepoShaped lives there, and config is
	// core-free); an unusable value is clamped away with a warning THERE, on the
	// same clamp-don't-reject terms as every value clamped here.
	c.DefaultRepo = strings.TrimSpace(r.DefaultRepo)

	c.compile()
	return c, warn, nil
}

func clampLane(v, fallback string, lanes []string, key string, warn *[]string) string {
	if v == "" {
		return fallback
	}
	if slices.Contains(lanes, v) {
		return v
	}
	*warn = append(*warn, fmt.Sprintf("%s %q is not in lanes.order; using %q", key, v, fallback))
	return fallback
}

// idPrefixPattern is what a prefix may be: letters, digits and dashes,
// starting with a letter or digit, so <prefix><suffix> stays one plain
// filename stem (no separator, no dot, no space). The dash need not be last:
// overlapping prefixes such as t- / t-e are routed by membership, not shape,
// and stay legal.
var idPrefixPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

func clampIDPrefix(v, def, key string, warn *[]string) string {
	if v == "" {
		return def
	}
	if !idPrefixPattern.MatchString(v) {
		*warn = append(*warn, fmt.Sprintf("%s %q is not a prefix (letters, digits and dashes, starting with a letter or digit); using %q", key, v, def))
		return def
	}
	return v
}

func clampPositive(v *int, fallback int, key string, warn *[]string) int {
	if v == nil {
		return fallback
	}
	if *v <= 0 {
		*warn = append(*warn, fmt.Sprintf("%s %d must be > 0; using %d", key, *v, fallback))
		return fallback
	}
	return *v
}

// dedupeNonEmpty drops empty strings and later duplicates, preserving order.
func dedupeNonEmpty(ss []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range ss {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
