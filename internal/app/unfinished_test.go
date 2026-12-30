package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/store/fsstore"
)

// The tests of a write that stops part-way (t-0b42, items 7 and 8). Each
// builds a board, copies it, and runs one write on a copy as a furrow process
// that is killed before its first file, before its second, and so on to the
// last; after each kill the same write is run again by a new process. The
// board must then be, byte for byte, what the write leaves when nothing stops
// it. The same is asked of a write whose n-th file fails.

// killedWrite is the panic that stands for a kill.
type killedWrite struct{}

// openFixed opens the board at dir at the tests' fixed instant.
func openFixed(t *testing.T, dir string) *App {
	t.Helper()
	a := openBoard(t, dir)
	a.Clock = &fixedClock{t: defaultNow}
	return a
}

// asProcess runs write the way one furrow command does — a fresh open, the
// board lock held from before the first read — with cut asked before each
// file changes. It returns whether write was killed (a killedWrite panic out
// of cut), the notes the command queued, and write's error.
func asProcess(t *testing.T, dir string, cut func(path string) error, write func(*App) error) (killed bool, notes []string, err error) {
	t.Helper()
	a := openFixed(t, dir)
	unlock, lerr := a.LockBoard(context.Background())
	if lerr != nil {
		t.Fatal(lerr)
	}
	// The operating system drops a dead process's lock; nothing else of it
	// is cleaned up here.
	defer unlock()
	a.Store.(*fsstore.Store).CutWrites(cut)
	defer func() {
		notes = a.TakeNotes()
		if r := recover(); r != nil {
			if _, ok := r.(killedWrite); !ok {
				panic(r)
			}
			killed = true
		}
	}()
	return false, nil, write(a)
}

