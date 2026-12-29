package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// A file an editor saved with a UTF-8 byte-order mark reads as the same file
// without it: go-toml stopped at the mark with `invalid character at start of
// key: U+00EF 'ï'` (t-9frn). The first line is what the mark hides, so each
// document has there what the test is about: a table header, a key, a mistake
// to name with its line.
func TestAByteOrderMarkIsNotRead(t *testing.T) {
	const path = "config.toml"
	for _, doc := range []string{
		"[lanes]\norder = [\"todo\", \"done\"]\n",
		"mode = \"standalone\"\n",
		"mode = 3\n",
		"nonsense = 3\n",
		"mode = \"none\"\n",
		"order = [[1]]\n",
		"not toml\n",
		"[lanes]\n[lanes]\n",
		"",
	} {
		type read struct {
			cfg  *Config
			warn []string
			err  string
		}
		board := func(data string) (r read) {
			var err error
			if r.cfg, r.warn, err = LoadBytes([]byte(data), path); err != nil {
				r.err = err.Error()
			}
			return r
		}
		if got, want := board(bom+doc), board(doc); !reflect.DeepEqual(got, want) {
			t.Errorf("LoadBytes(BOM + %q) = %+v, want %+v as without the BOM", doc, got, want)
		}
	}
	if got, want := Located([]byte(bom+"default_repo = \"x\"\n"), path, "default_repo is x"), path+":1: default_repo is x"; got != want {
		t.Errorf("Located = %q, want %q", got, want)
	}

	for _, doc := range []string{
		"[[board]]\npath = \"/b/.furrow\"\nscopes = [\"/b\"]\nrepo = \"o/r\"\n",
		"[[board]]\npath = 3\nscopes = [\"/b\"]\n[[board]]\npath = \"/c/.furrow\"\nscopes = [\"/c\"]\n",
	} {
		got, gotWarn, err := LoadGlobalBytes([]byte(bom+doc), path)
		want, wantWarn, werr := LoadGlobalBytes([]byte(doc), path)
		if err != nil || werr != nil || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(gotWarn, wantWarn) || len(got.Boards) != 1 {
			t.Errorf("LoadGlobalBytes(BOM + %q) = %+v %q %v, want %+v %q %v", doc, got, gotWarn, err, want, wantWarn, werr)
		}
	}
	entries, err := UserBoardEntries([]byte(bom+"[[board]]\nrepo = \"o/r\"\n"), path)
	if err != nil || len(entries) != 1 || entries[0].Repo != "o/r" || entries[0].RepoLine != 2 {
		t.Errorf("UserBoardEntries = %+v, %v; want o/r on line 2", entries, err)
	}

	p, warn, err := LoadPointer(writePointer(t, bom+"board = \"/b/.furrow\"\n"))
	if err != nil || len(warn) != 0 || p.Board != "/b/.furrow" {
		t.Errorf("LoadPointer = %+v, %q, %v; want the board on its first line", p, warn, err)
	}
}

// `config set` finds the header and the key on the line the mark stands on, and
// writes the mark back where it was. Read with the line, `[lanes]` was no
// header, and the set would have written a second one.
func TestSetKeepsAByteOrderMark(t *testing.T) {
	for _, c := range []struct{ doc, section, key string }{
		{"[lanes]\ndefault = \"inbox\"\n", "lanes", "default"},
		{"[lanes]\n", "lanes", "default"},
		{"[lanes]\n", "next", "lanes"},
		{"mode = \"shared\"\n[lanes]\n", "", "mode"},
		{"[lanes]\n", "", "mode"},
		{"", "lanes", "default"},
	} {
		want := mustSet(t, c.doc, c.section, c.key, `"x"`)
		want.Doc = bom + want.Doc
		if got := mustSet(t, bom+c.doc, c.section, c.key, `"x"`); got != want {
			t.Errorf("set %s.%s in BOM + %q = %+v, want %+v", c.section, c.key, c.doc, got, want)
		}
		if got, want := UnsetInSection(bom+c.doc, c.section, c.key), UnsetInSection(c.doc, c.section, c.key); got != want {
			t.Errorf("unset %s.%s in BOM + %q = %q, want %q", c.section, c.key, c.doc, got, want)
		}
	}
	const user = "[[board]]\npath = \"/b\"\n"
	res, err := SetInArrayTable(bom+user, "board", 0, "path", `"/c"`)
	if want := bom + strings.Replace(user, "/b", "/c", 1); err != nil || res.Doc != want {
		t.Errorf("SetInArrayTable = %q, %v; want %q", res.Doc, err, want)
	}
	if got, want := UnsetInArrayTable(bom+user, "board", 0)("path"), "[[board]]\n"; got != want {
		t.Errorf("UnsetInArrayTable = %q, want %q", got, want)
	}
}

// The mark is dropped once, at the start of the file, and nowhere else.
func TestOnlyALeadingByteOrderMarkIsDropped(t *testing.T) {
	path := writePointer(t, "board = \"/b/"+bom+"x\"\n")
	if p, _, err := LoadPointer(path); err != nil || p.Board != "/b/"+bom+"x" {
		data, _ := os.ReadFile(path)
		t.Errorf("LoadPointer(%q) = %+v, %v; want the mark inside the value kept", data, p, err)
	}
	if _, _, err := LoadBytes([]byte(bom+bom+"mode = \"shared\"\n"), "config.toml"); err == nil {
		t.Error("a second mark is no TOML, and was read past")
	}
}
