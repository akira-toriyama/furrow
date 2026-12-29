package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

// `config set` is strict where the reader is lenient: a value the reader would
// clamp away is refused BEFORE the write. default_repo is clamped by the APP
// layer (its shape check lives beside core.IsRepoShaped), and the regression
// guard compared only the config layer's warnings, so `config set default_repo
// notarepo` was exit 0, wrote the value, and the next read threw it away
// (t-ge22).
func TestConfigSetBoardRefusesADefaultRepoTheReaderWouldClamp(t *testing.T) {
	a := newFSApp(t)
	path := filepath.Join(a.Dir, "config.toml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"notarepo", "auto"} {
		_, err := a.ConfigSetBoard("default_repo", bad)
		fe := core.AsError(err)
		if fe == nil || fe.Code != core.CodeValidation {
			t.Fatalf("config set default_repo %q = %v, want exit 2", bad, err)
		}
		if !strings.Contains(fe.Msg, "default_repo") {
			t.Errorf("the refusal must name the clamp: %q", fe.Msg)
		}
		after, _ := os.ReadFile(path)
		if string(after) != string(before) {
			t.Fatalf("a refused set wrote the file")
		}
	}
	ed, err := a.ConfigSetBoard("default_repo", "o/r")
	if err != nil || len(ed.Changed) != 1 {
		t.Fatalf("a usable default_repo must be written: %v %+v", err, ed)
	}
	if strings.Contains(string(before), "\ndefault_repo = ") {
		t.Fatal("fixture: the template already carried default_repo")
	}
	after, _ := os.ReadFile(path)
	if !strings.Contains(string(after), "default_repo = \"o/r\"") {
		t.Errorf("default_repo not written: %s", after)
	}
	if entries, _ := os.ReadDir(a.Dir); len(entries) > 0 {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".tmp-") {
				t.Errorf("atomic write left a temp behind: %s", e.Name())
			}
		}
	}
}

