package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// commitAndPush publishes files, whatever put them there: a sync commits no new
// file it does not know.
func commitAndPush(t *testing.T, git, clone string, files map[string]string) {
	t.Helper()
	for name := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(clone, name)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, clone, files)
	gittest.RunGit(t, git, clone, "add", "-A")
	gittest.RunGit(t, git, clone, "commit", "-qm", "files")
	gittest.RunGit(t, git, clone, "push", "-q")
}

// git reads the path of a command as a pattern. A step that named one attached
// file by a name such as `shot [1].txt` took upstream's version of `shot 1.txt`
// too, over what was written there and published nowhere (t-k04f). The step is
// typed here as printed.
func TestSyncStepWritesOverTheFileItNamesAlone(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("windows has no file of these names")
	}
	for _, names := range [][2]string{{"shot [1].txt", "shot 1.txt"}, {"shot*.txt", "shot-b.txt"}, {"shot?.txt", "shot1.txt"}} {
		for _, mode := range []string{"plain", "--pull-only"} {
			t.Run(names[0]+", "+mode, func(t *testing.T) {
				t.Parallel()
				git, cloneA, cloneB := setupClones(t)
				id := mustAdd(t, openBoard(t, cloneA), "one", AddOpts{}).ID
				assets := ".furrow/bodies/assets/" + id + "-"
				named, beside := assets+names[0], assets+names[1]
				commitAndPush(t, git, cloneA, map[string]string{named: "shared\n", beside: "shared\n"})
				syncGoesOn(t, git, cloneB)

				writeFiles(t, cloneA, map[string]string{named: "upstream's\n"})
				syncGoesOn(t, git, cloneA)
				writeFiles(t, cloneB, map[string]string{named: "this checkout's\n", beside: "only here\n"})

				fe := syncStopsAs(t, git, cloneB, mode == "--pull-only")
				steps := printedSteps(fe.Msg)
				want := "git -C " + toplevel(t, cloneB) + " checkout @{u} -- ':(literal)" + named + "'"
				again := "furrow sync"
				if mode == "--pull-only" {
					again += " " + mode
				}
				if !slices.Equal(steps, []string{want, again}) {
					t.Fatalf("the message prints the commands %q; want %q, then %q:\n%s", steps, want, again, fe.Msg)
				}
				if out, err := typeStep(t, git, cloneB, steps[0]); err != nil {
					t.Fatalf("%s: %v\n%s", steps[0], err, out)
				}
				if got := readFile(t, cloneB, named); got != "upstream's\n" {
					t.Errorf("%s = %q; want upstream's version", named, got)
				}
				if got := readFile(t, cloneB, beside); got != "only here\n" {
					t.Errorf("%s = %q; want what this checkout wrote", beside, got)
				}

				goesThrough(t, cloneB, mode == "--pull-only")
				sameBoards(t, git, cloneA, cloneB)
				if got := readFile(t, cloneA, beside); got != "only here\n" {
					t.Errorf("%s = %q in the other clone; want what this checkout wrote", beside, got)
				}
			})
		}
	}
}

// The stops over files that are not the board's name them the same way, and
// where the reader puts the name in, the mark is printed around the placeholder.
func TestStrandedConflictStepsReadNoPattern(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("windows has no file of these names")
	}
	const named, beside = "notes?.md", "notes1.md"
	for _, tc := range []struct {
		name, here string // here is B's version of the named file, "" for removed
		step, want string // the step typed, up to the file, and the named file after it
	}{
		{"discard this checkout's change", "from B\n", " checkout HEAD -- ", "from A\n"},
		{"take this checkout's version", "from B\n", " checkout 'stash@{0}' -- ", "from B\n"},
		{"take this checkout's removal", "", " rm -- ", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			git, cloneA, cloneB := setupClones(t)
			commitAndPush(t, git, cloneA, map[string]string{named: "base\n", beside: "base\n"})
			syncGoesOn(t, git, cloneB)
			commitAndPush(t, git, cloneA, map[string]string{named: "from A\n"})
			writeFiles(t, cloneB, map[string]string{named: tc.here, beside: "only here\n"})
			if tc.here == "" {
				if err := os.Remove(filepath.Join(cloneB, named)); err != nil {
					t.Fatal(err)
				}
			}

			_, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != core.KindSyncStashStranded {
				t.Fatalf("Sync = %v; want sync-stash-stranded", err)
			}
			typed := strings.ReplaceAll(fe.Msg, "<path>", named)
			runPrinted(t, git, typed, tc.step+"':(literal)"+named+"'")
			if got, err := os.ReadFile(filepath.Join(cloneB, named)); string(got) != tc.want || (tc.want == "") != os.IsNotExist(err) {
				t.Errorf("%s = %q, %v; want %q", named, got, err, tc.want)
			}
			if got := readFile(t, cloneB, beside); got != "only here\n" {
				t.Errorf("%s = %q; want this checkout's edit", beside, got)
			}
		})
	}
}

