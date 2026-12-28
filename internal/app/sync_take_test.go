package app

import (
	"strings"
	"testing"
)

// Two values too long for the line are cut around the first place they differ,
// so that what the message prints is never the same text twice.
func TestBothValuesShowWhereTheyDiffer(t *testing.T) {
	t.Parallel()
	same := strings.Repeat("あ", 80)
	for _, tc := range []struct{ name, upstream, local, wantUpstream, wantLocal string }{
		{"short values stay whole", `"a"`, "unset", `"a"`, "unset"},
		{"they differ past the cut", same + "x" + same, same + "y",
			"…" + strings.Repeat("あ", 30) + "x" + strings.Repeat("あ", 29) + "…", "…" + strings.Repeat("あ", 30) + "y"},
		{"they differ at the start", "x" + same, "unset", "x" + strings.Repeat("あ", 59) + "…", "unset"},
		{"one goes on where the other ends", same, same + "x", "…" + strings.Repeat("あ", 30), "…" + strings.Repeat("あ", 30) + "x"},
	} {
		if got := bothValues(tc.upstream, tc.local); got != [2]string{tc.wantUpstream, tc.wantLocal} {
			t.Errorf("%s: bothValues = %q", tc.name, got)
		}
	}
}

// A title often holds backticks, and the span that prints its command has to
// say where the command ends.
func TestCodeSpanOutlastsTheBackticksInside(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string]string{
		"furrow set t-1 --value 3":           "`furrow set t-1 --value 3`",
		"furrow set t-1 --title '`ls` goes'": "``furrow set t-1 --title '`ls` goes'``",
		"furrow set t-1 --title '``'":        "```furrow set t-1 --title '``'```",
	} {
		if got := codeSpan(cmd); got != want {
			t.Errorf("codeSpan(%q) = %s, want %s", cmd, got, want)
		}
	}
}
