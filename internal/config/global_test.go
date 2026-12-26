package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeGlobal(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadGlobal_MissingFileIsNoOp(t *testing.T) {
	global, warn, err := LoadGlobal(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if global.Boards != nil {
		t.Errorf("global.Boards = %+v, want nil for a missing file", global.Boards)
	}
	if warn != nil {
		t.Errorf("warn = %v, want nil", warn)
	}
}

func TestLoadGlobal_EmptyFileIsNoOp(t *testing.T) {
	global, warn, err := LoadGlobal(writeGlobal(t, ""))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if global.Boards != nil || warn != nil {
		t.Errorf("global.Boards=%+v warn=%v, want both nil for a file with no [[board]]", global.Boards, warn)
	}
}

func TestLoadGlobal_SingleEntry(t *testing.T) {
	global, warn, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/ws/org/projects/.furrow\"\nscopes = [\"/ws/org\"]\nrepo = \"auto\"\n"))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(warn) != 0 {
		t.Errorf("warn = %v, want none", warn)
	}
	if len(global.Boards) != 1 {
		t.Fatalf("global.Boards = %+v, want exactly one", global.Boards)
	}
	b := global.Boards[0]
	if b.Path != "/ws/org/projects/.furrow" || b.Repo != "auto" {
		t.Errorf("board = %+v, want path/repo set", b)
	}
	if len(b.Scopes) != 1 || b.Scopes[0] != "/ws/org" {
		t.Errorf("scopes = %v, want [/ws/org]", b.Scopes)
	}
}

// A literal repo passes through verbatim (validation/derivation is the app
// layer's job — config only carries the mode).
func TestLoadGlobal_LiteralRepoCarried(t *testing.T) {
	global, _, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\nscopes = [\"/a\"]\nrepo = \"me/proj\"\n"))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(global.Boards) != 1 || global.Boards[0].Repo != "me/proj" {
		t.Errorf("global.Boards = %+v, want one with repo me/proj", global.Boards)
	}
}

func TestLoadGlobal_MultipleEntriesPreserveOrder(t *testing.T) {
	global, warn, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\nscopes = [\"/a\"]\n"+
			"[[board]]\npath = \"/b/.furrow\"\nscopes = [\"/b\", \"/c\"]\n"))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(warn) != 0 {
		t.Errorf("warn = %v, want none", warn)
	}
	if len(global.Boards) != 2 {
		t.Fatalf("global.Boards = %+v, want two in file order", global.Boards)
	}
	if global.Boards[0].Path != "/a/.furrow" || global.Boards[1].Path != "/b/.furrow" {
		t.Errorf("order = [%q,%q], want [/a/.furrow,/b/.furrow]", global.Boards[0].Path, global.Boards[1].Path)
	}
	if len(global.Boards[1].Scopes) != 2 || global.Boards[1].Scopes[0] != "/b" || global.Boards[1].Scopes[1] != "/c" {
		t.Errorf("board[1].Scopes = %v, want [/b /c]", global.Boards[1].Scopes)
	}
}

func TestLoadGlobal_EmptyPathDropsWithWarn(t *testing.T) {
	global, warn, err := LoadGlobal(writeGlobal(t,
		"[[board]]\nscopes = [\"/a\"]\nlabel = \"auto\"\n"+ // no path -> dropped
			"[[board]]\npath = \"/b/.furrow\"\nscopes = [\"/b\"]\n"))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(global.Boards) != 1 || global.Boards[0].Path != "/b/.furrow" {
		t.Fatalf("global.Boards = %+v, want only the valid /b board", global.Boards)
	}
	if len(warn) == 0 {
		t.Error("want a clamp warning for the path-less board, got none")
	}
}

func TestLoadGlobal_EmptyScopesDropsWithWarn(t *testing.T) {
	global, warn, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\n")) // no scopes -> dropped
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if global.Boards != nil {
		t.Errorf("global.Boards = %+v, want nil (only entry has no scopes)", global.Boards)
	}
	if len(warn) == 0 {
		t.Error("want a clamp warning for the scope-less board, got none")
	}
}

