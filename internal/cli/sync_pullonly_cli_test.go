package cli

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/gittest"
)

// `sync --pull-only` says what it left: the summary line ends in the counts,
// the JSON carries them under `unpublished` with complete:false, and stderr
// names the command that publishes them — in both modes, stdout staying pure.
func TestSyncPullOnlySaysWhatItLeftUnpublished(t *testing.T) {
	git := gittest.GitOrSkip(t)
	t.Setenv(app.EnvBoard, "")

	origin := t.TempDir()
	gitAt := func(dir string, args ...string) string { return gittest.RunGit(t, git, dir, args...) }
	gitAt(origin, "init", "-q", "--bare", "-b", "main")
	boardRoot := filepath.Join(t.TempDir(), "central")
	gitAt(filepath.Dir(boardRoot), "clone", "-q", origin, boardRoot)
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gitAt(boardRoot, "config", kv[0], kv[1])
	}
	if _, err := app.Init(boardRoot); err != nil {
		t.Fatal(err)
	}
	gitAt(boardRoot, "add", "-A")
	gitAt(boardRoot, "commit", "-q", "-m", "board")
	gitAt(boardRoot, "push", "-q", "-u", "origin", "main")
	t.Setenv(app.EnvDir, filepath.Join(boardRoot, app.DirName))
	t.Chdir(boardRoot)
	published := strings.TrimSpace(gitAt(boardRoot, "rev-parse", "HEAD"))

	// Nothing of its own: the clean line, no note, and the complete object.
	sout, se := mustSplit(t, "sync", "--pull-only")
	if got, want := strings.SplitN(sout, "\n", 2)[0], "sync: committed=false pulled=true pushed=false conflict=false"; got != want {
		t.Errorf("summary line = %q, want %q", got, want)
	}
	if strings.Contains(se, "--pull-only") {
		t.Errorf("a checkout with nothing unpublished must print no note, got %q", se)
	}

	addTask(t, "written, not synced")
	files := len(strings.Fields(strings.ReplaceAll(gitAt(boardRoot, "status", "--porcelain", "-uall", "--", app.DirName), "?? ", "")))

	sout, se = mustSplit(t, "sync", "--pull-only")
	wantLine := "sync: committed=false pulled=true pushed=false conflict=false unpublished_files=" + strconv.Itoa(files)
	if got := strings.SplitN(sout, "\n", 2)[0]; got != wantLine {
		t.Errorf("summary line = %q, want %q", got, wantLine)
	}
	wantNote := "note: --pull-only published nothing, and this checkout holds " + strconv.Itoa(files) + " changed board file(s) the remote lacks — a plain `furrow sync` publishes them"
	if !strings.Contains(se, wantNote) {
		t.Errorf("stderr = %q, want the note %q", se, wantNote)
	}

	sout, se = mustSplit(t, "sync", "--pull-only", "--json")
	var prog struct {
		Committed   bool `json:"committed"`
		Pushed      bool `json:"pushed"`
		Complete    bool `json:"complete"`
		Unpublished *struct {
			Commits int `json:"commits"`
			Files   int `json:"files"`
		} `json:"unpublished"`
	}
	if err := json.Unmarshal([]byte(sout), &prog); err != nil {
		t.Fatalf("stdout is not pure JSON: %v\n%s", err, sout)
	}
	if prog.Committed || prog.Pushed || prog.Complete || prog.Unpublished == nil || prog.Unpublished.Commits != 0 || prog.Unpublished.Files != files {
		t.Errorf("progress = %s; want nothing committed or pushed, complete:false and unpublished {commits 0, files %d}", sout, files)
	}
	if !strings.Contains(se, wantNote) {
		t.Errorf("--json stderr = %q, want the same note", se)
	}
	if got := strings.TrimSpace(gitAt(boardRoot, "rev-parse", "HEAD")); got != published {
		t.Errorf("HEAD moved to %s: a pull-only sync must commit nothing", got)
	}

	// The plain sync the note names publishes it, and the next pull-only is clean.
	mustRun(t, "sync")
	sout = mustRun(t, "sync", "--pull-only", "--json")
	if !strings.Contains(sout, `"complete": true`) || strings.Contains(sout, `"unpublished"`) {
		t.Errorf("after a plain sync, pull-only must be complete with no unpublished key:\n%s", sout)
	}
}

// The flags that shape the commit have nothing to shape under --pull-only:
// each is refused beside it, exit 2, rather than silently dropped.
func TestSyncPullOnlyRefusesTheCommitFlags(t *testing.T) {
	initStore(t)
	for _, args := range [][]string{
		{"sync", "--pull-only", "-m", "triage"},
		{"sync", "--pull-only", "--include-body", "t-k3m9p"},
		{"sync", "--pull-only", "--all-bodies"},
	} {
		fe, _ := runErr(t, args...)
		if fe == nil || exitOf(fe) != 2 || !strings.Contains(fe.Msg, "pull-only") {
			t.Errorf("%v: want exit 2 naming --pull-only, got %+v", args, fe)
		}
	}
}
