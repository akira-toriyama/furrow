package cli

import (
	"strings"
	"testing"
)

// t-hs4a: `set` owes the human reader the disclosure its --json envelope
// carries — a respaced lane is said on stderr in every mode, never only under
// --json. The note was computed inside the batch emitter's JSON branch, so the
// human run respaced a lane without a word; runCLI captured only stdout, so no
// test could see the silence.

func TestCLISetRespaceNoteInHumanMode(t *testing.T) {
	initStore(t)
	a := addTask(t, "a")
	b := addTask(t, "b")
	c := addTask(t, "c")
	// Exhaust the gap between a and b.
	for _, seed := range [][]string{{"set", a, "--priority", "10"}, {"set", b, "--priority", "11"}} {
		if _, code := run(t, seed...); code != 0 {
			t.Fatalf("seed %v failed", seed)
		}
	}
	stdout, stderr, code := runSplit(t, "set", c, "--before", b)
	if code != 0 {
		t.Fatalf("set --before exit = %d:\n%s%s", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "respaced") {
		t.Errorf("human set --before that respaced the lane must say so on stderr, got %q", stderr)
	}
}