func TestLoadGlobal_BlankScopeStringsRemoved(t *testing.T) {
	global, _, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\nscopes = [\"\", \"/a\", \"\"]\n"))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(global.Boards) != 1 {
		t.Fatalf("global.Boards = %+v, want one (blank scopes pruned, /a kept)", global.Boards)
	}
	if len(global.Boards[0].Scopes) != 1 || global.Boards[0].Scopes[0] != "/a" {
		t.Errorf("scopes = %v, want [/a] with blanks removed", global.Boards[0].Scopes)
	}
}

func TestLoadGlobal_AllDroppedReturnsNilWithWarn(t *testing.T) {
	global, warn, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\n"+ // no scopes
			"[[board]]\nscopes = [\"/b\"]\n")) // no path
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if global.Boards != nil {
		t.Errorf("global.Boards = %+v, want nil when every entry is dropped", global.Boards)
	}
	if len(warn) != 2 {
		t.Fatalf("warn = %v, want exactly two (one per dropped entry)", warn)
	}
	joined := strings.Join(warn, "\n")
	if !strings.Contains(joined, "/a/.furrow") || !strings.Contains(joined, "no scopes") {
		t.Errorf("warn = %v, want a no-scopes warning naming /a/.furrow", warn)
	}
	if !strings.Contains(joined, "#2") || !strings.Contains(joined, "no path") {
		t.Errorf("warn = %v, want a no-path warning for entry #2", warn)
	}
}

// A single [board] table is not the user config's [[board]]: it is an unknown
// key, warned about with its line like any other, and it resolves no board —
// as a section, inline or in dotted keys.
func TestLoadGlobal_OneBoardTableIsUnknown(t *testing.T) {
	for name, c := range map[string]struct {
		doc  string
		want []string
	}{
		"a section": {"[board]\npath = \"/ws/org/projects/.furrow\"\nscopes = [\"/ws/org\"]\n",
			[]string{`:1: unknown key "board"; ignored`}},
		"an inline table": {"board = { path = \"/ws/org/projects/.furrow\", scopes = [\"/ws/org\"] }\n",
			[]string{`:1: unknown key "board"; ignored`}},
		"dotted keys": {"board.path = \"/ws/org/projects/.furrow\"\nboard.scopes = [\"/ws/org\"]\n",
			[]string{`:1: unknown key "board.path"; ignored`, `:2: unknown key "board.scopes"; ignored`}},
	} {
		t.Run(name, func(t *testing.T) {
			p := writeGlobal(t, c.doc)
			global, warn, err := LoadGlobal(p)
			if err != nil {
				t.Fatalf("LoadGlobal: %v", err)
			}
			if global.Boards != nil || len(global.Entries) != 0 {
				t.Errorf("global = %+v, want no board from a [board] table", global)
			}
			if len(warn) != len(c.want) {
				t.Fatalf("warn = %q, want %d warnings", warn, len(c.want))
			}
			for i, w := range c.want {
				if warn[i] != p+w {
					t.Errorf("warn[%d] = %q, want %q", i, warn[i], p+w)
				}
			}
		})
	}
}

// One table beside the array of tables names the one of the wrong shape, as
// config.toml's [epic] beside [[epic]] does.
func TestLoadGlobal_OneBoardTableBesideTheArray(t *testing.T) {
	for name, c := range map[string]struct {
		doc  string
		line int
	}{
		"below": {"[[board]]\npath = \"/a\"\nscopes = [\"/a\"]\n\n[board]\npath = \"/b\"\n", 5},
		"above": {"[board]\npath = \"/b\"\n\n[[board]]\npath = \"/a\"\n", 1},
	} {
		t.Run(name, func(t *testing.T) {
			p := writeGlobal(t, c.doc)
			_, _, err := LoadGlobal(p)
			want := fmt.Sprintf("%s:%d: [board] is one table, but board is an array of tables; write [[board]]", p, c.line)
			if err == nil || err.Error() != want {
				t.Errorf("err = %v\nwant  %s", err, want)
			}
		})
	}
}

func TestLoadGlobal_MalformedErrors(t *testing.T) {
	if _, _, err := LoadGlobal(writeGlobal(t, "[[board]]\npath = broken = toml\n")); err == nil {
		t.Fatal("expected error for malformed TOML, got nil")
	}
}

