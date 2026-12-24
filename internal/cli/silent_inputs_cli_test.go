package cli

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// The inputs t-sgar found answered at exit 0 though furrow had not read them
// as written.

// Two -q values were joined before they were read, so a quote left open in one
// was closed by the other and two broken queries passed as one.
func TestEachQueryFlagIsReadAlone(t *testing.T) {
	initStore(t)
	addTask(t, "task 1")
	for _, cmd := range [][]string{{"ls"}, {"next"}, {"search", "task"}, {"stats"}, {"revisit"}, {"done"}, {"set", "--value", "1"}, {"move", "backlog"}} {
		fe, _ := runErr(t, append(cmd, "-q", "title:'task", "-q", "1'")...)
		if fe == nil || fe.Kind != core.KindQueryParse || !strings.Contains(fe.Msg, "unterminated quote") {
			t.Errorf("%v: want query-parse for the open quote, got %+v", cmd, fe)
		}
	}
	// The offset counts over the queries joined by a space, as it does for a
	// term that parses and does not bind.
	for _, second := range []string{"value:", "value:x"} {
		fe, _ := runErr(t, "ls", "-q", "is:open", "-q", " ", "-q", second)
		if fe == nil {
			t.Fatalf("-q %q must be refused", second)
		}
		if d, _ := fe.Details.(map[string]any); d["term"] != second || d["offset"] != len("is:open ") {
			t.Errorf("-q is:open -q %q: details = %+v, want offset %d", second, fe.Details, len("is:open "))
		}
	}
}