// A board can sit in a directory whose name git reads as a pattern: the
// config.toml of the board beside it went back to upstream's too.
func TestSyncStepsStayInABoardWhoseDirectoryIsAPattern(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("windows has no directory of this name")
	}
	git, cloneA, cloneB := setupClones(t)
	const named, beside = "b?", "b1"
	for _, dir := range []string{named, beside} {
		if err := os.Mkdir(filepath.Join(cloneA, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Init(filepath.Join(cloneA, dir)); err != nil {
			t.Fatal(err)
		}
	}
	commitAndPush(t, git, cloneA, nil)
	gittest.RunGit(t, git, cloneB, "pull", "-q", "--rebase")
	defineMeta(t, filepath.Join(cloneA, named), "weather", "string")
	commitAndPush(t, git, cloneA, nil)
	defineMeta(t, filepath.Join(cloneB, named), "paths", "array")
	defineMeta(t, filepath.Join(cloneB, beside), "only_here", "string")

	_, err := openBoard(t, filepath.Join(cloneB, named)).Sync(context.Background(), SyncOpts{PullOnly: true})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindSyncConflict {
		t.Fatalf("Sync --pull-only = %v; want sync-conflict", err)
	}
	config := "/.furrow/config.toml"
	if want := " diff HEAD @{u} -- ':(literal)" + named + config + "'`"; !strings.Contains(fe.Msg, want) {
		t.Errorf("the message lacks %q:\n%s", want, fe.Msg)
	}
	runPrinted(t, git, fe.Msg, " checkout @{u} -- ")
	if got := readFile(t, cloneB, named+config); !strings.Contains(got, "[meta.weather]") || strings.Contains(got, "[meta.paths]") {
		t.Errorf("%s is not upstream's:\n%s", named+config, got)
	}
	if got := readFile(t, cloneB, beside+config); !strings.Contains(got, "[meta.only_here]") {
		t.Errorf("%s lost what was defined there", beside+config)
	}

	// The restore of a lost meta.json, with the one of the board beside lost too.
	b := openBoard(t, filepath.Join(cloneB, named))
	for _, dir := range []string{named, beside} {
		if err := os.Remove(filepath.Join(cloneB, dir, ".furrow", "meta.json")); err != nil {
			t.Fatal(err)
		}
	}
	_, err = b.Sync(context.Background(), SyncOpts{PullOnly: true})
	if fe = core.AsError(err); fe == nil || fe.Kind != core.KindMetaMissing {
		t.Fatalf("Sync = %v; want meta-missing", err)
	}
	runPrinted(t, git, fe.Msg, " restore --source=HEAD --staged --worktree -- ")
	if _, err := os.Stat(filepath.Join(cloneB, named, ".furrow", "meta.json")); err != nil {
		t.Errorf("the lost meta.json is not back: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cloneB, beside, ".furrow", "meta.json")); !os.IsNotExist(err) {
		t.Errorf("the step restored the meta.json of the board beside too: %v", err)
	}
}

// The step for a file the index lost stages that file alone.
func TestTrackAgainStepAddsTheFileItNamesAlone(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("windows has no file of this name")
	}
	const named, beside = "notes?.md", "notes1.md"
	git, clone, _ := setupClones(t)
	commitAndPush(t, git, clone, map[string]string{named: "notes\n", beside: "notes\n"})
	gittest.RunGit(t, git, clone, "rm", "-q", "--cached", "--", ":(literal)"+named)
	writeFiles(t, clone, map[string]string{beside: "an edit\n"})
	a := openBoard(t, clone)
	a.sleep = func(time.Duration) {}
	_, err := a.Sync(context.Background(), SyncOpts{})
	fe := core.AsError(err)
	if fe == nil || fe.Kind != core.KindGitFailed {
		t.Fatalf("Sync = %v; want git-failed", err)
	}
	runPrinted(t, git, fe.Msg, " add -- ':(literal)"+named+"'")
	if got := gittest.RunGit(t, git, clone, "status", "--porcelain"); got != " M "+beside+"\n" {
		t.Errorf("status after the step = %q; want the edit of %s left out of the index", got, beside)
	}
}

// A shard's path is quoted once: a second time, git was handed the quotes as
// part of the name, and found no such file.
func TestCloseRemedyQuotesAShardsPathOnce(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"my board/.furrow/tasks/t-k3m9p.json":     "'my board/.furrow/tasks/t-k3m9p.json'",
		"my board [1]/.furrow/tasks/t-k3m9p.json": "':(literal)my board [1]/.furrow/tasks/t-k3m9p.json'",
	} {
		msg := closeRemedy("/r", []closeDispute{{ID: "t-k3m9p", Path: path, Take: true}}, false, false)
		if want = "`git -C /r checkout @{u} -- " + want + "`"; !strings.Contains(msg, want) {
			t.Errorf("the remedy lacks %s:\n%s", want, msg)
		}
	}
}

