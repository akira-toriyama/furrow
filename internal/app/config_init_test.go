package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/testutil"
)

func TestGlobalConfigPath_HonorsXDG(t *testing.T) {
	cfgHome := testutil.ConfigHome(t)
	p, err := GlobalConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(cfgHome, "furrow", "config.toml"); p != want {
		t.Errorf("GlobalConfigPath() = %q, want %q", p, want)
	}
}

// With no nearby .furrow and no flags, init writes the placeholder template
// verbatim (the bytes mirrored at repo-root config.global.toml).
func TestInitGlobalConfig_PlaceholderWhenNoContext(t *testing.T) {
	cfgHome := testutil.ConfigHome(t)
	start := t.TempDir() // a bare dir with no .furrow above it

	w, err := InitGlobalConfig(start, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := w.Path
	if w.Derived || w.Store != "" || len(w.Scopes) != 0 {
		t.Errorf("no context: nothing derived, and no value reported as written: %+v", w)
	}
	if want := filepath.Join(cfgHome, "furrow", "config.toml"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != config.GlobalTemplate {
		t.Errorf("placeholder init must write GlobalTemplate verbatim; got:\n%s", got)
	}
}

// Run inside a board, init fills the board path (nearest .furrow) and scope (that
// board repo's parent) into the written config.
func TestInitGlobalConfig_DerivesFromNearestFurrow(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "org", "proj")
	if _, err := Init(repo); err != nil {
		t.Fatal(err)
	}
	board := filepath.Join(repo, DirName)

	testutil.ConfigHome(t)

	w, err := InitGlobalConfig(repo, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := w.Path
	if !w.Derived {
		t.Errorf("derived should be true when a .furrow encloses the start dir")
	}
	// t-nkeh: the values are returned, not only written — the caller prints them.
	if w.Store != board || len(w.Scopes) != 1 || w.Scopes[0] != filepath.Dir(repo) {
		t.Errorf("init must report the path and scope it wrote: %+v", w)
	}
	global, warn, err := config.LoadGlobal(path)
	if err != nil {
		t.Fatalf("written config did not parse: %v", err)
	}
	if len(warn) != 0 {
		t.Errorf("derived config should not warn; got %v", warn)
	}
	if len(global.Boards) != 1 {
		t.Fatalf("want 1 board, got %d (%v)", len(global.Boards), global.Boards)
	}
	if global.Boards[0].Path != board {
		t.Errorf("board path = %q, want %q", global.Boards[0].Path, board)
	}
	if wantScope := filepath.Join(root, "org"); len(global.Boards[0].Scopes) != 1 || global.Boards[0].Scopes[0] != wantScope {
		t.Errorf("scopes = %v, want [%s]", global.Boards[0].Scopes, wantScope)
	}
}

func TestInitGlobalConfig_FlagsOverrideDerivation(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "org", "proj")
	if _, err := Init(repo); err != nil {
		t.Fatal(err)
	}
	testutil.ConfigHome(t)

	w, err := InitGlobalConfig(repo, "/explicit/.furrow", []string{"/explicit/scope"})
	if err != nil {
		t.Fatal(err)
	}
	path := w.Path
	global, _, err := config.LoadGlobal(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(global.Boards) != 1 || global.Boards[0].Path != "/explicit/.furrow" {
		t.Errorf("flag --path ignored; got %v", global.Boards)
	}
	if len(global.Boards[0].Scopes) != 1 || global.Boards[0].Scopes[0] != "/explicit/scope" {
		t.Errorf("flag --scope ignored; got %v", global.Boards[0].Scopes)
	}
}

// A --path discovery refuses as no store is refused before the file is written.
// It was written, `config init` said that the directories under the scope "now
// resolve" to it, the next command was exit 2, and a second `config init` was
// refused because the file existed (t-9frn).
func TestInitGlobalConfig_RefusesAPathThatIsNoStore(t *testing.T) {
	root := canonicalPath(t.TempDir())
	repo := filepath.Join(root, "org", "proj")
	if _, err := Init(repo); err != nil {
		t.Fatal(err)
	}
	board := filepath.Join(repo, DirName)
	cfgHome := testutil.ConfigHome(t)
	cfgPath := filepath.Join(cfgHome, "furrow", "config.toml")
	relative, err := filepath.Rel(filepath.Dir(cfgPath), repo)
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{repo, repo + "/", relative} {
		_, err := InitGlobalConfig(root, path, nil)
		fe := core.AsError(err)
		if fe == nil || fe.Code != core.CodeValidation || !slices.Equal(fe.Candidates, []string{board}) ||
			!strings.Contains(fe.Msg, fmt.Sprintf("--path %q is not a furrow store but the directory holding its .furrow; did you mean %q?", path, board)) {
			t.Errorf("--path %s = %+v, want exit 2 naming %s", path, err, board)
		}
		if exists(filepath.Dir(cfgPath)) {
			t.Fatalf("--path %s: a refused init left %s behind", path, filepath.Dir(cfgPath))
		}
	}

	// The path it names is taken, with nothing in the way.
	w, err := InitGlobalConfig(root, board, nil)
	if err != nil || w.Store != board {
		t.Fatalf("--path %s = %+v, %v; want it written", board, w, err)
	}
	sibling := filepath.Join(root, "org", "sibling")
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	if res, err := discover(sibling); err != nil || res.Dir != board {
		t.Errorf("a sibling checkout resolves to %+v, %v; want %s", res, err, board)
	}
}

func TestInitGlobalConfig_RefusesWhenExists(t *testing.T) {
	testutil.UserConfig(t, "# mine\n")
	if _, err := InitGlobalConfig(t.TempDir(), "", nil); err == nil {
		t.Fatal("InitGlobalConfig should refuse to overwrite an existing config")
	}
}

// A broken symlink at the config path must still count as "exists": os.Stat
// would miss it (and os.WriteFile would silently write THROUGH it to the
// symlink's target), so init must refuse via a stat that sees the link itself.
func TestInitGlobalConfig_RefusesWhenBrokenSymlinkExists(t *testing.T) {
	cfgHome := testutil.ConfigHome(t)
	fdir := filepath.Join(cfgHome, "furrow")
	if err := os.MkdirAll(fdir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(fdir, "config.toml")
	if err := os.Symlink(filepath.Join(cfgHome, "no-such-target"), cfgPath); err != nil {
		t.Fatal(err)
	}
	_, err := InitGlobalConfig(t.TempDir(), "", nil)
	if err == nil {
		t.Fatal("init should refuse a broken symlink at the config path, not write through it")
	}
	if !strings.Contains(err.Error(), "already exists") {
		t.Errorf("should report 'already exists'; got: %v", err)
	}
}

// A relative (or ~) --path can't yield a meaningful scope via dir-of-dir, so the
// derivation must be skipped and the placeholder scope kept for the user to fill,
// rather than writing a garbage scope like "." into the config.
func TestInitGlobalConfig_RelativePathKeepsPlaceholderScope(t *testing.T) {
	testutil.ConfigHome(t)
	w, err := InitGlobalConfig(t.TempDir(), "rel/.furrow", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := w.Path
	if w.Store != "rel/.furrow" || len(w.Scopes) != 0 || w.Scopes == nil {
		t.Errorf("a relative path is reported as given, with the scope left a placeholder ([]): %+v", w)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if !strings.Contains(s, `"rel/.furrow"`) {
		t.Errorf("the relative board path should still be substituted; got:\n%s", s)
	}
	if !strings.Contains(s, `["/path/to/the/tree/it/backs"]`) {
		t.Errorf("a relative --path with no --scope must keep the placeholder scope; got:\n%s", s)
	}
}

// A half-written home config (a scope-less board) surfaces a clamp warning —
// the warning discovery drops on its inert path.
func TestGlobalConfigWarnings_FlagsClampedHomeConfig(t *testing.T) {
	testutil.UserConfig(t, "[[board]]\npath = \"/x/.furrow\"\n")
	warns := GlobalConfigWarnings()
	if len(warns) == 0 {
		t.Fatal("expected a clamp warning for a scope-less board")
	}
	if !strings.Contains(strings.Join(warns, "\n"), "no scopes") {
		t.Errorf("warning should mention missing scopes; got %v", warns)
	}
}

func TestGlobalConfigWarnings_QuietWhenNoConfig(t *testing.T) {
	testutil.ConfigHome(t)
	if w := GlobalConfigWarnings(); len(w) != 0 {
		t.Errorf("expected no warnings when there is no home config; got %v", w)
	}
}

// lint is the one place that reports everything off, so it also surfaces a
// half-written home config — the clamp warning discovery drops on its inert path.
func TestLint_SurfacesGlobalConfigWarnings(t *testing.T) {
	testutil.UserConfig(t, "[[board]]\npath = \"/x/.furrow\"\n")

	a := newApp()
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range ps {
		if p.Severity == core.SevWarn && strings.Contains(p.Msg, "no scopes") {
			found = true
		}
	}
	if !found {
		t.Errorf("lint should surface the home-config clamp warning; got %+v", ps)
	}
}
