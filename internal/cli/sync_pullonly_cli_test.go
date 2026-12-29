package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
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
	if _, err := initBoard(boardRoot); err != nil {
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

// The notes after a --pull-only sync tell the two kinds of leftover apart: the
// commits and the files furrow wrote, which a plain sync publishes, and the
// hand-edited bodies it leaves, which take --include-body. The plain sync was
// named for all of them, and it left the bodies where they were (t-96t1). The
// commands are typed here as the notes print them, and leave nothing behind.
func TestSyncPullOnlyNamesACommandForEachLeftover(t *testing.T) {
	git := gittest.GitOrSkip(t)
	const pending = " body edit(s) left uncommitted — commit yours with `furrow sync --include-body <id>` ("
	command := regexp.MustCompile("`furrow (sync[^`]*)`")

	for _, tc := range []struct {
		name          string
		commit, write bool // a commit made by hand; a new task, and a note on a published one
		hand          int  // hand-edited bodies
	}{
		{name: "hand-edited bodies alone", hand: 2},
		{name: "what furrow wrote alone", write: true},
		{name: "both", write: true, hand: 1},
		{name: "both and a commit", commit: true, write: true, hand: 1},
		{name: "a commit and a hand-edited body", commit: true, hand: 1},
	} {
		for _, standalone := range []bool{false, true} {
			board := "shared"
			if standalone {
				board = "standalone"
			}
			t.Run(tc.name+"/"+board, func(t *testing.T) {
				var root string
				if standalone {
					root = initStandaloneBoard(t)
				} else {
					root = initGitBoard(t)
				}
				gitAt := func(args ...string) string { return gittest.RunGit(t, git, root, args...) }
				noted := addTask(t, "noted")
				edited := []string{addTask(t, "edited"), addTask(t, "edited too")}[:tc.hand]
				slices.Sort(edited)
				mustRun(t, "sync")

				var held []string
				if tc.commit {
					mustRun(t, "set", noted, "--value", "3")
					gitAt("add", "-A")
					gitAt("commit", "-q", "-m", "by hand")
					if !standalone { // there is no remote that lacks it
						held = append(held, "1 commit(s)")
					}
				}
				files := tc.hand
				if tc.write {
					addTask(t, "new")
					mustRun(t, "note", noted, "furrow wrote this")
					mustRun(t, "set", noted, "--value", "4")       // a note in the same second leaves the shard as it was
					held = append(held, "4 changed board file(s)") // two shards, two bodies
					files += 4
				}
				for _, id := range edited {
					path := filepath.Join(root, app.DirName, "bodies", id+".md")
					if err := os.WriteFile(path, []byte("# edited\n\nby hand\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}

				var want []string
				switch what := strings.Join(held, " and "); {
				case what == "":
				case standalone:
					want = append(want, "--pull-only committed nothing, and this checkout holds "+what+" — a plain `furrow sync` commits them")
				default:
					want = append(want, "--pull-only published nothing, and this checkout holds "+what+" the remote lacks — a plain `furrow sync` publishes them")
				}
				if tc.hand > 0 {
					want = append(want, strconv.Itoa(tc.hand)+pending+strings.Join(edited, ", ")+
						"); --all-bodies commits ALL dirty bodies and is safe only on a checkout that is yours alone")
				}
				_, human := mustSplit(t, "sync", "--pull-only")
				sout, se := mustSplit(t, "sync", "--pull-only", "--json")
				for _, stderr := range []string{human, se} {
					if got := stderrNotes(stderr); !slices.Equal(got, want) {
						t.Errorf("notes = %q\nwant %q", got, want)
					}
				}
				var prog app.SyncProgress
				if err := json.Unmarshal([]byte(sout), &prog); err != nil {
					t.Fatalf("stdout is not pure JSON: %v\n%s", err, sout)
				}
				if u := prog.Unpublished; prog.Complete || u == nil || u.Files != files || !slices.Equal(u.PendingBodies, edited) || len(prog.PendingBodies) != 0 {
					t.Errorf("progress = %s\nwant complete:false, and unpublished with %d files, %v of them pending bodies", sout, files, edited)
				}

				for _, m := range command.FindAllStringSubmatch(se, -1) {
					mustRun(t, strings.Fields(strings.ReplaceAll(m[1], "<id>", strings.Join(edited, ",")))...)
				}
				if sout := mustRun(t, "sync", "--pull-only", "--json"); !strings.Contains(sout, `"complete": true`) || strings.Contains(sout, `"unpublished"`) {
					t.Errorf("the commands the notes name left something:\n%s", sout)
				}
				if left := gitAt("status", "--porcelain"); left != "" {
					t.Errorf("git status after them:\n%s", left)
				}
				if !standalone {
					if ahead := strings.TrimSpace(gitAt("rev-list", "--count", "origin/main..HEAD")); ahead != "0" {
						t.Errorf("%s commit(s) not pushed after them", ahead)
					}
				}
			})
		}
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
