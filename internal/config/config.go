package config

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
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
		Done     *string  `toml:"done"` // "" gets the default, as unset does; a warning tells the two apart
		Terminal []string `toml:"terminal"`
	} `toml:"lanes"`
	// Epic holds three keys of its own and one table, [epic.lanes]. The two lane
	// lists name lanes of TASKS, which is why they do not sit in the table of
	// epic lanes.
	Epic struct {
		MaxActivePerRepo *int         `toml:"max_active_per_repo"`
		IgnoreTaskLanes  []string     `toml:"ignore_task_lanes"`
		DroppedTaskLanes []string     `toml:"dropped_task_lanes"`
		Lanes            rawEpicLanes `toml:"lanes"`
	} `toml:"epic"`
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
	Revisit struct {
		StaleDays  *int     `toml:"stale_days"`
		WatchLanes []string `toml:"watch_lanes"`
	} `toml:"revisit"`
	Lint struct {
		ArchiveDone *int     `toml:"archive_done"`
		IgnoreCodes []string `toml:"ignore_codes"`
		// StaleInboxDays and EpicRequired are the opt-in checks (0 / false =
		// off). The board hands each a number or a switch and nothing else: which
		// lane is intake is [lanes].default and what an epic is is furrow's own, so
		// neither carries a board's vocabulary (core.lintCodes' rule).
		StaleInboxDays *int  `toml:"stale_inbox_days"`
		EpicRequired   *bool `toml:"epic_required"`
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
	// it (default: icebox and bin).
	Due struct {
		IgnoreLanes []string `toml:"ignore_lanes"`
		Timezone    string   `toml:"timezone"`
	} `toml:"due"`
	// Start is the [start] section: which lanes a start date says nothing in, the
	// done lane being skipped structurally as it is for [due]. The calendar a
	// start is read in is [due].timezone: a board keeps one.
	Start struct {
		IgnoreLanes []string `toml:"ignore_lanes"`
	} `toml:"start"`
	// Meta is the [meta.<key>] tables: the board's own items on a task or an
	// epic, one table per key, holding the JSON type of its value and what it
	// holds. The key names are the operator's, so it is a map; what a table
	// holds is this package's, so the map's values are a struct, and a stray
	// key inside a table is an unknown key like any other.
	Meta map[string]rawMetaKey `toml:"meta"`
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

// rawMetaKey is one [meta.<key>] table. Type is a pointer so that an absent
// type (a string) is told apart from `type = ""` (not a type).
type rawMetaKey struct {
	Type        *string `toml:"type"`
	Description string  `toml:"description"`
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
	unknown, mistyped, err := decodeSalvaging(data, &r, path)
	if err != nil {
		return nil, nil, err
	}
	c, warn, err := fromRaw(r, mistyped)
	if err != nil {
		return nil, nil, err
	}
	// fromRaw words what a value means, and has no lines: the decode's own
	// warnings (unknown, mistyped) carry theirs already.
	lines := keyLines(data)
	for _, ws := range [][]string{warn, c.Errors} {
		for i := range ws {
			ws[i] = located(path, lines, ws[i])
		}
	}
	return c, append(unknown, warn...), nil
}

// decodeSalvaging is decodeStrict with the clamp-don't-reject policy applied to
// WRONG-TYPED values too: one `step = "10"` used to make every board command —
// including `furrow board` (the diagnosis) and `furrow config set` (the repair)
// — exit 2, relaying go-toml's struct-tag prose, while the user-level loader
// salvaged the same class of damage. A wrong-typed KEY now falls back to its
// default with a warning naming file:line and the dotted key (symmetric with
// the unknown-key path), and everything else keeps its written value. The dotted
// keys that fell back come back beside the warnings: to the decoded struct they
// are unset, and a table where unset is an answer has to tell the two apart
// (resolveEpicLanes).
//
// Mechanics: on a type error, blank out exactly the offending LINE (keeping the
// newline, so every later warning still carries the ORIGINAL line number) and
// decode again. A document whose damage cannot be isolated that way — a table
// header of the wrong shape, or a value inside a multi-line one whose blanked
// first line breaks the TOML syntax — stops with an error: salvage must never
// guess. Malformed TOML stays fatal, a key or table defined
// twice included: which of the two values was meant is not furrow's to guess
// either. An error about a type is worded here, never by go-toml, whose text
// spells out the Go struct.
func decodeSalvaging(data []byte, v any, path string) (warn, mistyped []string, err error) {
	work := append([]byte(nil), data...)
	var typeWarn []string
	// stop is the error for the value blanked last. A bail-out reports it, never
	// the error a blanked copy raises — the operator never wrote that document,
	// and its syntax error named a line they could not find.
	var stop error
	// One iteration per bad key; the bound only stops a pathological document.
	for range 128 {
		// From zero each time: a decode that fails keeps what it had already
		// stored, a pointer allocated for the very value it refused included, and
		// that residue would read as a key the document sets.
		reflect.ValueOf(v).Elem().SetZero()
		unknown, err := decodeStrict(work, v, path)
		if err == nil {
			return append(typeWarn, unknown...), mistyped, nil
		}
		if stop == nil {
			if err := wellFormed(data, path); err != nil {
				return nil, nil, err
			}
		}
		var de *toml.DecodeError
		if !errors.As(err, &de) || len(de.Key()) == 0 {
			if stop == nil {
				stop = atLine(path, err)
			}
			return nil, nil, stop // cannot isolate the damage — fail honestly
		}
		lines := bytes.Split(work, []byte("\n"))
		m := findMisfit(lines, v, path, de)
		stop = m.err()
		if m.header {
			// Blanking a table header would not drop the table: its keys would fall
			// into whatever table stands above and be read as that table's
			// (t-ge22). A second header for one table was refused above, so this one
			// has the wrong shape.
			return nil, nil, stop
		}
		for i := m.from; i <= m.to; i++ {
			lines[i] = nil
		}
		next := bytes.Join(lines, []byte("\n"))
		if bytes.Equal(next, work) || toml.Unmarshal(next, &struct{}{}) != nil {
			return nil, nil, stop // no progress, or what is left is not TOML — fail, don't loop
		}
		work = next
		key := strings.Join(de.Key(), ".")
		fallback := "using the default"
		if isEpicLanesKey(key) {
			fallback = epicLanesFallback
		}
		mistyped = append(mistyped, key)
		typeWarn = append(typeWarn, m.wrong+"; "+fallback)
	}
	return nil, nil, atLine(path, errors.New("too many wrong-typed values to salvage"))
}

// decodeWhole is decodeStrict for a document read whole or not at all: a value
// of the wrong type is an error, in the words decodeSalvaging has for it.
func decodeWhole(data []byte, v any, path string) ([]string, error) {
	warn, err := decodeStrict(data, v, path)
	if err == nil {
		return warn, nil
	}
	if err := wellFormed(data, path); err != nil {
		return nil, err
	}
	var de *toml.DecodeError
	if !errors.As(err, &de) || len(de.Key()) == 0 {
		return nil, atLine(path, err)
	}
	return nil, findMisfit(bytes.Split(data, []byte("\n")), v, path, de).err()
}

// wellFormed is the error of a document that is not TOML, nil for one that is.
// It outranks a value of the wrong type, which may stand above it and be met
// first, and go-toml's error does not say which of the two it is. An empty
// struct stores no value, so none can be of the wrong type for it: what fails
// here is the document. A map would not do — it refuses a number past int64,
// which is only a bad value.
func wellFormed(data []byte, path string) error {
	if err := toml.Unmarshal(data, &struct{}{}); err != nil {
		return malformed(data, path, err)
	}
	return nil
}

// misfit is a value go-toml refused for its type.
type misfit struct {
	from, to int    // the lines the value stands on (0-based)
	header   bool   // what stands there is a table header
	wrong    string // the finding, "path:line: ..."
	write    string // what belongs there instead
}

func (m misfit) err() error { return fmt.Errorf("%s; write %s", m.wrong, m.write) }

// findMisfit places the value of lines that de is about and words it. v is what
// the document was decoded into.
func findMisfit(lines [][]byte, v any, path string, de *toml.DecodeError) misfit {
	keys := documentKeys(v)
	row, col := de.Position()
	if row == 1 && col == 1 {
		// No value starts there: it is what go-toml answers for an array inside
		// an array, which it does not place.
		row = nestedArrayRow(lines, v, de.Key())
	}
	line := lines[row-1]
	if bytes.HasPrefix(bytes.TrimSpace(line), []byte("[")) {
		wrong, write := wrongHeader(keys, string(line), de.Key())
		return misfit{from: row - 1, to: row - 1, header: true, wrong: fmt.Sprintf("%s:%d: %s", path, row, wrong), write: write}
	}
	// go-toml points at the VALUE that failed, which for a multi-line array is
	// the element's line, not the key's: blanking that one line kept the rest of
	// the array — `order = [inbox, 1, done]` read as [inbox, done] while the
	// warning said "using the default". The key's whole value span goes, so the
	// warning is true.
	from, to := valueSpan(lines, row-1, de.Key())
	return misfit{from: from, to: to,
		wrong: fmt.Sprintf("%s:%d: key %q has the wrong type (%s)", path, from+1, strings.Join(de.Key(), "."), strings.TrimSpace(string(line))),
		write: wanted(keys, de.Key())}
}

// documentKeys is the vocabulary of the document v decodes.
func documentKeys(v any) []Key {
	if _, ok := v.(*rawGlobal); ok {
		return tableKeys(reflect.TypeOf(rawBoard{}), boardTable)
	}
	return structKeys(reflect.TypeOf(v).Elem())
}

// nestedArrayRow finds the line (1-based) of the key whose array holds an array,
// the first wrong type in lines. go-toml decodes from the top, so the error
// appears with the line that ends the value, and every longer document has it.
func nestedArrayRow(lines [][]byte, v any, key []string) int {
	t := reflect.TypeOf(v).Elem()
	end := sort.Search(len(lines)-1, func(i int) bool {
		// The line break belongs to the line: a CRLF cut in two is not TOML.
		head := append(bytes.Join(lines[:i+1], []byte("\n")), '\n')
		var de *toml.DecodeError
		return errors.As(toml.Unmarshal(exactKeys(head, t), reflect.New(t).Interface()), &de) && len(de.Key()) > 0
	})
	from, _ := valueSpan(lines, end, key)
	return from + 1
}

// wrongHeader words a table header where the config has something else, and what
// to write there: a key that takes a value (`[lanes.order]`), or one table where
// the header starts an array of them (`[[epic]]`).
func wrongHeader(keys []Key, header string, key []string) (wrong, write string) {
	header = trimComment(strings.TrimSpace(header))
	k, name, dotted, ok := valueKey(keys, key)
	if !ok {
		return fmt.Sprintf("%s is an array of tables, but %s is one table", header, dotted), tableHeader(dotted)
	}
	under := "above the first table header"
	if k.Section != "" {
		under = "under " + tableHeader(k.Section)
	}
	takes, example := k.Kind.words()
	return fmt.Sprintf("%s is a table header, but %s takes %s", header, dotted, takes), fmt.Sprintf("%s = %s %s", renderKey(name), example, under)
}

// wanted says what belongs at key.
func wanted(keys []Key, key []string) string {
	k, _, dotted, ok := valueKey(keys, key)
	if !ok {
		return "the table " + tableHeader(dotted)
	}
	takes, _ := k.Kind.words()
	return takes
}

// tableHeader spells the header of a table: every one is written once but the
// user config's [[board]].
func tableHeader(name string) string {
	if name == boardTable {
		return "[[" + name + "]]"
	}
	return "[" + name + "]"
}

// valueKey finds the config key that key names or runs through: go-toml reports
// `[lanes.order.x]` whole, and what is wrong there is lanes.order. ok is false
// for a table, and dotted is then the whole of key.
func valueKey(keys []Key, key []string) (k Key, name, dotted string, ok bool) {
	for i := range key {
		dotted = strings.Join(key[:i+1], ".")
		if k, name, ok = ResolveKey(keys, dotted); ok {
			break
		}
	}
	return k, name, dotted, ok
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

// malformed words the error of a document that is not TOML. A syntax error from
// go-toml carries no key. An error that carries one is about a key or table
// defined twice, and the operator has to choose between the two.
func malformed(data []byte, path string, err error) error {
	var de *toml.DecodeError
	if !errors.As(err, &de) || len(de.Key()) == 0 {
		return atLine(path, err)
	}
	row, _ := de.Position()
	lines := strings.Split(string(data), "\n")
	at := row - 1
	if name, many, ok := headerName(lines[at]); ok {
		for first := range at {
			if n, firstMany, ok := headerName(lines[first]); ok && n == name {
				if firstMany != many {
					return twoShapes(path, lines, name, first, at, firstMany)
				}
				return tableTwice(path, err, lines[at])
			}
		}
		return fmt.Errorf("%w; keep one of the two", atLine(path, err))
	}
	// The first of the two is looked for in the block the second stands in. One
	// written elsewhere or inside an inline table goes unnamed.
	start := at
	for start >= 0 && !strings.HasPrefix(strings.TrimSpace(lines[start]), "[") {
		start--
	}
	if first, ok := findKeyLine(lines, start, at, strings.Join(de.Key(), ".")); ok {
		return fmt.Errorf("%w on line %d; keep one of the two", atLine(path, err), first+1)
	}
	return fmt.Errorf("%w; keep one of the two", atLine(path, err))
}

// tableTwice words the error of a second header for one table.
func tableTwice(path string, err error, header string) error {
	return fmt.Errorf("%w — a table defined twice cannot be salvaged; merge the two %s sections", atLine(path, err), strings.TrimSpace(header))
}

// twoShapes words the error of two headers for name, one a table and the other
// an array of tables, on lines a and b (0-based, a first; aMany is a's shape).
// The error is put on the header of the wrong shape, wherever it stands: go-toml
// stops at the second, and its text says what the first made of the name.
func twoShapes(path string, lines []string, name string, a, b int, aMany bool) error {
	want := tableHeader(name)
	wantMany := want != "["+name+"]"
	wrong, right := b, a
	if aMany != wantMany {
		wrong, right = a, b
	}
	header := trimComment(strings.TrimSpace(lines[wrong]))
	if wantMany {
		return fmt.Errorf("%s:%d: %s is one table, but %s is an array of tables; write %s", path, wrong+1, header, name, want)
	}
	return fmt.Errorf("%s:%d: %s is an array of tables, but %s is one table; move its keys under %s on line %d", path, wrong+1, header, name, want, right+1)
}

// atLine words an error that stops a document the way the warnings are worded,
// "path:line: ...". Only a *toml.DecodeError knows its line, and its own text
// leaves it out; any other error names the path alone.
func atLine(path string, err error) error {
	var de *toml.DecodeError
	if !errors.As(err, &de) {
		return fmt.Errorf("%s: %w", path, err)
	}
	row, _ := de.Position()
	return fmt.Errorf("%s:%d: %w", path, row, err)
}

// decodeStrict decodes data into v with unknown keys DISALLOWED, then converts
// the unknown-key hits back into clamp warnings ("path:line: unknown key ...")
// and reports every other decode failure as the error it is. On a pure
// unknown-key miss v is still fully populated — go-toml collects the misses and
// finishes the decode — so the caller can proceed exactly as if the keys were
// absent, which is what clamp-don't-reject promises.
func decodeStrict(data []byte, v any, path string) ([]string, error) {
	work := exactKeys(data, reflect.TypeOf(v).Elem())
	if !bytes.Equal(work, data) {
		// A rename can make TOML of a document that is not: [board] beside
		// [[board]] is one name twice, and renamed it is two names.
		if err := toml.Unmarshal(data, &struct{}{}); err != nil {
			return nil, err
		}
	}
	dec := toml.NewDecoder(bytes.NewReader(work))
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
		key, exact := asWritten(e.Key())
		w := fmt.Sprintf("%s:%d: unknown key %q; ignored", path, row, key)
		if exact != key {
			w += fmt.Sprintf(" (keys are case-sensitive: write %s)", exact)
		}
		warn = append(warn, w)
	}
	return warn, nil
}

// fromRaw applies the clamp-don't-reject policy, collecting a warning for every
// value it had to correct. mistyped are the keys decodeSalvaging blanked, whose
// warnings it has already worded.
func fromRaw(r raw, mistyped []string) (*Config, []string, error) {
	c := Default()
	var warn []string
	var errs []int // the warnings lint reports as errors (Config.Errors), by index

	if len(r.Lanes.Order) > 0 {
		c.Lanes = slices.DeleteFunc(dedupeNonEmpty(r.Lanes.Order), func(l string) bool {
			if !strings.Contains(l, ",") {
				return false
			}
			errs = append(errs, len(warn))
			warn = append(warn, commaLane("lanes.order", l)+"; ignored")
			return true
		})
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
	// done lane: lanes.done, else "done". One the order does not have, written
	// or not, is no done lane at all: a stand-in ("done" if the order has it,
	// else its last lane) keeps reads going, and every close and archive is
	// refused (DoneLaneMissing). The unset one closed into the last lane once,
	// and the init template's last lane is bin.
	done, unnamed := defaultDoneLane, ""
	switch {
	case slices.Contains(mistyped, "lanes.done"):
		unnamed = "of the wrong type"
	case r.Lanes.Done == nil:
		unnamed = "unset"
	case *r.Lanes.Done == "":
		unnamed = "empty"
	default:
		done = *r.Lanes.Done
	}
	c.DoneLane = done
	if !slices.Contains(c.Lanes, done) {
		c.DoneLane = defaultDoneLane
		if !slices.Contains(c.Lanes, c.DoneLane) {
			c.DoneLane = c.Lanes[len(c.Lanes)-1]
		}
		c.DoneLaneMissing, c.DoneLaneUnnamed = done, unnamed
		said := fmt.Sprintf("lanes.done %q is", done)
		if unnamed != "" {
			said = fmt.Sprintf("lanes.done is %s, and its default %q is", unnamed, done)
		}
		errs = append(errs, len(warn))
		warn = append(warn, fmt.Sprintf("%s not in lanes.order, so the board has no done lane: a write that closes or archives a task is refused, and reads take %q for it", said, c.DoneLane))
	}

	if r.Lanes.Terminal != nil {
		var keep []string
		for _, l := range r.Lanes.Terminal {
			if slices.Contains(c.Lanes, l) {
				keep = append(keep, l)
			} else {
				warn = append(warn, fmt.Sprintf("lanes.terminal entry %q is not in lanes.order; ignored", l))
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

	// [epic.lanes]: all or nothing, unlike every table around it.
	epicLanes, epicWarn, broken := resolveEpicLanes(r.Epic.Lanes, slices.DeleteFunc(slices.Clone(mistyped), func(k string) bool { return !isEpicLanesKey(k) }))
	c.EpicLanes, c.EpicLanesBroken = epicLanes, broken
	for _, w := range epicWarn {
		if strings.Contains(w, commaClause) {
			errs = append(errs, len(warn))
		}
		warn = append(warn, w)
	}

	// [epic].max_active_per_repo: 0 is an answer (no limit), as in the "days"
	// knobs. A negative one clamps to 1, not to the default: whoever wrote it
	// wanted the limit low.
	if r.Epic.MaxActivePerRepo != nil {
		if *r.Epic.MaxActivePerRepo < 0 {
			warn = append(warn, fmt.Sprintf("epic.max_active_per_repo %d < 0; using 1 (0 is no limit)", *r.Epic.MaxActivePerRepo))
			c.EpicMaxActivePerRepo = 1
		} else {
			c.EpicMaxActivePerRepo = *r.Epic.MaxActivePerRepo
		}
	}

	// [epic].ignore_task_lanes: the task lanes whose members take no repo slot
	// for their epic.
	c.EpicIgnoreTaskLanes = laneSet(r.Epic.IgnoreTaskLanes, defaultEpicIgnoreTaskLanes, c.Lanes, "epic.ignore_task_lanes", &warn)

	// [epic].dropped_task_lanes: the parked lanes whose members the epic does not
	// count at all. A done task is finished, and an open one is still to do:
	// leaving either out would call an epic done that is not, or hide what was.
	if r.Epic.DroppedTaskLanes != nil {
		c.EpicDroppedTaskLanes = parkedLaneSet(r.Epic.DroppedTaskLanes, c, "epic.dropped_task_lanes",
			"a finished task counts as done", "a task there is still to do", &warn)
	} else {
		c.EpicDroppedTaskLanes = defaultDroppedTaskLanes(c)
	}

	// [due].ignore_lanes: the lanes where a due date raises no signal.
	c.DueIgnoreLanes = laneSet(r.Due.IgnoreLanes, defaultDueIgnoreLanes, c.Lanes, "due.ignore_lanes", &warn)

	// [start].ignore_lanes: the lanes where a start date holds nothing back.
	c.StartIgnoreLanes = laneSet(r.Start.IgnoreLanes, defaultStartIgnoreLanes, c.Lanes, "start.ignore_lanes", &warn)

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
				warn = append(warn, fmt.Sprintf("next.lanes entry %q is not in lanes.order; ignored", l))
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

	c.PriorityStep = clampPriority(r.Priority.Step, defaultPriorityStep, "priority.step", &warn)
	c.PriorityDefault = clampPriority(r.Priority.Default, defaultPriorityDefault, "priority.default", &warn)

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
	// RevisitWatchLanes says for what). Kept to the parked lanes so each entry
	// names a lane whose tasks would otherwise be skipped: an open lane is read
	// already, and a closed task has nothing left to wait for.
	if len(r.Revisit.WatchLanes) > 0 {
		c.RevisitWatchLanes = parkedLaneSet(r.Revisit.WatchLanes, c, "revisit.watch_lanes",
			"a closed task is never revisited", "revisit already reads it", &warn)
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

	// [lint].stale_inbox_days: a "days" knob like revisit.stale_days — 0 (the
	// default) keeps the check off; only a negative value clamps.
	if r.Lint.StaleInboxDays != nil {
		if *r.Lint.StaleInboxDays < 0 {
			warn = append(warn, fmt.Sprintf("lint.stale_inbox_days %d < 0; disabling (0)", *r.Lint.StaleInboxDays))
		} else {
			c.LintStaleInboxDays = *r.Lint.StaleInboxDays
		}
	}

	// [lint].epic_required: a switch; unset or false keeps epic-required off.
	if r.Lint.EpicRequired != nil {
		c.LintEpicRequired = *r.Lint.EpicRequired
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

	c.MetaKeys = metaKeys(r.Meta, &warn)

	for _, i := range errs {
		c.Errors = append(c.Errors, warn[i])
	}
	c.compile()
	return c, warn, nil
}

// MetaKeyDefinable reports whether a [meta.<key>] table can define name: a
// name `--meta key=value` cannot spell (empty, or holding "=" or ".") is
// ignored. Layout v13 took any key on an epic, so a board can still hold one.
func MetaKeyDefinable(name string) bool { return name != "" && !strings.ContainsAny(name, "=.") }

// metaKeys reads the [meta.<key>] tables. A key none can define
// (MetaKeyDefinable) and a type that is not a JSON type are warned about, and
// the key is left undefined: a write of it is then refused, and a value
// already on the board reads as it is. nil when the board defines none.
func metaKeys(written map[string]rawMetaKey, warn *[]string) map[string]MetaKey {
	var keys map[string]MetaKey
	for _, name := range slices.Sorted(maps.Keys(written)) {
		d := written[name]
		if !MetaKeyDefinable(name) {
			*warn = append(*warn, fmt.Sprintf("meta key %q cannot be written as --meta key=value (it is empty, or holds \"=\" or \".\"); ignored", name))
			continue
		}
		typ := MetaString
		if d.Type != nil {
			typ = strings.TrimSpace(*d.Type)
			if !slices.Contains(MetaTypes(), typ) {
				*warn = append(*warn, fmt.Sprintf("meta.%s.type %q is not a JSON type (%s); the key is ignored, as if it were not defined",
					name, *d.Type, strings.Join(MetaTypes(), "|")))
				continue
			}
		}
		if keys == nil {
			keys = map[string]MetaKey{}
		}
		keys[name] = MetaKey{Type: typ, Description: d.Description}
	}
	return keys
}

// laneSet reads a key that lists task lanes, kept to the lanes the board has
// (as [lanes].terminal is). A list the file writes is taken as written, an
// empty one included — it is an answer, "no lane" — and an entry that is not a
// lane is dropped with a warning; that is why the test is on nil, not on
// length. An absent key takes its defaults, and a default the board does not
// have is dropped without a word: the board never named it.
func laneSet(written, defaults, lanes []string, key string, warn *[]string) map[string]bool {
	var keep []string
	for _, l := range written {
		if slices.Contains(lanes, l) {
			keep = append(keep, l)
		} else {
			*warn = append(*warn, fmt.Sprintf("%s entry %q is not in lanes.order; ignored", key, l))
		}
	}
	if written == nil {
		for _, l := range defaults {
			if slices.Contains(lanes, l) {
				keep = append(keep, l)
			}
		}
	}
	return setOf(keep)
}

// parkedLaneSet keeps the written entries that name a PARKED lane — terminal,
// and not the done lane — and warns about each of the others. whyNotDone and
// whyNotOpen are the reasons key's entries cannot be the done lane or an open
// one. c's lanes, done lane and terminal set must be settled.
func parkedLaneSet(written []string, c *Config, key, whyNotDone, whyNotOpen string, warn *[]string) map[string]bool {
	var keep []string
	for _, l := range written {
		switch {
		case !slices.Contains(c.Lanes, l):
			*warn = append(*warn, fmt.Sprintf("%s entry %q is not in lanes.order; ignored", key, l))
		case l == c.DoneLane:
			*warn = append(*warn, fmt.Sprintf("%s entry %q is the done lane (%s); ignored", key, l, whyNotDone))
		case !c.Terminal[l]:
			*warn = append(*warn, fmt.Sprintf("%s entry %q is not a terminal lane (%s); ignored", key, l, whyNotOpen))
		default:
			keep = append(keep, l)
		}
	}
	return setOf(keep)
}

// commaClause is why a lane name may not hold a comma: --lane, `ls -q
// lane:a,b` and `config set` split a list at it, so the lane cannot be named.
const commaClause = "holds a comma, and a lane argument reads it as two lanes"

// commaLane words the mistake of a lane named with a comma in the list key.
func commaLane(key, lane string) string {
	return fmt.Sprintf("%s entry %q %s", key, lane, commaClause)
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

func clampPriority(v *int, fallback int, key string, warn *[]string) int {
	if v != nil && *v > MaxPriority {
		*warn = append(*warn, fmt.Sprintf("%s %d must be <= %d; using %d", key, *v, MaxPriority, fallback))
		return fallback
	}
	return clampPositive(v, fallback, key, warn)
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
