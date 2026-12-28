package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestSyncTrailerShape(t *testing.T) {
	tr := syncTrailer(context.Background(), "", "/tmp/some board")
	if !strings.HasPrefix(tr, "Furrow-sync: ") {
		t.Fatalf("trailer = %q, want the Furrow-sync: prefix", tr)
	}
	if strings.Contains(tr, "\n") {
		t.Errorf("a git trailer is one line, got %q", tr)
	}
	if host, err := os.Hostname(); err == nil && host != "" && !strings.Contains(tr, "host="+host) {
		t.Errorf("trailer %q missing host=%s", tr, host)
	}
	if want := "pid=" + strconv.Itoa(os.Getpid()); !strings.Contains(tr, want) {
		t.Errorf("trailer %q missing %s", tr, want)
	}
	// dir stays LAST so a space inside it cannot split an earlier field.
	if !strings.HasSuffix(tr, " dir=/tmp/some board") {
		t.Errorf("trailer %q must end with the dir field", tr)
	}
	if len(parentChain(context.Background(), 4)) > 0 && !strings.Contains(tr, "via=") {
		t.Errorf("trailer %q missing via= although the ancestry walk works here", tr)
	}

	// A dirless call (defensive) drops the field instead of writing dir=.
	if tr := syncTrailer(context.Background(), "", ""); strings.Contains(tr, "dir=") {
		t.Errorf("empty dir must be omitted, got %q", tr)
	}
}

// The sync commit says who synced, when the process has a name. A name is one
// word: whitespace or a control character in it would split the line's fields,
// so a name that holds one is left out.
func TestSyncTrailerCarriesTheWriterName(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"tommy", "thread-7", "0f3c9a1e-5b2d-4c7e-9a41-2f6d8e0b1c3a", "畝", "a@b:c/d"} {
		if tr := syncTrailer(ctx, name, "/tmp/some board"); !strings.Contains(tr, " as="+name+" dir=/tmp/some board") {
			t.Errorf("trailer %q must carry as=%s just before dir", tr, name)
		}
	}
	for _, name := range []string{"", "two words", " a", "a\tb", "line\nbreak", "a\u00a0b", "a\x07"} {
		if tr := syncTrailer(ctx, name, "/tmp/b"); strings.Contains(tr, "as=") || strings.Contains(tr, "\n") {
			t.Errorf("trailer for the name %q = %q: a name that is not one word must be left out", name, tr)
		}
	}
}

func TestNormalizeComm(t *testing.T) {
	for in, want := range map[string]string{
		"zsh":              "zsh",
		"Code Helper (Plu": "Code_Helper_(Plu",
		"  a \t b  ":       "a_b",
	} {
		if got := normalizeComm(in); got != want {
			t.Errorf("normalizeComm(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParentChainWalks(t *testing.T) {
	chain := parentChain(context.Background(), 4)
	if len(chain) > 4 {
		t.Fatalf("chain %v longer than the cap", chain)
	}
	// The test process was launched by SOMETHING, so an empty chain on a
	// platform that exposes a parent pid is a defect in the walk, not in the
	// environment.
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if len(chain) == 0 {
			// Claude Code's Bash sandbox refuses to start ps. That refusal is
			// the one thing that excuses an empty chain: a ps that starts,
			// whatever it answers, leaves the walk to blame.
			err := exec.Command("ps", "-p", strconv.Itoa(os.Getppid())).Run()
			if errors.Is(err, fs.ErrPermission) {
				t.Skipf("this environment refuses to start ps: %v", err)
			}
			t.Fatal("empty ancestry on a platform where /proc or ps works")
		}
	}
	for _, c := range chain {
		if c == "" || strings.ContainsAny(c, "\n< \t") {
			t.Errorf("comm %q would corrupt the via= field (spaces must be normalized to _)", c)
		}
	}
}
