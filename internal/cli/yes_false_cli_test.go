package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// --yes=false never writes, on every command that has --yes: the call is a
// preview, or, where the command has none and would write at once, a refusal
// (`done <id> --yes=false` closed the task).
func TestYesFalseNeverWrites(t *testing.T) {
	freezeClock(t)
	initStore(t)
	epic := addEpicWithAnchor(t, "has a follower", "2026-11-21")
	quiet := addEpicWithAnchor(t, "has none", "2026-11-21")
	task := addTask(t, "one", "-e", epic, "--due", "2026-11-20", "--follows", epic)
	finished := addTask(t, "finished", "-e", epic)
	addTask(t, "waited for it", "-e", epic, "--dep", finished)
	alone := addTask(t, "finished, and no dep of another")
	mustRun(t, "done", finished, alone)
	current := os.Getenv(app.EnvDir)

	previews := map[string][]string{
		"done":     {"-q", "id:" + task},
		"move":     {"-q", "id:" + task, "backlog"},
		"set":      {"-q", "id:" + task, "--value", "3"},
		"rm":       {task},
		"epic rm":  {quiet},
		"epic set": {epic, "--anchor", "2026-11-28"},
		"archive":  {alone},
		"tidy":     {"--done-deps"},
		"upgrade":  {},
	}
	eachFlag(newRootCmd(), func(path string, _ *cobra.Command, f *pflag.Flag) {
		if _, ok := previews[path]; f.Name == "yes" && !ok {
			t.Errorf("`%s` has --yes: add what --yes=false does", path)
		}
	})
	for path, rest := range previews {
		dir := current
		if path == "upgrade" {
			dir = v13Board(t)
		}
		before := boardBytes(t, dir)
		call := append([]string{"--json"}, append(strings.Fields(path), rest...)...)
		args := append(slices.Clone(call), "--yes=false")
		out := mustRun(t, args...)
		if !strings.Contains(out, `"dry_run": true`) {
			t.Errorf("%v does not say it is a preview:\n%s", args, out)
		}
		if boardBytes(t, dir) != before {
			t.Errorf("%v wrote the board", args)
		}
		// The control: on a copy of the board, the same call with --yes writes.
		scratch := filepath.Join(t.TempDir(), app.DirName)
		if err := os.CopyFS(scratch, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
		t.Setenv(app.EnvDir, scratch)
		before = boardBytes(t, scratch)
		mustRun(t, append(call, "--yes")...)
		if boardBytes(t, scratch) == before {
			t.Errorf("%v has nothing to preview: with --yes it writes nothing", call)
		}
		t.Setenv(app.EnvDir, current)
	}

	before := boardBytes(t, current)
	for _, args := range [][]string{
		{"done", task},
		{"move", task, "backlog"},
		{"set", task, "--value", "3"},
		{"epic", "set", quiet, "--goal", "g"},
		{"epic", "set", quiet, "--anchor", "2026-11-28"}, // no follower: nothing to preview
	} {
		args = append(args, "--yes=false")
		if fe, _ := runErr(t, args...); fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "--yes") {
			t.Errorf("%v: want exit 2, got %+v", args, fe)
		}
	}
	if boardBytes(t, current) != before {
		t.Error("a refused --yes=false wrote the board")
	}
	mustRun(t, "epic", "set", quiet, "--anchor", "2026-11-28", "--yes")
}
