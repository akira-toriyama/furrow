package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestLintArchiveDoneParsing pins t-0051: [lint].archive_done parses, defaults to
// 0 (disabled), and a negative value clamps to 0 with a warning.
func TestLintArchiveDoneParsing(t *testing.T) {
	cfg, _, err := Load(writeTOML(t, "[lint]\narchive_done = 25\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LintArchiveDone != 25 {
		t.Errorf("archive_done = %d, want 25", cfg.LintArchiveDone)
	}
	if Default().LintArchiveDone != 0 {
		t.Errorf("default archive_done should be 0 (disabled), got %d", Default().LintArchiveDone)
	}
	cfg, warn, _ := Load(writeTOML(t, "[lint]\narchive_done = -3\n"))
	if cfg.LintArchiveDone != 0 {
		t.Errorf("a negative archive_done should clamp to 0, got %d", cfg.LintArchiveDone)
	}
	if len(warn) == 0 {
		t.Error("a negative archive_done should warn")
	}
}

func writeTOML(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// mode is the MODE axis: absent -> "shared" (the default), either literal
// parses without a warning, and anything else clamps back to the default WITH
// one — the clamp-don't-reject read policy. The retired `standalone` bool is
// now just an unknown key: carried, never honoured, and reported by lint.
func TestModeParsing(t *testing.T) {
	if c, _, err := Load(writeTOML(t, "")); err != nil {
		t.Fatal(err)
	} else if c.Mode != ModeShared {
		t.Errorf("absent mode must default to %q, got %q", ModeShared, c.Mode)
	}

	c, warn, err := Load(writeTOML(t, "mode = \"standalone\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != ModeStandalone {
		t.Errorf("mode = \"standalone\" must parse as %q, got %q", ModeStandalone, c.Mode)
	}
	if len(warn) != 0 {
		t.Errorf("a valid mode must not warn: %v", warn)
	}

	if c, warn, _ := Load(writeTOML(t, "mode = \"shared\"\n")); c.Mode != ModeShared || len(warn) != 0 {
		t.Errorf("mode = \"shared\" must parse cleanly, got %q warn=%v", c.Mode, warn)
	}

	// An unrecognized value must not stick: it clamps to the default and says so,
	// which is also what makes `furrow config set mode <junk>` an exit 2 (the
	// writer refuses any value the reader would clamp away).
	c, warn, err = Load(writeTOML(t, "mode = \"hosted\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != ModeShared {
		t.Errorf("an unknown mode must clamp to %q, got %q", ModeShared, c.Mode)
	}
	if len(warn) != 1 || !strings.Contains(warn[0], "hosted") {
		t.Errorf("an unknown mode must warn and name the value: %v", warn)
	}

	// An explicitly EMPTY mode is a bad value, not an absent key. raw.Mode is a
	// pointer for exactly this: with a plain string the two are one zero value,
	// `mode = ""` would read as "unset" in silence, and `furrow config set mode
	// ""` would pass the strict writer — whose guard refuses only what the reader
	// warns about. Nothing else detects this spelling.
	c, warn, err = Load(writeTOML(t, "mode = \"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != ModeShared {
		t.Errorf("an empty mode must clamp to %q, got %q", ModeShared, c.Mode)
	}
	if len(warn) != 1 {
		t.Errorf("an empty mode must warn exactly once: %v", warn)
	}

	// The retired bool is not silently honoured in either direction.
	if c, _, _ := Load(writeTOML(t, "standalone = true\n")); c.Mode != ModeShared {
		t.Errorf("the retired `standalone` key must not set the mode, got %q", c.Mode)
	}
}

// default_repo is the board's own scope declaration. This layer carries it
// VERBATIM (minus surrounding space) and never judges the shape — config is
// core-free, so "is this owner/repo?" is app.applyBoardScope's call, exactly as
// [lint].ignore_codes defers the lint-code vocabulary. So: no warning here, ever.
func TestDefaultRepoParsing(t *testing.T) {
	if c, _, err := Load(writeTOML(t, "")); err != nil {
		t.Fatal(err)
	} else if c.DefaultRepo != "" {
		t.Errorf("absent default_repo = %q, want empty (no scope declared)", c.DefaultRepo)
	}

	c, warn, err := Load(writeTOML(t, "default_repo = \"  me/app  \"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.DefaultRepo != "me/app" {
		t.Errorf("default_repo = %q, want the trimmed literal", c.DefaultRepo)
	}
	if len(warn) != 0 {
		t.Errorf("config never warns about default_repo — the app layer clamps it: %v", warn)
	}

	// Even a value the app will refuse passes through untouched here.
	if c, warn, _ := Load(writeTOML(t, "default_repo = \"auto\"\n")); c.DefaultRepo != "auto" || len(warn) != 0 {
		t.Errorf("default_repo/warn = %q/%v, want %q carried verbatim with no warning", c.DefaultRepo, warn, "auto")
	}

	// A bare key AFTER a table belongs to that table — the TOML rule the template
	// puts both top-level switches above [lanes] for. Pinned so the docs can
	// promise it. Strict decode turns the swallowed key into a WARNING (it is
	// lanes.default_repo, which the parser does not know) — the silent vanish
	// this used to pin is exactly what the warning now prevents.
	c2, warn2, _ := Load(writeTOML(t, "[lanes]\ndefault = \"inbox\"\ndefault_repo = \"me/app\"\n"))
	if c2.DefaultRepo != "" {
		t.Errorf("default_repo = %q after [lanes]; a bare key under a table is lanes.default_repo, not top-level", c2.DefaultRepo)
	}
	if len(warn2) != 1 || !strings.Contains(warn2[0], "lanes.default_repo") {
		t.Errorf("the swallowed key should warn as unknown lanes.default_repo, got %v", warn2)
	}
}

func TestLoadMissingIsDefault(t *testing.T) {
	c, warn, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(warn) != 0 {
		t.Errorf("missing file should warn nothing, got %v", warn)
	}
	if c.DefaultLane != "inbox" || c.PriorityStep != 10 || c.IDPrefix != "t-" {
		t.Errorf("missing file did not yield defaults: %+v", c)
	}
}

func TestLoadValid(t *testing.T) {
	p := writeTOML(t, `
[lanes]
order = ["todo", "doing", "done"]
default = "todo"
done = "done"
terminal = ["done"]

[priority]
step = 5
default = 50

[ids]
prefix = "F-"
width = 3
`)
	c, warn, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(warn) != 0 {
		t.Errorf("valid config warned: %v", warn)
	}
	if len(c.Lanes) != 3 || c.Lanes[1] != "doing" {
		t.Errorf("lanes = %v", c.Lanes)
	}
	if c.DefaultLane != "todo" || c.DoneLane != "done" || !c.IsTerminal("done") {
		t.Errorf("lane config wrong: %+v", c)
	}
	if c.PriorityStep != 5 || c.PriorityDefault != 50 {
		t.Errorf("priority wrong: %+v", c)
	}
	if c.IDPrefix != "F-" || c.IDWidth != 3 {
		t.Errorf("ids wrong: %+v", c)
	}
	if !c.IDPattern().MatchString("F-007") || c.IDPattern().MatchString("t-007") {
		t.Errorf("id pattern wrong for prefix %q", c.IDPrefix)
	}
}

func TestIDPatternAcceptsLegacyAndRandom(t *testing.T) {
	c, _, _ := Load(filepath.Join(t.TempDir(), "absent.toml")) // default prefix "t-"
	re := c.IDPattern()
	for _, ok := range []string{"t-0042", "t-0001", "t-k3m9p"} { // legacy numeric + new random
		if !re.MatchString(ok) {
			t.Errorf("%q should match the id pattern", ok)
		}
	}
	for _, bad := range []string{"t-K3M9P", "x-0042", "t-", "t-ab cd"} {
		if re.MatchString(bad) {
			t.Errorf("%q should NOT match the id pattern", bad)
		}
	}
}

func TestNextLanes(t *testing.T) {
	c, _, _ := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if !c.IsNextLane("ready") || !c.IsNextLane("in-progress") {
		t.Errorf("default next lanes should be ready+in-progress, got %v", c.NextLanes)
	}
	if c.IsNextLane("inbox") || c.IsNextLane("backlog") {
		t.Errorf("default next lanes must exclude inbox/backlog, got %v", c.NextLanes)
	}

	p := writeTOML(t, `
[lanes]
order = ["inbox", "ready", "done"]
[next]
lanes = ["ready", "ghost"]
`)
	c, warn, _ := Load(p)
	if len(c.NextLanes) != 1 || c.NextLanes[0] != "ready" {
		t.Errorf("next.lanes should keep only real lanes, got %v", c.NextLanes)
	}
	if !anyHas(warn, "ghost") {
		t.Errorf("expected a warning about the bogus next lane, got %v", warn)
	}

	p2 := writeTOML(t, `
[lanes]
order = ["todo", "doing", "done"]
terminal = ["done"]
`)
	c2, _, _ := Load(p2)
	if !c2.IsNextLane("todo") || !c2.IsNextLane("doing") || c2.IsNextLane("done") {
		t.Errorf("custom-scheme next fallback should be all non-terminal lanes, got %v", c2.NextLanes)
	}
}

func TestWaitingLaneDefault(t *testing.T) {
	c := Default()
	if !c.IsLane("waiting") {
		t.Fatal("default config should include a waiting lane")
	}
	if !c.IsTerminal("waiting") {
		t.Error("waiting should be terminal (excluded from next, parked not done)")
	}
	if c.IsNextLane("waiting") {
		t.Error("waiting must not be a next-lane")
	}
	inProg, _ := c.LaneRank("in-progress")
	wait, _ := c.LaneRank("waiting")
	done, _ := c.LaneRank("done")
	if inProg >= wait || wait >= done {
		t.Errorf("waiting should sort between in-progress and done, got %d/%d/%d", inProg, wait, done)
	}
	// adding it must not change the default next set.
	if !c.IsNextLane("ready") || !c.IsNextLane("in-progress") {
		t.Error("default next should remain ready + in-progress")
	}
}

func anyHas(ss []string, sub string) bool {
	for _, s := range ss {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// [lint].epic_required is a switch, off unless the board sets it. The two
// marker lists v11 removed are unknown keys now: they clamp with a warning
// that names them instead of switching anything on.
func TestLintEpicRequired(t *testing.T) {
	c, _, _ := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if c.LintEpicRequired {
		t.Error("lint.epic_required should default to false")
	}
	p := writeTOML(t, "[lint]\nepic_required = true\ntitle_scope_markers = [\"only:\"]\nprovenance_markers = [\"Source:\"]\n")
	c, warn, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !c.LintEpicRequired {
		t.Error("lint.epic_required = true should parse as true")
	}
	joined := strings.Join(warn, "\n")
	for _, gone := range []string{"title_scope_markers", "provenance_markers"} {
		if !strings.Contains(joined, gone) {
			t.Errorf("no warning names the removed key %s: %v", gone, warn)
		}
	}
}

func TestClampDontReject(t *testing.T) {
	p := writeTOML(t, `
[lanes]
order = ["a", "b"]
default = "ghost"          # not in order -> clamp to a + warn
terminal = ["b", "ghost"]  # ghost dropped + warn

[priority]
step = 0                   # invalid -> default + warn

[ids]
width = -2                 # invalid -> default + warn
unknown_key = 42           # unknown -> ignored + warn, no error
`)
	c, warn, err := Load(p)
	if err != nil {
		t.Fatalf("clampable config must not error: %v", err)
	}
	if c.DefaultLane != "a" {
		t.Errorf("default lane should clamp to first lane, got %q", c.DefaultLane)
	}
	if c.IsTerminal("ghost") || !c.IsTerminal("b") {
		t.Errorf("terminal should drop ghost, keep b: %+v", c.Terminal)
	}
	if c.PriorityStep != defaultPriorityStep || c.IDWidth != defaultIDWidth {
		t.Errorf("invalid numerics should clamp: step=%d width=%d", c.PriorityStep, c.IDWidth)
	}
	if len(warn) < 4 {
		t.Errorf("expected >=4 clamp warnings, got %d: %v", len(warn), warn)
	}
}

// TestUnknownKeyWarnsWithLine pins the strict-decode half of clamp-don't-reject:
// a key the parser does not know — a typo'd section, a retired key, a stray
// top-level name — is IGNORED (never an error) and WARNED about, naming the
// file, the line, and the full dotted key. This is what makes the template's
// "`furrow lint` reports what it clamped" true: lenient decode made an ignored
// key invisible, so a `[lanse]` typo silently reset the whole lane vocabulary.
func TestUnknownKeyWarnsWithLine(t *testing.T) {
	p := writeTOML(t, `[lanse]
order = ["a"]

[ids]
prefix = "t-"

[ui]
theme = "auto"
`)
	c, warn, err := Load(p)
	if err != nil {
		t.Fatalf("unknown keys must not error: %v", err)
	}
	if len(c.Lanes) != len(defaultLanes) {
		t.Errorf("lanes should be the defaults (the [lanse] typo is ignored), got %v", c.Lanes)
	}
	if c.IDPrefix != "t-" {
		t.Errorf("known keys must survive alongside unknown ones, got prefix %q", c.IDPrefix)
	}
	joined := strings.Join(warn, "\n")
	// An unknown TABLE is reported once by its name ([ui] -> "ui", the retired
	// section this rework deleted); an unknown key inside a KNOWN table is
	// reported with its dotted path (see TestClampDontReject's ids.unknown_key).
	for _, want := range []string{`"lanse"`, `"ui"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings should name unknown key %s, got %v", want, warn)
		}
	}
	// Line numbers: the file path and a line make the warning actionable.
	if !strings.Contains(joined, p+":1:") {
		t.Errorf("warnings should carry file:line (want %s:1: for [lanse]), got %v", p, warn)
	}
}

func TestMalformedIsError(t *testing.T) {
	p := writeTOML(t, "this is = = not toml [[[")
	if _, _, err := Load(p); err == nil {
		t.Error("malformed TOML should error")
	}
}

// go-toml keeps the line out of its own error text, and the config.toml that
// `furrow init` writes runs to some two hundred lines (t-znx3).
func TestMalformedErrorNamesItsLine(t *testing.T) {
	for name, c := range map[string]struct {
		doc  string
		line int
	}{
		"a syntax error": {"[lanes]\n\ndefault = = 3\n", 3},
		// Alone, the wrong type on line 2 is a warning: line 4 stops the file.
		"a syntax error below a wrong-typed value": {"[priority]\nstep = \"10\"\n\n[ids\nwidth = 7\n", 4},
		"a table defined twice":                    {"[due]\n\n[lanes]\n\n[due]\n", 5},
	} {
		t.Run(name, func(t *testing.T) {
			p := writeTOML(t, c.doc)
			_, _, err := Load(p)
			if err == nil {
				t.Fatal("want an error")
			}
			if want := fmt.Sprintf("%s:%d: toml: ", p, c.line); !strings.HasPrefix(err.Error(), want) {
				t.Errorf("error = %q, want it to start with %q", err, want)
			}
			// None of these offers two values to choose between.
			if strings.Contains(err.Error(), "keep one") {
				t.Errorf("error = %q asks for a choice that is not there", err)
			}
		})
	}
}

// t-z36a: a wrong-typed VALUE follows clamp-don't-reject exactly like an
// unknown key — the key falls back to its default with a file:line warning,
// everything else keeps its written value, and go-toml's struct-tag prose
// never reaches the user. Only malformed TOML stays fatal.
func TestLoadBytesSalvagesWrongTypedKeys(t *testing.T) {
	doc := []byte("[priority]\nstep = \"10\"\ndefault = 300\n\n[ids]\nwidth = 7\n")
	c, warn, err := LoadBytes(doc, "config.toml")
	if err != nil {
		t.Fatalf("a wrong-typed value must not be fatal: %v", err)
	}
	if c.PriorityStep != Default().PriorityStep {
		t.Errorf("the bad key must fall back to its default, got %d", c.PriorityStep)
	}
	if c.PriorityDefault != 300 || c.IDWidth != 7 {
		t.Errorf("healthy keys must keep their written values, got default=%d width=%d", c.PriorityDefault, c.IDWidth)
	}
	found := false
	for _, w := range warn {
		if strings.Contains(w, "config.toml:2:") && strings.Contains(w, `"priority.step"`) {
			found = true
			if strings.Contains(w, "toml:\"") || strings.Contains(w, "struct field") {
				t.Errorf("struct internals must not leak into the warning: %q", w)
			}
		}
	}
	if !found {
		t.Errorf("want a file:line warning naming priority.step, got %v", warn)
	}

	doc = []byte("[priority]\nstep = \"10\"\n\n[ids]\nwidth = \"seven\"\n")
	_, warn, err = LoadBytes(doc, "config.toml")
	if err != nil {
		t.Fatalf("two wrong-typed values must not be fatal: %v", err)
	}
	var hits int
	for _, w := range warn {
		if strings.Contains(w, ":2:") && strings.Contains(w, "priority.step") {
			hits++
		}
		if strings.Contains(w, ":5:") && strings.Contains(w, "ids.width") {
			hits++
		}
	}
	if hits != 2 {
		t.Errorf("both keys must warn on their original lines, got %v", warn)
	}

	// Malformed TOML is not a type error: still fatal.
	if _, _, err := LoadBytes([]byte("[priority\nstep = 10\n"), "config.toml"); err == nil {
		t.Error("malformed TOML must stay a hard error")
	}
}

// One wrong-typed value is one warning. A decode that fails has already
// allocated the pointer of the value it refused, and the next pass kept it:
// `mode = 3` also warned that `mode ""` is not a mode.
func TestSalvageKeepsNothingOfTheFailedDecode(t *testing.T) {
	c, warn, err := LoadBytes([]byte("mode = 3\n"), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(warn) != 1 || !strings.Contains(warn[0], `key "mode" has the wrong type`) || c.Mode != ModeShared {
		t.Errorf("mode = %q, warnings = %q; want the default and the wrong type alone", c.Mode, warn)
	}
}

// A table defined twice is malformed TOML and stays fatal. The salvaging
// decoder used to blank the second header line as if it were a wrong-typed
// key: the keys under it then fell into whatever table stood above, so a
// stray second `[lanes]` at the end of the template had its `default = "nope"`
// read as a key of the table above it, while the warning blamed a key path
// that does not exist (t-ge22).
func TestDuplicateTableIsFatal(t *testing.T) {
	doc := "[lanes]\ndefault = \"inbox\"\n\n[next]\nlanes = [\"inbox\"]\n\n[lanes]\ndefault = \"nope\"\n"
	c, warn, err := LoadBytes([]byte(doc), "config.toml")
	if err == nil {
		t.Fatalf("a duplicate [lanes] must be a hard error, got config %+v warnings %q", c, warn)
	}
	if !strings.Contains(err.Error(), ":7:") || !strings.Contains(err.Error(), "[lanes]") || !strings.Contains(err.Error(), "twice") {
		t.Errorf("the error must name the line and the table: %v", err)
	}
}

// A key defined twice is malformed TOML too. The salvaging decoder used to blank
// the second line and warn that a well-typed value had the wrong type, "using
// the default", while the first line's value was the one in force (t-bq6n).
func TestDuplicateKeyIsFatal(t *testing.T) {
	for name, c := range map[string]struct{ doc, want string }{
		"in a table": {
			"[priority]\nstep = 3\ndefault = 300\nstep = 5\n",
			"config.toml:4: toml: key step is already defined on line 2; keep one of the two",
		},
		"at the top level": {
			"mode = \"shared\"\n\"mode\" = \"standalone\"\n",
			"config.toml:2: toml: key mode is already defined on line 1; keep one of the two",
		},
		// The first line alone is a warning, and blanking it hid the second.
		"the first of the wrong type": {
			"[priority]\nstep = \"3\"\nstep = 5\n",
			"config.toml:3: toml: key step is already defined on line 2; keep one of the two",
		},
		// Line 2 is a warning, not what stops the file.
		"below a number past int64": {
			"[priority]\nstep = 99999999999999999999\n\n[ids]\nwidth = 7\nwidth = 8\n",
			"config.toml:6: toml: key width is already defined on line 5; keep one of the two",
		},
		// The step of another table is another key.
		"beside the same name in another table": {
			"[zzz]\nstep = 1\n\n[priority]\nstep = 3\nstep = 5\n",
			"config.toml:6: toml: key step is already defined on line 5; keep one of the two",
		},
		"inside an inline table": {
			"[epic]\nlanes = { inbox = \"open\", inbox = \"done\" }\n",
			"config.toml:2: toml: key inbox is already defined; keep one of the two",
		},
		"as a value and as a table": {
			"[epic]\nlanes = 3\n\n[epic.lanes]\n",
			"config.toml:4: toml: key lanes should be a table, not a value; keep one of the two",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, warn, err := LoadBytes([]byte(c.doc), "config.toml")
			if err == nil {
				t.Fatalf("want an error, got config %+v warnings %q", got, warn)
			}
			if err.Error() != c.want {
				t.Errorf("error = %q\nwant    %q", err, c.want)
			}
		})
	}
}

// What the salvage cannot blank stops the file, and the error has to do what the
// warning would: name the line and the key, and say what to write. These read "a
// table defined twice" about a table written once, or go-toml's text with the Go
// struct in it (t-dzja).
func TestWrongShapeSaysWhatToWrite(t *testing.T) {
	for name, c := range map[string]struct{ doc, want string }{
		"an array of tables for a table": {
			"[ids]\nwidth = 7\n\n[[epic]] # one\nmax_active_per_repo = 2\n",
			"config.toml:4: [[epic]] is an array of tables, but epic is one table; write [epic]",
		},
		// The error used to say "merge the two [[epic]] sections", of which there
		// is one.
		"an array of tables below the table": {
			"[epic]\nmax_active_per_repo = 2\n\n[[epic]]\nmax_active_per_repo = 3\n",
			"config.toml:4: [[epic]] is an array of tables, but epic is one table; move its keys under [epic] on line 1",
		},
		"an array of tables above the table": {
			"[[epic]]\nmax_active_per_repo = 3\n\n[epic] # two\nmax_active_per_repo = 2\n",
			"config.toml:1: [[epic]] is an array of tables, but epic is one table; move its keys under [epic] on line 4",
		},
		"an array of tables below a table inside a table": {
			"[epic.lanes]\norder = [\"a\"]\n[[epic.lanes]]\n",
			"config.toml:3: [[epic.lanes]] is an array of tables, but epic.lanes is one table; move its keys under [epic.lanes] on line 1",
		},
		"an array of tables for a table inside a table": {
			"[[lint.severity]]\nepic-stuck = \"warn\"\n",
			"config.toml:1: [[lint.severity]] is an array of tables, but lint.severity is one table; write [lint.severity]",
		},
		"a header for a list": {
			"[ids]\n\n[lanes.order]\n",
			`config.toml:3: [lanes.order] is a table header, but lanes.order takes a flat list of strings; write order = ["...", "..."] under [lanes]`,
		},
		"a header for an integer": {
			"[[priority.step]]\n",
			"config.toml:1: [[priority.step]] is a table header, but priority.step takes an integer; write step = N under [priority]",
		},
		"a header for a switch": {
			"[lint.epic_required]\n",
			"config.toml:1: [lint.epic_required] is a table header, but lint.epic_required takes true or false; write epic_required = true|false under [lint]",
		},
		"a header for a top-level key": {
			"[ids]\n\n[mode]\n",
			`config.toml:3: [mode] is a table header, but mode takes a string; write mode = "..." above the first table header`,
		},
		"a header for a key the board names": {
			"[lint.severity.epic-stuck]\n",
			`config.toml:1: [lint.severity.epic-stuck] is a table header, but lint.severity.epic-stuck takes a string; write epic-stuck = "..." under [lint.severity]`,
		},
		"a header that runs through a key": {
			"[priority.step.x]\ny = 1\n",
			"config.toml:1: [priority.step.x] is a table header, but priority.step takes an integer; write step = N under [priority]",
		},
		"a value whose first line cannot go alone": {
			"[priority]\nstep = \"10\"\ndefault = \"\"\"\nstep = \"x\"\n\"\"\"\n",
			`config.toml:3: key "priority.default" has the wrong type (default = """); write an integer`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, warn, err := LoadBytes([]byte(c.doc), "config.toml")
			if err == nil {
				t.Fatalf("want an error, got config %+v warnings %q", got, warn)
			}
			if err.Error() != c.want {
				t.Errorf("error = %q\nwant    %q", err, c.want)
			}
		})
	}
}

// An array inside an array is a wrong type like any other: its key falls back
// and the rest of the file is read. go-toml places it on line 1 wherever it
// stands, so one below line 1 used to stop the file while `[{a = 1}]` in its
// place only warned (t-v66x).
func TestArrayInAnArrayFallsBackLikeAnyWrongType(t *testing.T) {
	for name, c := range map[string]struct{ doc, warn string }{
		"on line 1": {
			"lanes.order = [[\"inbox\"], \"done\"]\n[priority]\nstep = 7\n",
			`config.toml:1: key "lanes.order" has the wrong type (lanes.order = [["inbox"], "done"]); using the default`,
		},
		"below a header on line 1": {
			"[lanes]\norder = [[\"inbox\"], \"done\"]\n\n[priority]\nstep = 7\n",
			`config.toml:2: key "lanes.order" has the wrong type (order = [["inbox"], "done"]); using the default`,
		},
		"above it, a comment and no newline at the end": {
			"# lanes\n[priority]\nstep = 7\n[next]\nlanes = [[\"ready\"]]",
			`config.toml:5: key "next.lanes" has the wrong type (lanes = [["ready"]]); using the default`,
		},
		"in lines of their own, with CRLF": {
			"[lanes]\r\norder = [\r\n  \"inbox\",\r\n  [\"done\"],\r\n]\r\n\r\n[priority]\r\nstep = 7\r\n",
			`config.toml:2: key "lanes.order" has the wrong type (order = [); using the default`,
		},
		"in the epic lanes": {
			"[priority]\nstep = 7\n\n[epic.lanes]\norder = [[\"active\"]]\n",
			`config.toml:5: key "epic.lanes.order" has the wrong type (order = [["active"]]); ` + epicLanesFallback,
		},
		"beside the same key in the other case": {
			"[lanes]\nOrder = [[\"x\"]]\norder = [[\"inbox\"]]\n[priority]\nstep = 7\n",
			`config.toml:3: key "lanes.order" has the wrong type (order = [["inbox"]]); using the default`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, warn, err := LoadBytes([]byte(c.doc), "config.toml")
			if err != nil {
				t.Fatal(err)
			}
			if len(warn) == 0 || warn[0] != c.warn {
				t.Errorf("warnings = %q\nwant      %q", warn, c.warn)
			}
			want := Default()
			want.PriorityStep = 7
			want.EpicLanesBroken = got.EpicLanesBroken
			if !reflect.DeepEqual(got, want) {
				t.Errorf("config = %+v\nwant the defaults and step 7: %+v", got, want)
			}
		})
	}

	// Each wrong type is its own warning, wherever the array stands among them.
	_, warn, err := LoadBytes([]byte("[priority]\nstep = \"10\"\n\n[lanes]\norder = [[\"inbox\"]]\n\n[ids]\nwidth = \"5\"\n"), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{":2: ", ":5: ", ":8: "} {
		if len(warn) != 3 || !strings.HasPrefix(warn[i], "config.toml"+line) {
			t.Fatalf("warnings = %q, want lines 2, 5 and 8", warn)
		}
	}
}

// An id prefix is a filename stem: one carrying a path separator (or anything
// outside the id alphabet) is clamped to the default with a warning, and the
// equal-prefix fallback lands on a prefix that actually differs (t-9e0x).
func TestIDPrefixesAreClampedToFilenameStems(t *testing.T) {
	c, warns, err := LoadBytes([]byte("[ids]\nprefix = \"../\"\nepic_prefix = \"e-\"\n"), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	if c.IDPrefix != defaultIDPrefix {
		t.Errorf("prefix ../ clamped to %q, want %q", c.IDPrefix, defaultIDPrefix)
	}
	if !strings.Contains(strings.Join(warns, "\n"), "ids.prefix") {
		t.Errorf("no warning for the clamped prefix: %v", warns)
	}
	c, warns, err = LoadBytes([]byte("[ids]\nprefix = \"e-\"\n"), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	if c.EpicIDPrefix == c.IDPrefix {
		t.Errorf("equal prefixes survived the fallback: task %q epic %q (%v)", c.IDPrefix, c.EpicIDPrefix, warns)
	}
}

// A wrong-typed ELEMENT of a multi-line array used to blank only its own
// line, so `order = [inbox, 1, done]` read as [inbox, done] while the warning
// claimed "using the default". The whole value span is blanked, and the
// warning names the key's own line.
func TestSalvageBlanksTheWholeValueSpan(t *testing.T) {
	doc := "[lanes]\norder = [\n  \"inbox\",\n  1,\n  \"done\",\n]\ndefault = \"inbox\"\n"
	c, warn, err := LoadBytes([]byte(doc), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.Lanes, ",") != strings.Join(defaultLanes, ",") {
		t.Errorf("lanes = %v; want the defaults, as the warning says", c.Lanes)
	}
	if len(warn) != 1 || !strings.HasPrefix(warn[0], "config.toml:2: key \"lanes.order\" has the wrong type") {
		t.Errorf("warnings = %v; want one naming lanes.order at its key line", warn)
	}
	if c.DefaultLane != "inbox" {
		t.Errorf("the keys after the span must still read: default = %q", c.DefaultLane)
	}
}

// Two reads of one file word their warnings in one order: the map-walked
// sections ([lint.severity], a salvaged [[board]] and the unknown tables
// beside it) are walked sorted.
func TestWarningsAreOrderedDeterministically(t *testing.T) {
	doc := "[lint.severity]\nz = \"loud\"\ny = \"loud\"\nx = \"loud\"\n"
	_, first, err := LoadBytes([]byte(doc), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 3 {
		t.Fatalf("warnings = %v; want 3", first)
	}
	for i := 0; i < 30; i++ {
		_, again, _ := LoadBytes([]byte(doc), "config.toml")
		if strings.Join(again, "|") != strings.Join(first, "|") {
			t.Fatalf("run %d ordered the warnings differently:\n%v\n%v", i, first, again)
		}
	}
	g := "[[board]]\npath = \"p\"\nscopes = [\"/s\"]\nzz = 1\nyy = 1\nxx = 1\nrepo = 1\n\n[zz]\nb = 1\n\n[yy]\na = 1\n"
	_, gfirst, err := LoadGlobalBytes([]byte(g), "user.toml")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		_, again, _ := LoadGlobalBytes([]byte(g), "user.toml")
		if strings.Join(again, "|") != strings.Join(gfirst, "|") {
			t.Fatalf("run %d ordered the user-config warnings differently:\n%v\n%v", i, gfirst, again)
		}
	}
}

// A table the user config does not know warns once on either decode path —
// the strict one, and the salvage a type error elsewhere in the file falls
// back to — and the [[board]] entry beside it still reads.
func TestUserConfigUnknownTableWarnsOnBothPaths(t *testing.T) {
	const entry = "[[board]]\npath = \"p\"\nscopes = [\"/s\"]\n"
	for name, doc := range map[string]string{
		"strict":  entry + "\n[nosuch]\nkey = \"v\"\n",
		"salvage": entry + "\n[nosuch]\nkey = \"v\"\n\n[[board]]\npath = 1\n",
	} {
		g, warn, err := LoadGlobalBytes([]byte(doc), "user.toml")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(g.Boards) != 1 || g.Boards[0].Path != "p" {
			t.Errorf("%s: boards = %+v; want the healthy entry", name, g.Boards)
		}
		n := 0
		for _, w := range warn {
			if strings.Contains(w, `unknown key "nosuch`) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s: warnings = %v; want one naming the unknown table", name, warn)
		}
	}
}

// A warning numbers a [[board]] by its place in the file. The clamp counted
// what the salvage had left, so two mistakes were both "[[board]] #1" (t-mh2d).
func TestUserConfigNumbersEntriesAsTheFileDoes(t *testing.T) {
	doc := "[[board]]\npath = 1\nscopes = [\"/s\"]\n\n[[board]]\nscopes = [\"/s\"]\n\n[[board]]\npath = \"p\"\nscopes = [\"/s\"]\n"
	g, warn, err := LoadGlobalBytes([]byte(doc), "user.toml")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`user.toml: [[board]] #1: key "path" has the wrong type; ignoring this board`,
		"user.toml: [[board]] #2 has no path; ignoring it",
	}
	if !slices.Equal(warn, want) {
		t.Errorf("warnings = %q, want %q", warn, want)
	}
	if len(g.Boards) != 1 || g.Boards[0].Entry != 3 {
		t.Errorf("boards = %+v, want the third entry, numbered 3", g.Boards)
	}
}

// The keys v11 removed are ordinary unknown keys now: a config that still
// carries one keeps working, and the warning names the file, the line and the
// key (a whole table by its header), so `furrow lint` (config-clamp) points
// at the line to delete. No reader
// knows the old spellings (t-sxf6).
func TestRemovedKeysWarnWithTheirLine(t *testing.T) {
	board := "[lanes]\ndefault = \"inbox\"\n\n[labels]\nrequired = true\n\n[alias]\ntriage = \"ls --lane inbox\"\n"
	c, warn, err := LoadBytes([]byte(board), "config.toml")
	if err != nil {
		t.Fatalf("a board config with removed keys must still load: %v", err)
	}
	if c.DefaultLane != "inbox" {
		t.Errorf("the keys beside the removed ones must still read: default = %q", c.DefaultLane)
	}
	for _, want := range []string{`config.toml:4: unknown key "labels"; ignored`, `config.toml:7: unknown key "alias"; ignored`} {
		if !slices.Contains(warn, want) {
			t.Errorf("warnings = %q, want %q among them", warn, want)
		}
	}

	user := "[[board]]\npath = \"/b/.furrow\"\nscopes = [\"/b\"]\nlabel = \"tracked\"\n"
	g, gwarn, err := LoadGlobalBytes([]byte(user), "user.toml")
	if err != nil || len(g.Boards) != 1 {
		t.Fatalf("a user config with a removed key must keep its board: %+v, %v", g, err)
	}
	if want := `user.toml:4: unknown key "board.label"; ignored`; !slices.Contains(gwarn, want) {
		t.Errorf("user-config warnings = %q, want %q among them", gwarn, want)
	}

	_, pwarn, err := LoadPointer(writePointer(t, "board = \"/abs/.furrow\"\ndefault_label = \"chord\"\n"))
	if err != nil || len(pwarn) != 1 || !strings.Contains(pwarn[0], `:2: unknown key "default_label"; ignored`) {
		t.Errorf("pointer warnings = %q (err %v), want the unknown key named with its line", pwarn, err)
	}
}

// A [priority] number is written to a task or added to one's, so it has the
// range a priority has; past it the read falls back to the default, as for 0.
func TestPriorityKeysHaveTheRangeOfAPriority(t *testing.T) {
	for _, c := range []struct {
		value string
		step  int
		def   int
		warns int
	}{
		{"1000000000", MaxPriority, MaxPriority, 0},
		{"1000000001", defaultPriorityStep, defaultPriorityDefault, 2},
		{"9223372036854775807", defaultPriorityStep, defaultPriorityDefault, 2},
	} {
		p := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(p, []byte("[priority]\nstep = "+c.value+"\ndefault = "+c.value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, warn, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.PriorityStep != c.step || cfg.PriorityDefault != c.def || len(warn) != c.warns {
			t.Errorf("%s: step %d, default %d, warnings %q; want %d, %d and %d warnings", c.value, cfg.PriorityStep, cfg.PriorityDefault, warn, c.step, c.def, c.warns)
		}
	}
}