// The user config words its error as config.toml does: path:line.
func TestLoadGlobal_MalformedErrorNamesItsLine(t *testing.T) {
	for name, c := range map[string]struct {
		doc  string
		line int
	}{
		"a syntax error": {"[[board]]\npath = broken = toml\n", 2},
		// Alone, the wrong type on line 2 drops one board: line 5 stops the file.
		"a syntax error below a wrong-typed value": {"[[board]]\npath = 3\n\n[[board]]\npath = = 2\n", 5},
	} {
		t.Run(name, func(t *testing.T) {
			p := writeGlobal(t, c.doc)
			_, _, err := LoadGlobal(p)
			if err == nil {
				t.Fatal("want an error")
			}
			if want := fmt.Sprintf("%s:%d: toml: ", p, c.line); !strings.HasPrefix(err.Error(), want) {
				t.Errorf("error = %q, want it to start with %q", err, want)
			}
		})
	}
}

// The writer's strict read has no salvage: the first mistake stops it, in the
// words config.toml has for the same one. They were go-toml's, which name the Go
// struct (t-v66x).
func TestUserBoardEntriesErrorSaysWhatToWrite(t *testing.T) {
	for name, c := range map[string]struct{ doc, want string }{
		"a wrong type": {
			"[[board]]\npath = 3\n",
			`config.toml:2: key "board.path" has the wrong type (path = 3); write a string`,
		},
		"a wrong type in the second entry": {
			"[[board]]\npath = \"/a\"\n\n[[board]]\npath = \"/b\"\nscopes = \"/b\"\n",
			`config.toml:6: key "board.scopes" has the wrong type (scopes = "/b"); write a flat list of strings`,
		},
		"a list in a list": {
			"[[board]]\npath = \"/a\"\nscopes = [[\"/a\"]]\n",
			`config.toml:3: key "board.scopes" has the wrong type (scopes = [["/a"]]); write a flat list of strings`,
		},
		"a value for the table": {
			"board = 3\n",
			`config.toml:1: key "board" has the wrong type (board = 3); write the table [[board]]`,
		},
		"a header for a key": {
			"[[board]]\npath = \"/a\"\n\n[board.scopes]\n",
			`config.toml:4: [board.scopes] is a table header, but board.scopes takes a flat list of strings; write scopes = ["...", "..."] under [[board]]`,
		},
		"a key twice": {
			"[[board]]\npath = \"/a\"\npath = \"/b\"\n",
			"config.toml:3: toml: key path is already defined on line 2; keep one of the two",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := UserBoardEntries([]byte(c.doc), "config.toml"); err == nil || err.Error() != c.want {
				t.Errorf("error = %v\nwant    %s", err, c.want)
			}
		})
	}
}

// auto_filter is a per-board switch for whether reads are scoped by the board's
// REPO — never by its label, which is only a literal add-time tag. It defaults
// to true when the key is omitted, so an existing [[board]] keeps scoping reads
// as before.
func TestLoadGlobal_AutoFilterDefaultsTrue(t *testing.T) {
	global, _, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\nscopes = [\"/a\"]\n")) // no auto_filter key
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(global.Boards) != 1 {
		t.Fatalf("global.Boards = %+v, want one", global.Boards)
	}
	if !global.Boards[0].AutoFilter {
		t.Errorf("AutoFilter = false, want true when auto_filter is omitted")
	}
}

func TestLoadGlobal_AutoFilterExplicitFalse(t *testing.T) {
	global, _, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\nscopes = [\"/a\"]\nauto_filter = false\n"))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(global.Boards) != 1 {
		t.Fatalf("global.Boards = %+v, want one", global.Boards)
	}
	if global.Boards[0].AutoFilter {
		t.Errorf("AutoFilter = true, want false when auto_filter = false")
	}
}

func TestLoadGlobal_AutoFilterExplicitTrue(t *testing.T) {
	global, _, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\nscopes = [\"/a\"]\nauto_filter = true\n"))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(global.Boards) != 1 || !global.Boards[0].AutoFilter {
		t.Errorf("global.Boards = %+v, want one with AutoFilter true", global.Boards)
	}
}

