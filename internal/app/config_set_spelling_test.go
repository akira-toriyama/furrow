package app

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// One [[board]], two spellings of a --board ref: an editor types the config
// precomposed (NFC) while a path tab-completed from a directory Finder wrote
// arrives decomposed (NFD), and `config set --user --board` compared them as
// strings — exit 2, "matches no [[board]] entry", with candidates that printed
// the ref back (t-gce1). The match is textual, so every pairing runs on every
// disk; spellings and spelledName are board_spelling_test.go's.

// entryHolds reports whether the n-th (1-based) [[board]] table of doc sets
// line.
func entryHolds(doc string, n int, line string) bool {
	tables := strings.Split(doc, "[[board]]")
	return n < len(tables) && strings.Contains(tables[n], line)
}

func TestConfigSetUserBoardRefMatchesEitherSpelling(t *testing.T) {
	for _, c := range spellings {
		for _, r := range spellings {
			t.Run("config="+c.name+"/ref="+r.name, func(t *testing.T) {
				cfg, ref := c.form.String(spelledName), r.form.String(spelledName)
				// The second entry's path holds the first's, so a ref the
				// exact arm missed would be ambiguous in the substring arm.
				body := testutil.BoardEntry("/w/"+cfg+"/.furrow", "", "/w/"+cfg+"/code") +
					testutil.BoardEntry("/w/"+cfg+"/.furrow-old", "", "/w/"+cfg+"/old")
				for _, by := range []struct{ name, ref string }{
					{"path", "/w/" + ref + "/.furrow"},
					{"scope", "/w/" + ref + "/code"},
					{"substring", ref + "/code"},
				} {
					path := testutil.UserConfig(t, body)
					ed, err := ConfigSetUser(by.ref, "autocommit", "true")
					if err != nil || len(ed.Changed) != 1 {
						t.Fatalf("--board by %s: %v %+v; want the first entry edited", by.name, err, ed)
					}
					doc, _ := os.ReadFile(path)
					if !entryHolds(string(doc), 1, "autocommit = true") || entryHolds(string(doc), 2, "autocommit") {
						t.Errorf("--board by %s edited the wrong entry:\n%s", by.name, doc)
					}
				}
			})
		}
	}
}

// Two entries whose paths differ only in the spelling are both exact for a ref
// spelled either way: named as an ambiguity, never one edited silently.
func TestConfigSetUserNamesEntriesThatDifferOnlyInSpelling(t *testing.T) {
	path := testutil.UserConfig(t, testutil.BoardEntry("/w/"+norm.NFC.String(spelledName)+"/.furrow", "", "/one")+
		testutil.BoardEntry("/w/"+norm.NFD.String(spelledName)+"/.furrow", "", "/two"))
	before, _ := os.ReadFile(path)
	for _, r := range spellings {
		_, err := ConfigSetUser("/w/"+r.form.String(spelledName)+"/.furrow", "autocommit", "true")
		fe := core.AsError(err)
		if fe == nil || fe.Code != core.CodeValidation || len(fe.Candidates) != 2 {
			t.Fatalf("ref %s = %+v; want an ambiguity naming both entries", r.name, err)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("a refused set wrote the file")
	}
}
