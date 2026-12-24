package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writePointer(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, ".furrow-pointer.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadPointer_BoardAndRepo(t *testing.T) {
	p, warn, err := LoadPointer(writePointer(t, "board = \"../projects/.furrow\"\ndefault_repo = \"me/chord\"\n"))
	if err != nil {
		t.Fatalf("LoadPointer: %v", err)
	}
	if len(warn) != 0 {
		t.Errorf("warn = %v, want none", warn)
	}
	if p.Board != "../projects/.furrow" {
		t.Errorf("Board = %q, want ../projects/.furrow", p.Board)
	}
	if p.DefaultRepo != "me/chord" {
		t.Errorf("DefaultRepo = %q, want me/chord", p.DefaultRepo)
	}
}

func TestLoadPointer_RepoAuto(t *testing.T) {
	p, _, err := LoadPointer(writePointer(t, "board = \"/abs/.furrow\"\ndefault_repo = \"auto\"\n"))
	if err != nil {
		t.Fatalf("LoadPointer: %v", err)
	}
	if p.DefaultRepo != "auto" {
		t.Errorf("DefaultRepo = %q, want auto", p.DefaultRepo)
	}
}

func TestLoadPointer_BoardOnly(t *testing.T) {
	p, warn, err := LoadPointer(writePointer(t, "board = \"/abs/.furrow\"\n"))
	if err != nil {
		t.Fatalf("LoadPointer: %v", err)
	}
	if p.DefaultRepo != "" {
		t.Errorf("DefaultRepo = %q, want empty", p.DefaultRepo)
	}
	if len(warn) != 0 {
		t.Errorf("warn = %v, want none", warn)
	}
}

// A pointer that cannot be followed says where the mistake is and what a
// pointer holds. The error had no line, and for a wrong type it named the Go
// struct (t-v66x).
func TestLoadPointer_ErrorSaysWhereAndWhatToWrite(t *testing.T) {
	for name, c := range map[string]struct{ doc, want string }{
		"no board":           {"default_repo = \"me/chord\"\n", ": pointer is missing required key `board`"},
		"a misspelled board": {"\nBoard = \"x\"\n", ":2: unknown key \"Board\"; ignored (keys are case-sensitive: write board)"},
		"a syntax error":     {"board = \"x\"\ndefault_repo = = \"y\"\n", ":2: toml: "},
		"a wrong type":       {"# central\nboard = 3\n", ":2: key \"board\" has the wrong type (board = 3); write a string"},
		"an array in one":    {"# central\nboard = [[\"x\"]]\n", ":2: key \"board\" has the wrong type (board = [[\"x\"]]); write a string"},
		"a table":            {"\n[board]\npath = \"x\"\n", ":2: [board] is a table header, but board takes a string; write board = \"...\" above the first table header"},
		"a key twice":        {"board = \"x\"\nboard = \"y\"\n", ":2: toml: key board is already defined on line 1; keep one of the two"},
	} {
		t.Run(name, func(t *testing.T) {
			path := writePointer(t, c.doc)
			_, _, err := LoadPointer(path)
			if err == nil {
				t.Fatal("want an error")
			}
			if got := err.Error(); !strings.HasPrefix(got, path+":") || !strings.Contains(got, path+c.want) || !strings.Contains(got, pointerHolds) || strings.Contains(got, "struct") {
				t.Errorf("error = %q\nwant it to name the file first, to say %q and %q", got, c.want, pointerHolds)
			}
		})
	}
}

// An unknown key in a pointer warns with its line (strict decode, the Load
// contract) instead of vanishing — a typo'd default_repo would otherwise
// silently un-scope the board.
func TestLoadPointer_UnknownKeyWarnsWithLine(t *testing.T) {
	path := writePointer(t, "board = \"/central/.furrow\"\ndefalt_repo = \"me/app\"\n")
	p, warn, err := LoadPointer(path)
	if err != nil {
		t.Fatalf("LoadPointer: %v", err)
	}
	if p.Board != "/central/.furrow" || p.DefaultRepo != "" {
		t.Errorf("pointer = %+v, want the known keys decoded and the typo ignored", p)
	}
	joined := strings.Join(warn, "\n")
	if !strings.Contains(joined, `"defalt_repo"`) || !strings.Contains(joined, path+":2:") {
		t.Errorf("want an unknown-key warning with file:line, got %v", warn)
	}
}