// locked is a holding the board lock until the test ends, as a command that
// writes holds it from before its first read (LockBoard): only then is a write
// of several files that fails put back (App.whole). The record of such a write
// is kept in .local/, which is made here, so that a test comparing the store
// around the write does not count it.
func locked(t *testing.T, a *App) *App {
	t.Helper()
	if err := ensureLocalDir(a.Dir); err != nil {
		t.Fatal(err)
	}
	unlock, err := a.LockBoard(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	return a
}

// beforeFile is a cut that acts just before the n-th file changes.
func beforeFile(n int, act func() error) func(string) error {
	seen := 0
	return func(string) error {
		if seen++; seen == n {
			return act()
		}
		return nil
	}
}

// copyBoard copies the board at src into a new temp dir.
func copyBoard(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	return dst
}

// boardNow reads the shards, the epics and the bodies of the board at dir,
// with each task and epic the write created renamed: an occurrence after the
// task it was minted from, anything else after its title. Such an id is drawn
// at random, and two runs of one write differ in nothing else.
func boardNow(t *testing.T, dir string, base map[string][]byte) map[string]string {
	t.Helper()
	raw := boardFiles(t, filepath.Join(dir, DirName))
	var ids []string
	titles := map[string]string{}
	for name, data := range raw {
		if _, old := base[name]; old {
			continue
		}
		stem, isShard := strings.CutSuffix(name, ".json")
		if id, ok := strings.CutPrefix(stem, "tasks/"); ok && isShard {
			ids = append(ids, id)
			if task, err := core.UnmarshalTask(data); err == nil {
				titles[id] = task.Title
			}
		} else if id, ok := strings.CutPrefix(stem, "epics/"); ok && isShard {
			ids = append(ids, id)
			if epic, err := core.UnmarshalEpic(data); err == nil {
				titles[id] = epic.Title
			}
		}
	}
	sort.Strings(ids)
	// Two tasks minted from one must not fold into one name: that is the
	// fork a close run twice leaves. Nor two of one title: an add run twice.
	rename, minted := map[string]string{}, map[string]int{}
	for _, id := range ids {
		prev, ok := core.PreviousLink(string(raw["bodies/"+id+".md"]))
		if !ok {
			minted[titles[id]]++
			rename[id] = fmt.Sprintf("<new %d: %s>", minted[titles[id]], titles[id])
			continue
		}
		minted[prev]++
		rename[id] = fmt.Sprintf("<occurrence %d of %s>", minted[prev], prev)
	}
	out := map[string]string{}
	for name, data := range raw {
		text := string(data)
		for _, id := range ids {
			name, text = strings.ReplaceAll(name, id, rename[id]), strings.ReplaceAll(text, id, rename[id])
		}
		out[name] = text
	}
	return out
}

// diffBoards names the files two boards disagree on.
func diffBoards(got, want map[string]string) string {
	var lines []string
	for name, w := range want {
		if g, ok := got[name]; !ok {
			lines = append(lines, "missing "+name)
		} else if g != w {
			lines = append(lines, "differs "+name+":\n--- got\n"+g+"--- want\n"+w)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			lines = append(lines, "extra "+name+":\n"+got[name])
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// checkRunsAgain asks the contract of write on the board at base, which it
// leaves untouched. files is how many files the write changes.
func checkRunsAgain(t *testing.T, base string, files int, write func(*App) error) {
	t.Helper()
	before := boardFiles(t, filepath.Join(base, DirName))
	untouched := boardNow(t, base, before)

	ref := copyBoard(t, base)
	if _, _, err := asProcess(t, ref, nil, write); err != nil {
		t.Fatalf("the write itself: %v", err)
	}
	want := boardNow(t, ref, before)
	if reflect.DeepEqual(want, untouched) {
		t.Fatal("the write changed nothing: the test asks nothing")
	}

	for n := 1; ; n++ {
		dir := copyBoard(t, base)
		killed, _, _ := asProcess(t, dir, beforeFile(n, func() error { panic(killedWrite{}) }), write)
		if !killed {
			if n-1 != files {
				t.Fatalf("the write changed %d files, want %d: a write that is one file needs no record, and one of more must be cut at each", n-1, files)
			}
			break
		}
		_, notes, err := asProcess(t, dir, nil, write)
		if err != nil {
			t.Fatalf("killed before file %d: the same write, run again: %v", n, err)
		}
		if d := diffBoards(boardNow(t, dir, before), want); d != "" {
			t.Errorf("killed before file %d, then run again: the board is not what the write leaves when nothing stops it:\n%s", n, d)
		}
		told := strings.Contains(strings.Join(notes, "\n"), "stopped before it finished")
		if told != (n > 1) {
			t.Errorf("killed before file %d: the next write says an earlier one was undone = %v, want %v (notes %q)", n, told, n > 1, notes)
		}
	}

	for n := 1; n <= files; n++ {
		dir := copyBoard(t, base)
		_, _, err := asProcess(t, dir, beforeFile(n, func() error { return errors.New("disk full") }), func(a *App) error {
			err := write(a)
			// The CLI asks this of a failed command (noteWriteFindings).
			if f, ferr := a.WriteFindings(); ferr != nil || f.OverLimit != "" || len(f.LintErrors) > 0 {
				t.Errorf("file %d fails: the write was put back, and yet it reports on a board it left: %+v (err %v)", n, f, ferr)
			}
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("file %d fails: the write returned %v, want its failure", n, err)
		}
		if d := diffBoards(boardNow(t, dir, before), untouched); d != "" {
			t.Errorf("file %d fails: the board is not as the write found it:\n%s", n, d)
		}
		if _, err := os.Stat(filepath.Join(dir, DirName, localDir, unfinishedWrite)); !os.IsNotExist(err) {
			t.Errorf("file %d fails: an undone write leaves no record (stat err = %v)", n, err)
		}
		if _, notes, err := asProcess(t, dir, nil, write); err != nil || len(notes) != 0 {
			t.Fatalf("file %d fails, then run again: err %v, notes %q", n, err, notes)
		}
		if d := diffBoards(boardNow(t, dir, before), want); d != "" {
			t.Errorf("file %d fails, then run again: not what the write leaves when nothing stops it:\n%s", n, d)
		}
	}
}

// seriesBoard is a board with n repeating tasks and as many plain ones, in a
// fresh temp dir; it returns the dir and the ids, the repeating ones first.
func seriesBoard(t *testing.T, n int) (dir string, ids []string) {
	t.Helper()
	dir = t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	a := openFixed(t, dir)
	for i := 0; i < n; i++ {
		ids = append(ids, mustAdd(t, a, "water the plants", AddOpts{Repos: []string{"o/r"}, Due: "2027-01-01", Repeat: "daily"}).ID)
	}
	for i := 0; i < n; i++ {
		ids = append(ids, mustAdd(t, a, "one-off", AddOpts{Repos: []string{"o/r"}}).ID)
	}
	return dir, ids
}

// Item 8: the close of a repeating task writes the occurrence's body, its
// shard and the closed shard. Stopped after the closed shard alone, the
// series was gone — a closed task carries no rule, so the re-run minted
// nothing — and lint had only an orphan body to show for it.
func TestCloseOfARepeatingTaskStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir, ids := seriesBoard(t, 1)
	checkRunsAgain(t, dir, 3, func(a *App) error {
		_, _, err := a.DoneMany(ids[:1], nil)
		return err
	})
}

// A batch close with a note: six bodies (two occurrences, a note on each of
// the four tasks), two new shards and four closed ones. A note is not
// idempotent, so a run that stopped after the bodies must not leave them
// annotated for the re-run to annotate again.
func TestBatchCloseWithANoteStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir, ids := seriesBoard(t, 2)
	checkRunsAgain(t, dir, 12, func(a *App) error {
		_, _, err := a.DoneMany(ids, ptr("done for the week"))
		return err
	})
}

// The other two closes: `set --lane done` and an `apply` directive's.
func TestSetAndApplyClosesStoppedPartWayRunAgain(t *testing.T) {
	t.Parallel()
	dir, ids := seriesBoard(t, 1)
	checkRunsAgain(t, dir, 3, func(a *App) error {
		_, _, _, err := a.Set(ids[0], SetOpts{Lane: ptr("done")})
		return err
	})
	checkRunsAgain(t, dir, 3, func(a *App) error {
		_, _, err := a.moveOne(ids[0], "done")
		return err
	})
}

// Item 7: an anchor move writes every follower and then the epic. Stopped
// between two of them, the epic still carried the old day, and the re-run
// moved the followers that had already moved by the same days again.
func TestAnchorMoveStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	a := openFixed(t, dir)
	e, err := a.EpicAdd("launch", EpicAddOpts{Anchor: "2027-01-10"})
	if err != nil {
		t.Fatal(err)
	}
	for _, due := range []string{"2027-01-01", "2027-01-02", "2027-01-03", "2027-01-04", "2027-01-05"} {
		mustAdd(t, a, "follower", AddOpts{Repos: []string{"o/r"}, Epic: e.ID, Due: due, Follows: e.ID})
	}
	checkRunsAgain(t, dir, 6, func(a *App) error {
		_, _, plan, err := a.EpicSet(e.ID, EpicSetOpts{Anchor: ptr("2027-01-20")})
		if err == nil && len(plan.Moves) != 5 {
			t.Errorf("the move moved %d followers, want all 5: a re-run must find the board the first run found", len(plan.Moves))
		}
		return err
	})
	// With a rename, the heading of the body lands between the followers and
	// the epic. Failing at any of the seven files leaves all of them as found:
	// the followers that had moved, and a heading that would otherwise read
	// as hand-written to every later rename.
	checkRunsAgain(t, dir, 7, func(a *App) error {
		_, _, _, err := a.EpicSet(e.ID, EpicSetOpts{Anchor: ptr("2027-01-20"), Title: ptr("relaunch")})
		return err
	})
}

// `epic done --activate` writes a line in each epic's body and then each
// epic's shard, four files in four store calls. Stopped after the first or
// the third, the re-run wrote that epic's line a second time; with a note,
// stopped after the second, the closed epic got its note twice.
func TestEpicDoneActivateStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	a := openFixed(t, dir)
	cur, err := a.EpicAdd("this quarter", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.EpicMove([]string{cur.ID}, a.EpicLanes().Active, EpicMoveOpts{}); err != nil {
		t.Fatal(err)
	}
	next, err := a.EpicAdd("next quarter", EpicAddOpts{})
	if err != nil {
		t.Fatal(err)
	}
	// A member: a write that forgot the epics it had put back would report
	// this task's epic as missing.
	mustAdd(t, a, "member", AddOpts{Repos: []string{"o/r"}, Epic: next.ID})
	for _, note := range []string{"", "shipped"} {
		checkRunsAgain(t, dir, 4, func(a *App) error {
			_, err := a.EpicDone(cur.ID, EpicMoveOpts{Note: note, Activate: &next.ID})
			return err
		})
	}
}

// A shift by days over a selection is one store call of several shards, and
// as little idempotent as the anchor move: the store records it by itself.
func TestDueShiftOverASelectionStoppedPartWayRunsAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := Init(dir); err != nil {
		t.Fatal(err)
	}
	a := openFixed(t, dir)
	var ids []string
	for _, due := range []string{"2027-01-01", "2027-01-02", "2027-01-03"} {
		ids = append(ids, mustAdd(t, a, "dated", AddOpts{Repos: []string{"o/r"}, Due: due}).ID)
	}
	checkRunsAgain(t, dir, 3, func(a *App) error {
		_, _, err := a.SetMany(ids, SetOpts{DueShift: ptr("+7d")})
		return err
	})
}

// A file changed by hand between the stop and the next write is not put
// back, and the note names it apart from the ones that were.
func TestUndoneWriteNamesTheFilesItPutBackAndTheOnesItKept(t *testing.T) {
	t.Parallel()
	dir, ids := seriesBoard(t, 1)
	done := func(a *App) error {
		_, _, err := a.DoneMany(ids[:1], ptr("done"))
		return err
	}
	if killed, _, _ := asProcess(t, dir, beforeFile(4, func() error { panic(killedWrite{}) }), done); !killed {
		t.Fatal("the close ended before its fourth file")
	}
	body := filepath.Join(dir, DirName, "bodies", ids[0]+".md")
	if err := os.WriteFile(body, []byte("# rewritten by hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, notes, err := asProcess(t, dir, nil, func(a *App) error { _, err := a.load(); return err })
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 {
		t.Fatalf("notes = %q, want the one about the undone write", notes)
	}
	for _, want := range []string{"stopped before it finished", "the 2 files it had changed are back as they were", "one more was changed again since and is left as it is (bodies/" + ids[0] + ".md)", "read it, then run that write's command again"} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("the note lacks %q:\n%s", want, notes[0])
		}
	}
	if got, _ := os.ReadFile(body); string(got) != "# rewritten by hand\n" {
		t.Errorf("the hand edit was overwritten: %q", got)
	}
}

// A record this furrow cannot read refuses the command before it reads the
// board, in the words the lock's own refusal uses for what is left, and lets
// the lock go.
func TestRecordThatCannotBeReadRefusesTheWrite(t *testing.T) {
	t.Parallel()
	dir, ids := seriesBoard(t, 1)
	local := filepath.Join(dir, DirName, localDir)
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(local, unfinishedWrite)
	if err := os.WriteFile(record, []byte("furrow unfinished write v9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := boardFiles(t, filepath.Join(dir, DirName))

	a := openFixed(t, dir)
	_, err := a.LockBoard(context.Background())
	fe := core.AsError(err)
	if fe == nil || fe.Code != core.CodeInternal {
		t.Fatalf("LockBoard = %v, want an internal error", err)
	}
	for _, want := range []string{"could not be undone", record, "this command read and wrote nothing — re-run it"} {
		if !strings.Contains(fe.Msg, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, fe.Msg)
		}
	}
	if a.boardLock != nil {
		t.Error("a refused command still holds the board lock")
	}
	if !reflect.DeepEqual(boardFiles(t, filepath.Join(dir, DirName)), before) {
		t.Error("a refused command changed the board")
	}

	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if _, _, err := asProcess(t, dir, nil, func(a *App) error {
		_, _, err := a.DoneMany(ids[:1], nil)
		return err
	}); err != nil {
		t.Fatalf("with the record gone the write goes through: %v", err)
	}
}

// Where nothing undoes a stopped write — a board whose lock cannot be had is
// not guarded — the order of the files is all there is. A close stopped
// before its last file leaves the task open beside the occurrence it minted,
// and the re-run mints a second: two tasks carrying one rule, which lint
// reports. The other order left a closed task, no occurrence and nothing to
// report, and the series was gone.
func TestCloseStoppedPartWayOnAnUnguardedStoreLeavesAForkLintReports(t *testing.T) {
	t.Parallel()
	dir, ids := seriesBoard(t, 1)
	a := openFixed(t, dir)
	func() {
		defer func() {
			if _, ok := recover().(killedWrite); !ok {
				t.Fatal("the close ended before its third file")
			}
		}()
		a.Store.(*fsstore.Store).CutWrites(beforeFile(3, func() error { panic(killedWrite{}) }))
		_, _, _ = a.DoneMany(ids[:1], nil)
	}()

	a = openFixed(t, dir)
	if _, _, err := a.DoneMany(ids[:1], nil); err != nil {
		t.Fatal(err)
	}
	idx, err := a.load()
	if err != nil {
		t.Fatal(err)
	}
	var carrying []string
	for _, task := range idx.Tasks {
		if task.Repeat != "" {
			carrying = append(carrying, task.ID)
		}
	}
	if len(carrying) != 2 {
		t.Fatalf("%d tasks carry the rule, want the two occurrences: %v", len(carrying), carrying)
	}
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	if len(problemsWithCode(ps, "repeat-fork")) == 0 {
		t.Errorf("lint must report the fork, got %v", ps)
	}
}