// Two boards of one repository, `b [1]/.furrow` and `b 1/.furrow`. git reads
// the path of the first as a pattern, which takes in the second: a sync of the
// first committed and pushed the config.toml the second had not published,
// with its own (t-rxzd). A sync commits the files of its own board alone, and
// leaves the board beside it as it was.
func TestSyncCommitsItsOwnBoardAloneBesideOneItsPathTakesIn(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	origin := t.TempDir()
	gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
	clone := filepath.Join(t.TempDir(), "c")
	gittest.RunGit(t, git, filepath.Dir(clone), "clone", "-q", origin, clone)
	for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
		gittest.RunGit(t, git, clone, "config", kv[0], kv[1])
	}
	named, beside := filepath.Join(clone, "b [1]"), filepath.Join(clone, "b 1")
	for _, dir := range []string{named, beside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Init(dir); err != nil {
			t.Fatal(err)
		}
	}
	gittest.RunGit(t, git, clone, "add", "-A")
	gittest.RunGit(t, git, clone, "commit", "-qm", "boards")
	gittest.RunGit(t, git, clone, "push", "-q", "-u", "origin", "main")

	for dir, repo := range map[string]string{named: "o/one", beside: "o/two"} {
		if _, err := openBoard(t, dir).ConfigSetBoard("default_repo", repo); err != nil {
			t.Fatal(err)
		}
	}
	id := mustAdd(t, openBoard(t, beside), "a task of the board beside", AddOpts{}).ID
	status := func() []string {
		// -z: the line format quotes a path that holds a space.
		out := gittest.RunGit(t, git, clone, "status", "--porcelain", "-z", "-uall")
		return slices.Sorted(strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00"))
	}
	left := []string{" M b 1/.furrow/config.toml", "?? b 1/.furrow/bodies/" + id + ".md", "?? b 1/.furrow/tasks/" + id + ".json"}
	if got, want := status(), slices.Insert(slices.Clone(left), 1, " M b [1]/.furrow/config.toml"); !slices.Equal(got, want) {
		t.Fatalf("status before the sync = %q; want %q", got, want)
	}

	p, err := openBoard(t, named).Sync(context.Background(), SyncOpts{})
	if err != nil || !p.Committed || !p.Pushed {
		t.Fatalf("Sync of %s = %+v, %v; want it committed and pushed", named, p, err)
	}
	committed := strings.Split(strings.TrimSuffix(gittest.RunGit(t, git, clone, "show", "--name-only", "--format=", "-z", "HEAD"), "\x00"), "\x00")
	if want := []string{"b [1]/.furrow/config.toml"}; !slices.Equal(committed, want) {
		t.Errorf("the sync committed %q; want its own board's file alone, %q", committed, want)
	}
	if got := status(); !slices.Equal(got, left) {
		t.Errorf("status after the sync = %q; want the board beside it as it was, %q", got, left)
	}
}