// autocommit is a per-machine opt-in (default false). Unlike auto_filter it is a
// plain bool: an omitted key is simply false, no *bool omitted-vs-explicit dance.
func TestLoadGlobal_AutoCommitDefaultsFalse(t *testing.T) {
	global, _, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\nscopes = [\"/a\"]\n")) // no autocommit key
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(global.Boards) != 1 || global.Boards[0].AutoCommit {
		t.Errorf("global.Boards = %+v, want one with AutoCommit false when the key is omitted", global.Boards)
	}
}

func TestLoadGlobal_AutoCommitExplicitTrue(t *testing.T) {
	global, _, err := LoadGlobal(writeGlobal(t,
		"[[board]]\npath = \"/a/.furrow\"\nscopes = [\"/a\"]\nautocommit = true\n"))
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(global.Boards) != 1 || !global.Boards[0].AutoCommit {
		t.Errorf("global.Boards = %+v, want one with AutoCommit true", global.Boards)
	}
}

// A wrong-typed value in ONE [[board]] must not take furrow down for every
// repo on the machine: the file is ambient. The broken entry is dropped with a
// warning naming the file, the entry, and the key; the healthy entries load.
func TestLoadGlobal_TypeErrorDropsOnlyThatEntry(t *testing.T) {
	path := writeGlobal(t, `[[board]]
path = "/a/.furrow"
scopes = ["/a"]

[[board]]
path = "/b/.furrow"
scopes = "not-an-array"
`)
	global, warn, err := LoadGlobal(path)
	if err != nil {
		t.Fatalf("a type error in one entry must not error the file: %v", err)
	}
	if len(global.Boards) != 1 || global.Boards[0].Path != "/a/.furrow" {
		t.Fatalf("global.Boards = %+v, want only the healthy /a entry", global.Boards)
	}
	joined := strings.Join(warn, "\n")
	if !strings.Contains(joined, "#2") || !strings.Contains(joined, `"scopes"`) {
		t.Errorf("warning should name the entry and the key, got %v", warn)
	}
	if !strings.Contains(joined, path) {
		t.Errorf("warning should name the file, got %v", warn)
	}
}

// The same survival when the broken entry comes FIRST — order must not decide
// which boards live.
func TestLoadGlobal_TypeErrorInFirstEntry(t *testing.T) {
	global, warn, err := LoadGlobal(writeGlobal(t, `[[board]]
path = 42
scopes = ["/a"]

[[board]]
path = "/b/.furrow"
scopes = ["/b"]
`))
	if err != nil {
		t.Fatalf("a type error in one entry must not error the file: %v", err)
	}
	if len(global.Boards) != 1 || global.Boards[0].Path != "/b/.furrow" {
		t.Fatalf("global.Boards = %+v, want only the healthy /b entry", global.Boards)
	}
	if len(warn) == 0 {
		t.Error("want a warning for the dropped entry")
	}
}

// An unknown key in the user config warns with its line (strict decode, same
// contract as the board config) and never drops the entry.
func TestLoadGlobal_UnknownKeyWarnsAndEntrySurvives(t *testing.T) {
	path := writeGlobal(t, `[[board]]
path = "/a/.furrow"
scopes = ["/a"]
scope = "/a"
`)
	global, warn, err := LoadGlobal(path)
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if len(global.Boards) != 1 {
		t.Fatalf("global.Boards = %+v, want the entry to survive its unknown key", global.Boards)
	}
	joined := strings.Join(warn, "\n")
	if !strings.Contains(joined, `"board.scope"`) || !strings.Contains(joined, path+":4:") {
		t.Errorf("want an unknown-key warning naming board.scope with file:line, got %v", warn)
	}
}

// A pure syntax error still fails: nothing can be salvaged from a file with no
// readable structure (and pretending otherwise would hide real breakage).
func TestLoadGlobal_SyntaxErrorStillErrors(t *testing.T) {
	if _, _, err := LoadGlobal(writeGlobal(t, "[[board]\npath=\n")); err == nil {
		t.Fatal("expected error for a syntax error, got nil")
	}
}