// A config.toml saved with a byte-order mark opens, and a set edits the table on
// its first line and keeps the mark (t-9frn).
func TestConfigSetBoardOnAFileWithAByteOrderMark(t *testing.T) {
	a, path := boardWithConfig(t, "\uFEFF[priority]\nstep = 5\n")
	a, err := openAt(a.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Cfg.PriorityStep != 5 || len(a.Warnings) != 0 {
		t.Fatalf("step = %d, warnings %q; want 5 and none", a.Cfg.PriorityStep, a.Warnings)
	}
	if _, err := a.ConfigSetBoard("priority.step", "20"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "\uFEFF[priority]\nstep = 20\n" {
		t.Errorf("config.toml = %q, %v; want the one value changed", got, err)
	}
}

// A board with no config.toml is one with the defaults, and that is no warning.
func TestABoardWithNoConfigFileHasTheDefaults(t *testing.T) {
	a, path := boardWithConfig(t, "[priority]\nstep = 5\n")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	a, err := openAt(a.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Cfg, config.Default()) || len(a.Warnings) != 0 {
		t.Errorf("the config is %+v with the warnings %v, want the defaults and none", a.Cfg, a.Warnings)
	}
}

// boardWithConfig opens a board whose config.toml is exactly doc.
func boardWithConfig(t *testing.T, doc string) (a *App, path string) {
	t.Helper()
	a = newFSApp(t)
	path = filepath.Join(a.Dir, "config.toml")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return a, path
}

// A config.toml that is a link to a file of the board is read through and
// replaced by the file `config set` writes, as every file of the board is
// (fsstore.WriteFileIn). Written through, the edit would land in a file no
// furrow command names. The user's config.toml is the one that is written
// through its link (internal/cli: TestConfigSetUserStillWritesThroughALinkedUserConfig).
func TestConfigSetBoardReplacesALinkInsideTheBoard(t *testing.T) {
	a := newFSApp(t)
	const doc = "[priority]\nstep = 20\n"
	target := filepath.Join(a.Dir, "shared.toml")
	path := filepath.Join(a.Dir, "config.toml")
	if err := os.WriteFile(target, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("shared.toml", path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := a.ConfigSetBoard("priority.step", "30"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(path); err != nil {
		t.Fatal(err)
	} else if !fi.Mode().IsRegular() {
		t.Errorf("config.toml after the set has the mode %v, want a plain file", fi.Mode())
	}
	if got, _ := os.ReadFile(path); string(got) != "[priority]\nstep = 30\n" {
		t.Errorf("config.toml = %q, want the target's text with the edit", got)
	}
	if got, _ := os.ReadFile(target); string(got) != doc {
		t.Errorf("the link's target = %q, want it left as it was", got)
	}
}

// A lane another key names cannot leave the order. The guard compared the edit
// with the file MINUS the key alone, and there the board's own lanes are
// missing already (an unset order is the default one), so the keys the write
// orphaned looked orphaned before it: exit 0, and the next lint warned.
func TestConfigSetBoardRefusesDroppingALaneAnotherKeyNames(t *testing.T) {
	cases := []struct {
		name, doc, key, value string
		names                 []string
	}{
		{"lanes.order", `[lanes]
order = ["inbox", "ready", "parked", "done"]
terminal = ["done", "parked"]
[due]
ignore_lanes = ["parked"]
`, "lanes.order", "inbox,ready,done", []string{"lanes.terminal", "due.ignore_lanes"}},
		{"epic.lanes.order, a role", `[epic.lanes]
order = ["doing", "later", "finished"]
default = "later"
active = "doing"
done = "finished"
`, "epic.lanes.order", "later,finished", []string{"epic.lanes.active"}},
		{"epic.lanes.order, a closed lane", `[epic.lanes]
order = ["active", "someday", "achieved", "abandoned"]
closed = ["abandoned"]
`, "epic.lanes.order", "active,someday,achieved", []string{"epic.lanes.closed"}},
		{"epic.lanes.order, a role read from its default", `[epic.lanes]
order = ["active", "someday", "achieved"]
`, "epic.lanes.order", "active,achieved", []string{"epic.lanes.default"}},
		{"lanes.order, the done lane lanes.done names by default", `[lanes]
order = ["inbox", "done", "bin"]
`, "lanes.order", "inbox,完了,bin", []string{`lanes.done is unset, and its default "done" is not in lanes.order`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, path := boardWithConfig(t, tc.doc)
			_, err := a.ConfigSetBoard(tc.key, tc.value)
			fe := core.AsError(err)
			if fe == nil || fe.Code != core.CodeValidation {
				t.Fatalf("config set %s %s = %v, want exit 2", tc.key, tc.value, err)
			}
			for _, name := range tc.names {
				if !strings.Contains(fe.Msg, name) {
					t.Errorf("the refusal must name %s: %q", name, fe.Msg)
				}
			}
			if after, _ := os.ReadFile(path); string(after) != tc.doc {
				t.Errorf("a refused set wrote the file:\n%s", after)
			}
		})
	}
}

// A file with two mistakes is repaired by two sets: only a warning the write
// ADDS refuses it. The last three cases hold a step that rewords the mistake it
// leaves behind (another fallback lane, another reason for the same entry),
// which is not a new one.
func TestConfigSetBoardRepairsOneMistakeAtATime(t *testing.T) {
	type set struct{ key, value string }
	twoRoles := "[epic.lanes]\ndefault = \"nope\"\nactive = \"nah\"\n"
	typeAndClosed := "[epic.lanes]\ndefault = \"dropped\"\nactive = 3\n"
	orderAndClosed := `[epic.lanes]
order = ["doing", "finished"]
default = "later"
active = "doing"
done = "finished"
closed = ["gone"]
`
	cases := []struct {
		name, doc string
		sets      []set
	}{
		{"two epic roles", twoRoles, []set{{"epic.lanes.default", "someday"}, {"epic.lanes.active", "active"}}},
		{"two epic roles, the other first", twoRoles, []set{{"epic.lanes.active", "active"}, {"epic.lanes.default", "someday"}}},
		{"a wrong type, then a closed lane", typeAndClosed, []set{{"epic.lanes.active", "active"}, {"epic.lanes.default", "shortlist"}}},
		{"a closed lane, then a wrong type", typeAndClosed, []set{{"epic.lanes.default", "shortlist"}, {"epic.lanes.active", "active"}}},
		{"the epic order, then closed", orderAndClosed, []set{{"epic.lanes.order", "doing,later,finished"}, {"epic.lanes.closed", "finished"}}},
		{"closed, then the epic order", orderAndClosed, []set{{"epic.lanes.closed", "finished"}, {"epic.lanes.order", "doing,later,finished"}}},
		{"three epic roles in one lane", "[epic.lanes]\ndefault = \"active\"\nactive = \"active\"\nstanding = \"active\"\n",
			[]set{{"epic.lanes.default", "someday"}, {"epic.lanes.standing", "standing"}}},
		{"an epic role missing from the order, then closed", "[epic.lanes]\norder = [\"active\", \"achieved\"]\ndefault = \"x\"\nclosed = [\"x\"]\n",
			[]set{{"epic.lanes.order", "active,x,achieved"}, {"epic.lanes.closed", "achieved"}}},
		{"the task order, then the default lane whose fallback it moved", "[lanes]\norder = [\"a\", \"b\"]\ndefault = \"x\"\ndone = \"b\"\nterminal = [\"b\", \"c\"]\n",
			[]set{{"lanes.order", "b,c"}, {"lanes.default", "b"}}},
		{"no done lane while lanes.done is unset, then the default lane", "[lanes]\norder = [\"inbox\", \"完了\", \"bin\"]\ndefault = \"x\"\n",
			[]set{{"lanes.done", "完了"}, {"lanes.default", "inbox"}}},
		{"the default lane, then no done lane while lanes.done is unset", "[lanes]\norder = [\"inbox\", \"完了\", \"bin\"]\ndefault = \"x\"\n",
			[]set{{"lanes.default", "inbox"}, {"lanes.order", "inbox,完了,done,bin"}}},
		{"the task order, then terminal, for one watched lane", "[lanes]\norder = [\"a\", \"b\"]\ndone = \"b\"\nterminal = [\"b\"]\n[revisit]\nwatch_lanes = [\"w\"]\n",
			[]set{{"lanes.order", "a,w,b"}, {"lanes.terminal", "b,w"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, path := boardWithConfig(t, tc.doc)
			for _, s := range tc.sets {
				if _, err := a.ConfigSetBoard(s.key, s.value); err != nil {
					t.Fatalf("config set %s %s: %v", s.key, s.value, err)
				}
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if warn, err := boardWarnings(data, path); err != nil || len(warn) != 0 {
				t.Errorf("after both sets the file still warns: %v %v\n%s", warn, err, data)
			}
		})
	}
}

// The other half of the guard stays: a value that is itself part of a mistake is
// refused over the same value, whatever else the file had wrong.
func TestConfigSetBoardRefusesAnEpicRoleItsLaneAlreadyHas(t *testing.T) {
	doc := "[epic.lanes]\ndefault = \"active\"\nactive = \"active\"\n"
	a, path := boardWithConfig(t, doc)
	for _, key := range []string{"epic.lanes.default", "epic.lanes.active"} {
		if fe := core.AsError(func() error { _, err := a.ConfigSetBoard(key, "active"); return err }()); fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("config set %s active must be exit 2 while both roles name it, got %+v", key, fe)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != doc {
		t.Errorf("a refused set wrote the file:\n%s", after)
	}
}

// The user-level file has the same guard, and the same hole: an entry with no
// path is dropped, and so is one whose path was just set to "" — which the
// file minus the key could not tell from the edit.
func TestConfigSetUserRefusesToDropTheEntry(t *testing.T) {
	testutil.UserConfig(t, testutil.BoardEntry("/b/.furrow", "auto", "/b"))
	before, _ := os.ReadFile(userConfigPath(t))
	for _, key := range []string{"path", "scopes"} {
		_, err := ConfigSetUser("", key, "")
		if fe := core.AsError(err); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "ignoring it") {
			t.Errorf("config set --user %s \"\" = %v, want exit 2 saying the entry would be ignored", key, err)
		}
	}
	if after, _ := os.ReadFile(userConfigPath(t)); string(after) != string(before) {
		t.Errorf("a refused set wrote the file:\n%s", after)
	}
}

// The user-level twin of default_repo's check: a repo every command ignores was
// written with exit 0 (t-v66x).
func TestConfigSetUserRefusesARepoTheReaderWouldIgnore(t *testing.T) {
	testutil.UserConfig(t, testutil.BoardEntry("/b/.furrow", "auto", "/b"))
	before, _ := os.ReadFile(userConfigPath(t))
	for _, bad := range []string{"nope", "nope b", "owner/", "a/b/c", "https://github.com/o/r", "AUTO"} {
		_, err := ConfigSetUser("", "repo", bad)
		if fe := core.AsError(err); fe == nil || fe.Code != core.CodeValidation || !strings.Contains(fe.Msg, "owner/repo") {
			t.Errorf("config set --user repo %q = %v, want exit 2 saying what a repo is", bad, err)
		}
	}
	if after, _ := os.ReadFile(userConfigPath(t)); string(after) != string(before) {
		t.Errorf("a refused set wrote the file:\n%s", after)
	}
	for _, good := range []string{"o/r", "auto"} {
		if _, err := ConfigSetUser("", "repo", good); err != nil {
			t.Errorf("config set --user repo %q: %v", good, err)
		}
	}
}

// An entry with two mistakes is repaired in either order: the repo of an entry
// that has no scopes is a mistake before the scopes are written too.
func TestConfigSetUserRepairsOneMistakeAtATime(t *testing.T) {
	for _, order := range [][]string{{"scopes", "repo"}, {"repo", "scopes"}} {
		testutil.UserConfig(t, "[[board]]\npath = \"/b/.furrow\"\nrepo = \"nope\"\n")
		for _, key := range order {
			if _, err := ConfigSetUser("", key, map[string]string{"scopes": "/b", "repo": "o/r"}[key]); err != nil {
				t.Errorf("%v: config set --user %s: %v", order, key, err)
			}
		}
		if warn := GlobalConfigWarnings(); len(warn) != 0 {
			t.Errorf("%v: after both sets the file still warns: %q", order, warn)
		}
	}
}

// The key `config set` writes is the key a read uses. With the same key below it
// in another case, a read used that one and the write reported success (t-v66x).
func TestConfigSetBoardWritesTheKeyAReadUses(t *testing.T) {
	a, _ := boardWithConfig(t, "[priority]\nstep = 10\nStep = 20\n")
	if _, err := a.ConfigSetBoard("priority.step", "30"); err != nil {
		t.Fatal(err)
	}
	cfg, warn, err := loadBoardConfig(a.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PriorityStep != 30 {
		t.Errorf("priority.step = %d after it was set to 30", cfg.PriorityStep)
	}
	if len(warn) != 1 || !strings.Contains(warn[0], `unknown key "priority.Step"`) {
		t.Errorf("warnings = %q, want the other key named", warn)
	}
}