// A board in a directory whose name git quotes in a listing (a quote, a
// backslash, a tab), or which begins with a space. The paths in conflict were
// read from the plain listing, quoted and trimmed, so none was a shard of the
// board: two clones that wrote two fields of one task stopped as a
// sync-conflict, where the merge by field takes both. The listings of what a
// side changed were read the same way, so nothing of a pull was reported, and a
// fork of a series was published with exit 0 (t-rxzd).
func TestSyncMergesByFieldUnderADirectoryNameGitQuotes(t *testing.T) {
	names := []string{" lead"}
	if runtime.GOOS != "windows" { // no file of these names there
		names = append(names, `we"ird`, `back\slash`, "ta\tb")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			git := gittest.GitOrSkip(t)
			origin := t.TempDir()
			gittest.RunGit(t, git, origin, "init", "-q", "--bare", "-b", "main")
			clone := func(as string) (top, board string) {
				top = filepath.Join(t.TempDir(), as)
				gittest.RunGit(t, git, filepath.Dir(top), "clone", "-q", origin, top)
				for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@e"}} {
					gittest.RunGit(t, git, top, "config", kv[0], kv[1])
				}
				return top, filepath.Join(top, name)
			}
			topA, boardA := clone("a")
			if err := os.MkdirAll(boardA, 0o755); err != nil {
				t.Fatal(err)
			}
			if _, err := Init(boardA); err != nil {
				t.Fatal(err)
			}
			gittest.RunGit(t, git, topA, "add", "-A")
			gittest.RunGit(t, git, topA, "commit", "-qm", "board")
			gittest.RunGit(t, git, topA, "push", "-q", "-u", "origin", "main")
			id := mustAdd(t, openBoard(t, boardA), "one", AddOpts{}).ID
			syncGoesOn(t, git, boardA)
			_, boardB := clone("b")

			two, three := 2, 3
			if _, _, _, err := openBoard(t, boardA).Set(id, SetOpts{Value: &two}); err != nil {
				t.Fatal(err)
			}
			syncGoesOn(t, git, boardA)
			if _, _, _, err := openBoard(t, boardB).Set(id, SetOpts{Effort: &three}); err != nil {
				t.Fatal(err)
			}
			b := openBoard(t, boardB)
			p, err := b.Sync(context.Background(), SyncOpts{})
			if err != nil || !p.Pushed || p.Conflict {
				t.Fatalf("Sync = %+v, %v; want it to go through", p, err)
			}
			if len(p.Incoming) != 1 || p.Incoming[0].ID != id {
				t.Errorf("incoming = %+v; want the task upstream wrote", p.Incoming)
			}
			if got := stored(t, b, id); got.Value == nil || *got.Value != 2 || got.Effort == nil || *got.Effort != 3 {
				t.Errorf("the task after the sync = value %v, effort %v; want upstream's 2 and this checkout's 3", got.Value, got.Effort)
			}

			// Each clone closes one repeating task, and each close mints an
			// occurrence of its own. Neither was seen in the listing of what a
			// side had added, and both went out as open carriers of the series.
			rep := mustAddRepeating(t, openBoard(t, boardA), "water", "2027-01-04", "daily", AddOpts{}).ID
			syncGoesOn(t, git, boardA)
			syncGoesOn(t, git, boardB)
			for _, dir := range []string{boardA, boardB} {
				if _, err := openBoard(t, dir).Done(rep); err != nil {
					t.Fatal(err)
				}
			}
			syncGoesOn(t, git, boardA)
			p, err = openBoard(t, boardB).Sync(context.Background(), SyncOpts{})
			if fe := core.AsError(err); fe == nil || fe.Kind != core.KindSyncConflict || !p.Conflict || !strings.Contains(fe.Msg, "each minted an occurrence from the same task ("+rep) {
				t.Errorf("Sync after both clones closed %s = %+v, %v; want the stop over the fork of its series", rep, p, err)
			}
		})
	}
}
