package fsstore

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// outside is what lies beside a store and is none of its business: a file
// and an empty directory. No call of the store may read one or change one.
type outside struct {
	dir    string // holds the two below and nothing else
	secret string // a file
	empty  string // a directory with nothing in it
}

const secretText = "SECRET\n"

// besideStore plants an outside next to the store's directory, so a link in
// the store reaches it by "../outside/..." from the store, relative as git
// writes one.
func besideStore(t *testing.T, s *Store) outside {
	t.Helper()
	o := outside{dir: filepath.Join(filepath.Dir(s.root), "outside")}
	o.secret, o.empty = filepath.Join(o.dir, "secret.txt"), filepath.Join(o.dir, "empty")
	if err := os.MkdirAll(o.empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(o.secret, []byte(secretText), 0o644); err != nil {
		t.Fatal(err)
	}
	return o
}

// untouched fails the test when the outside is not as besideStore left it.
func (o outside) untouched(t *testing.T) {
	t.Helper()
	if got, err := os.ReadFile(o.secret); err != nil || string(got) != secretText {
		t.Errorf("the file outside the store holds %q (%v), want it as it was", got, err)
	}
	if got := entries(t, o.empty); len(got) != 0 {
		t.Errorf("the directory outside the store holds %v, want nothing", got)
	}
	if got := entries(t, o.dir); !slices.Equal(got, []string{"empty", "secret.txt"}) {
		t.Errorf("beside the store there is %v, want what was there", got)
	}
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

// link plants a symbolic link at name, a path under the store, in place of
// whatever is there.
func link(t *testing.T, s *Store, name, target string) {
	t.Helper()
	at := filepath.Join(s.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(at); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// isLink reports whether name, a path under the store, is still a link.
func isLink(t *testing.T, s *Store, name string) bool {
	t.Helper()
	fi, err := os.Lstat(filepath.Join(s.root, filepath.FromSlash(name)))
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

// refused fails the test unless err is the refusal of a name that leaves the
// store, about the link at subject, and its message gives away nothing of
// the file outside.
func refused(t *testing.T, what, subject string, err error) {
	t.Helper()
	ce := core.AsError(err)
	if ce == nil || ce.Kind != core.KindSymlinkEscape || ce.Code != core.CodeValidation {
		t.Errorf("%s: got %v, want it refused with kind %s (exit 2)", what, err, core.KindSymlinkEscape)
		return
	}
	if ce.Subject != subject {
		t.Errorf("%s: the refusal is about %q, want the link %q", what, ce.Subject, subject)
	}
	if strings.Contains(ce.Msg, strings.TrimSpace(secretText)) {
		t.Errorf("%s: the refusal quotes the file outside: %s", what, ce.Msg)
	}
}

// seeded returns a store holding one task with a body, one epic and one
// asset: every kind of file a link can stand in for.
func seeded(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{mkTask("t-0001", "one", "ready", 100)}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBody("t-0001", "# one\n"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEpic(epicNamed("e-0001", "an epic")); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAssetRaw("t-0001-a.png", []byte("png")); err != nil {
		t.Fatal(err)
	}
	return s
}

// A file or a directory of the store that is a symbolic link out of it is
// refused by every call that would read or write through it, and the file or
// the directory outside is as it was. A shared board is what `git pull`
// wrote, and git writes a link where a commit holds one: followed, a link
// from bodies/<id>.md showed a file of the reader's machine, and one from
// bodies/assets took what `attach` wrote (t-mdv7).
//
// The refusal is told from every other failure by the text of the error
// os.Root returns (escapes): a Go whose text differs fails each case here.
func TestALinkOutOfTheStoreIsRefused(t *testing.T) {
	const toSecret, toEmpty = "../outside/secret.txt", "../outside/empty"
	changed := func() *core.Index {
		return &core.Index{Tasks: []core.Task{mkTask("t-0001", "renamed", "ready", 100)}}
	}
	cases := []struct {
		name   string
		at     string // the link's name in the store
		target string // relative to the link's directory
		calls  map[string]func(s *Store) error
	}{
		{"a body", "bodies/t-0001.md", "../" + toSecret, map[string]func(s *Store) error{
			"LoadBody":   func(s *Store) error { _, err := s.LoadBody("t-0001"); return err },
			"LoadBodies": func(s *Store) error { _, err := s.LoadBodies([]string{"t-0002", "t-0001"}); return err },
			"SaveBody":   func(s *Store) error { return s.SaveBody("t-0001", "mine\n") },
			"SaveBodies": func(s *Store) error { return s.SaveBodies(map[string]string{"t-0001": "mine\n", "t-0002": "two\n"}) },
			"DeleteBody": func(s *Store) error { return s.DeleteBody("t-0001") },
		}},
		{"bodies/", "bodies", toEmpty, map[string]func(s *Store) error{
			"LoadBody":    func(s *Store) error { _, err := s.LoadBody("t-0001"); return err },
			"LoadBodies":  func(s *Store) error { _, err := s.LoadBodies([]string{"t-0001"}); return err },
			"SaveBody":    func(s *Store) error { return s.SaveBody("t-0001", "mine\n") },
			"SaveBodies":  func(s *Store) error { return s.SaveBodies(map[string]string{"t-0001": "mine\n"}) },
			"ListBodyIDs": func(s *Store) error { _, err := s.ListBodyIDs(); return err },
			"SaveAsset":   func(s *Store) error { _, err := s.SaveAsset("t-0001", "b.png", []byte("png")); return err },
		}},
		{"bodies/assets/", "bodies/assets", "../" + toEmpty, map[string]func(s *Store) error{
			"SaveAsset":    func(s *Store) error { _, err := s.SaveAsset("t-0001", "b.png", []byte("png")); return err },
			"SaveAssetRaw": func(s *Store) error { return s.SaveAssetRaw("t-0001-b.png", []byte("png")) },
			"LoadAsset":    func(s *Store) error { _, err := s.LoadAsset("t-0001-a.png"); return err },
			"DeleteAsset":  func(s *Store) error { return s.DeleteAsset("t-0001-a.png") },
			"ListAssets":   func(s *Store) error { _, err := s.ListAssets(); return err },
		}},
		{"an asset", "bodies/assets/t-0001-a.png", "../../" + toSecret, map[string]func(s *Store) error{
			"LoadAsset":    func(s *Store) error { _, err := s.LoadAsset("t-0001-a.png"); return err },
			"SaveAssetRaw": func(s *Store) error { return s.SaveAssetRaw("t-0001-a.png", []byte("png")) },
			"DeleteAsset":  func(s *Store) error { return s.DeleteAsset("t-0001-a.png") },
			"ListAssets":   func(s *Store) error { _, err := s.ListAssets(); return err },
		}},
		{"a task shard", "tasks/t-0001.json", "../" + toSecret, map[string]func(s *Store) error{
			"Load":         func(s *Store) error { _, err := s.Load(); return err },
			"Save":         func(s *Store) error { return s.Save(changed()) },
			"HasTaskShard": func(s *Store) error { _, err := s.HasTaskShard("t-0001"); return err },
		}},
		{"tasks/", "tasks", toEmpty, map[string]func(s *Store) error{
			"Load":         func(s *Store) error { _, err := s.Load(); return err },
			"Save":         func(s *Store) error { return s.Save(changed()) },
			"ListTaskIDs":  func(s *Store) error { _, err := s.ListTaskIDs(); return err },
			"HasTaskShard": func(s *Store) error { _, err := s.HasTaskShard("t-0001"); return err },
		}},
		{"an epic shard", "epics/e-0001.json", "../" + toSecret, map[string]func(s *Store) error{
			"LoadEpic":   func(s *Store) error { _, _, err := s.LoadEpic("e-0001"); return err },
			"LoadEpics":  func(s *Store) error { _, err := s.LoadEpics(); return err },
			"SaveEpic":   func(s *Store) error { return s.SaveEpic(epicNamed("e-0001", "renamed")) },
			"DeleteEpic": func(s *Store) error { return s.DeleteEpic("e-0001") },
		}},
		{"meta.json", "meta.json", toSecret, map[string]func(s *Store) error{
			"Load":            func(s *Store) error { _, err := s.Load(); return err },
			"Save":            func(s *Store) error { return s.Save(changed()) },
			"SaveBody":        func(s *Store) error { return s.SaveBody("t-0001", "mine\n") },
			"SetBoardVersion": func(s *Store) error { return s.SetBoardVersion(core.SchemaVersion) },
		}},
	}
	for _, c := range cases {
		for call, do := range c.calls {
			t.Run(c.name+"/"+call, func(t *testing.T) {
				s := seeded(t)
				o := besideStore(t, s)
				link(t, s, c.at, c.target)
				refused(t, call, c.at, do(s))
				o.untouched(t)
				if !isLink(t, s, c.at) {
					t.Errorf("%s is no longer the link it was: a refused call changed the store", c.at)
				}
			})
		}
	}
}

// The same holds inside a write of several files, which reads each file
// before it changes one (recordBefore): the read is refused, and the write
// changes nothing.
func TestARecordedWriteRefusesALinkOutOfTheStore(t *testing.T) {
	s, _ := guardedStore(t)
	o := besideStore(t, s)
	link(t, s, "bodies/t-0001.md", "../../outside/secret.txt")
	before := files(t, s)
	err := s.Whole(func() error {
		if err := s.SaveBody("t-0002", "two, changed\n"); err != nil {
			return err
		}
		return s.DeleteBody("t-0001")
	})
	refused(t, "DeleteBody in a recorded write", "bodies/t-0001.md", err)
	o.untouched(t)
	if after := files(t, s); !mapsEqual(before, after) {
		t.Errorf("the refused write left the store changed:\n before %v\n after  %v", before, after)
	}
}

// An absolute link is refused wherever it leads, a file of the store
// included: the root follows none, and a board other clones check out
// somewhere else has no use for one.
func TestAnAbsoluteLinkIsRefusedEvenInsideTheStore(t *testing.T) {
	s := seeded(t)
	if err := s.SaveBody("t-0002", "two\n"); err != nil {
		t.Fatal(err)
	}
	link(t, s, "bodies/t-0001.md", filepath.Join(s.root, "bodies", "t-0002.md"))
	_, err := s.LoadBody("t-0001")
	refused(t, "LoadBody", "bodies/t-0001.md", err)
}

// A relative link that stays inside the store is not refused: a read follows
// it, and a write puts a file where the link was, since a rename takes the
// name and never what the name points at. The file it pointed at keeps its
// bytes.
func TestALinkInsideTheStoreIsFollowedByAReadAndReplacedByAWrite(t *testing.T) {
	s := seeded(t)
	if err := s.SaveBody("t-0002", "two\n"); err != nil {
		t.Fatal(err)
	}
	link(t, s, "bodies/t-0001.md", "t-0002.md")
	if got, err := s.LoadBody("t-0001"); err != nil || got != "two\n" {
		t.Fatalf("LoadBody through the link = %q, %v; want the body it points at", got, err)
	}
	if err := s.SaveBody("t-0001", "one, again\n"); err != nil {
		t.Fatal(err)
	}
	if isLink(t, s, "bodies/t-0001.md") {
		t.Error("the write left the link in place")
	}
	if got, _ := s.LoadBody("t-0001"); got != "one, again\n" {
		t.Errorf("body after the write = %q", got)
	}
	if got, _ := s.LoadBody("t-0002"); got != "two\n" {
		t.Errorf("the body the link pointed at = %q, want it untouched", got)
	}
}

// A load reads a kind's shards, and LoadBodies its bodies, through one open
// of their directory, which refuses a link the store follows: one that leaves
// that directory and stays in the store. Such a file is read as it was read
// one file at a time, and so is every other: each body is what LoadBody
// answers, a missing one included.
func TestAReadOfManyFilesFollowsALinkThatStaysInTheStore(t *testing.T) {
	s := seeded(t)
	if err := s.Save(&core.Index{Tasks: []core.Task{
		mkTask("t-0001", "one", "ready", 100), mkTask("t-0002", "two", "ready", 200),
	}}); err != nil {
		t.Fatal(err)
	}
	for id, body := range map[string]string{"t-0002": "two\n", "t-0003": "three\n"} {
		if err := s.SaveBody(id, body); err != nil {
			t.Fatal(err)
		}
	}
	// Each file moves to kept/, a directory of the store beside its own, and a
	// link stands where it was.
	for _, name := range []string{"tasks/t-0002.json", "bodies/t-0002.md"} {
		kept := "kept/" + filepath.Base(name)
		if err := os.MkdirAll(filepath.Join(s.root, "kept"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(s.root, filepath.FromSlash(name)), filepath.Join(s.root, filepath.FromSlash(kept))); err != nil {
			t.Fatal(err)
		}
		link(t, s, name, "../"+kept)
	}
	link(t, s, "bodies/t-0004.md", "t-0003.md")

	idx, err := s.Load()
	if err != nil {
		t.Fatalf("Load with a shard that links into kept/: %v", err)
	}
	if got := []string{idx.Tasks[0].ID, idx.Tasks[len(idx.Tasks)-1].ID}; len(idx.Tasks) != 2 || got[0] != "t-0001" || got[1] != "t-0002" {
		t.Errorf("Load = %d tasks %v, want t-0001 and t-0002", len(idx.Tasks), got)
	}

	ids := []string{"t-0004", "t-0002", "t-0009", "t-0001", "t-0003", "t-0002"}
	got, err := s.LoadBodies(ids)
	if err != nil {
		t.Fatalf("LoadBodies: %v", err)
	}
	for i, id := range ids {
		want, err := s.LoadBody(id)
		if err != nil {
			t.Fatal(err)
		}
		if got[i] != want {
			t.Errorf("LoadBodies answers %q for %s, and LoadBody %q", got[i], id, want)
		}
	}
	if want := []string{"three\n", "two\n", "", "# one\n", "three\n", "two\n"}; !slices.Equal(got, want) {
		t.Errorf("LoadBodies(%v) = %q, want %q", ids, got, want)
	}
	if got, err := New(filepath.Join(s.root, "absent"), nil, "t-", "e-", 4).LoadBodies(ids[:2]); err != nil || !slices.Equal(got, []string{"", ""}) {
		t.Errorf("LoadBodies of a store that is not there = %q, %v; want no body and no error, as LoadBody answers", got, err)
	}
}

// Of several files a read of many cannot read, the error is the one reading
// them in order stops at: the first shard by name, whether it is the read
// that fails or the parse, and the first body in the order asked.
func TestAReadOfManyFilesFailsWithTheFirstFailure(t *testing.T) {
	s := seeded(t)
	var tasks []core.Task
	for _, id := range []string{"t-0001", "t-0002", "t-0003", "t-0004", "t-0005", "t-0006"} {
		tasks = append(tasks, mkTask(id, id, "ready", 100))
	}
	if err := s.Save(&core.Index{Tasks: tasks}); err != nil {
		t.Fatal(err)
	}
	// A directory where a file would be fails the read of it.
	asDir := func(name string) {
		t.Helper()
		at := filepath.Join(s.root, filepath.FromSlash(name))
		if err := os.RemoveAll(at); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(at, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	garbled := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(s.root, filepath.FromSlash(name)), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	garbled("tasks/t-0003.json")
	garbled("tasks/t-0005.json")
	if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), "t-0003.json") {
		t.Errorf("Load with t-0003 and t-0005 garbled failed with %v, want the error of t-0003.json", err)
	}
	garbled("tasks/t-0002.json")
	if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), "t-0002.json") {
		t.Errorf("Load with t-0002 garbled too failed with %v, want the error of t-0002.json", err)
	}

	for _, id := range []string{"t-0002", "t-0004", "t-0005"} {
		asDir("bodies/" + id + ".md")
	}
	for _, c := range []struct {
		ids   []string
		first string // the first of ids whose body cannot be read
	}{
		{[]string{"t-0001", "t-0005", "t-0002", "t-0004"}, "t-0005"},
		{[]string{"t-0004", "t-0001", "t-0002"}, "t-0004"},
		{[]string{"t-0009", "t-0003", "t-0002", "t-0005"}, "t-0002"},
	} {
		_, want := s.LoadBody(c.first)
		_, err := s.LoadBodies(c.ids)
		if want == nil || err == nil || err.Error() != want.Error() {
			t.Errorf("LoadBodies(%v) failed with %v, want what LoadBody(%s) fails with: %v", c.ids, err, c.first, want)
		}
	}
}

// A board's archive/ is a store of its own, and its directory is reached
// through the board (Inside): an archive/ that is a link out of the board is
// refused, where opened by its path it was followed and an archive wrote
// every shard, body and asset it moved into the directory outside.
func TestAStoreInsideABoardRefusesADirectoryThatLinksOutOfIt(t *testing.T) {
	board := seeded(t)
	o := besideStore(t, board)
	link(t, board, "archive", "../outside/empty")
	arc := New(filepath.Join(board.root, "archive"), lanes, "t-", "e-", 5)
	arc.Inside(board.root)

	calls := map[string]func() error{
		"Load":         func() error { _, err := arc.Load(); return err },
		"Save":         func() error { return arc.Save(&core.Index{Tasks: []core.Task{mkTask("t-0009", "nine", "done", 100)}}) },
		"LoadBody":     func() error { _, err := arc.LoadBody("t-0009"); return err },
		"SaveBody":     func() error { return arc.SaveBody("t-0009", "nine\n") },
		"SaveAssetRaw": func() error { return arc.SaveAssetRaw("t-0009-a.png", []byte("png")) },
		"LoadAsset":    func() error { _, err := arc.LoadAsset("t-0009-a.png"); return err },
		"ListAssets":   func() error { _, err := arc.ListAssets(); return err },
		"HasTaskShard": func() error { _, err := arc.HasTaskShard("t-0009"); return err },
	}
	for call, do := range calls {
		refused(t, call, "archive", do())
	}
	o.untouched(t)

	// A link inside an archive/ of the board's own is named as the board
	// names it, archive/ first: the hot store has a file of the same name.
	if err := os.Remove(filepath.Join(board.root, "archive")); err != nil {
		t.Fatal(err)
	}
	if err := arc.SaveBody("t-0009", "nine\n"); err != nil {
		t.Fatal(err)
	}
	link(t, arc, "bodies/t-0009.md", "../../../outside/secret.txt")
	_, err := arc.LoadBody("t-0009")
	refused(t, "LoadBody", "archive/bodies/t-0009.md", err)
	o.untouched(t)
}

// A store inside a board is otherwise the store it was: its directory is made
// by its first write and read back, and one that is not there yet is empty.
func TestAStoreInsideABoardReadsAndWritesItsOwnDirectory(t *testing.T) {
	board := seeded(t)
	arc := New(filepath.Join(board.root, "archive"), lanes, "t-", "e-", 5)
	arc.Inside(board.root)
	if idx, err := arc.Load(); err != nil || len(idx.Tasks) != 0 {
		t.Fatalf("an archive/ that is not there loads %v, %v; want an empty index", idx, err)
	}
	if held, err := arc.HasTaskShard("t-0009"); err != nil || held {
		t.Fatalf("HasTaskShard with no archive/ = %v, %v", held, err)
	}
	if err := arc.Save(&core.Index{Tasks: []core.Task{mkTask("t-0009", "nine", "done", 100)}}); err != nil {
		t.Fatal(err)
	}
	if err := arc.SaveBody("t-0009", "nine\n"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(board.root, "archive", "bodies", "t-0009.md")); err != nil || string(got) != "nine\n" {
		t.Errorf("archive/bodies/t-0009.md = %q, %v", got, err)
	}
	idx, err := arc.Load()
	if err != nil || len(idx.Tasks) != 1 || idx.Tasks[0].ID != "t-0009" {
		t.Errorf("the archive reads back %v, %v", idx, err)
	}
}

// An unfinished write is undone through the store's root too: a record names
// its files, and a name that has since become a link out of the store is
// refused, not written through.
func TestUndoingAnUnfinishedWriteRefusesALinkOutOfTheStore(t *testing.T) {
	s, _ := guardedStore(t)
	o := besideStore(t, s)
	stopped, err := killAt(s, 2, func() error {
		return s.SaveBodies(map[string]string{"t-0001": "one, changed\n", "t-0002": "two, changed\n"})
	})
	if !stopped || err != nil {
		t.Fatalf("the write was not stopped part-way: stopped=%v err=%v", stopped, err)
	}
	// What the write put at t-0001 now sits outside, behind a link.
	if err := os.WriteFile(o.secret, []byte("one, changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link(t, s, "bodies/t-0001.md", "../../outside/secret.txt")
	_, err = s.UndoUnfinished(recordName)
	refused(t, "UndoUnfinished", "bodies/t-0001.md", err)
	if got, _ := os.ReadFile(o.secret); string(got) != "one, changed\n" {
		t.Errorf("the undo wrote the file outside the store: %q", got)
	}
}

// WriteFileIn and ReadFileIn are the store's refusal for a caller that holds
// a directory and a name and no Store.
func TestWriteFileInAndReadFileInRefuseANameThatLeavesTheDirectory(t *testing.T) {
	s := seeded(t)
	o := besideStore(t, s)
	link(t, s, "bodies/t-0001.md", "../../outside/secret.txt")

	_, err := ReadFileIn(s.root, "bodies/t-0001.md")
	refused(t, "ReadFileIn", "bodies/t-0001.md", err)
	refused(t, "WriteFileIn", "bodies/t-0001.md", WriteFileIn(s.root, "bodies/t-0001.md", []byte("mine\n")))
	refused(t, "WriteFileIn with ..", "../outside/secret.txt", WriteFileIn(s.root, "../outside/secret.txt", []byte("mine\n")))
	o.untouched(t)

	if err := WriteFileIn(s.root, "bodies/t-0002.md", []byte("two\n")); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFileIn(s.root, "bodies/t-0002.md"); err != nil || string(got) != "two\n" {
		t.Errorf("a name inside the directory reads back %q, %v", got, err)
	}
}

// StatIn, MkdirAllIn and RemoveIn are the rest of what the app does in a
// board's directory without a Store (its .local/): each refuses a link out,
// and RemoveIn leaves the link where it is.
func TestTheRestOfTheInFunctionsRefuseANameThatLeavesTheDirectory(t *testing.T) {
	s := seeded(t)
	o := besideStore(t, s)
	link(t, s, ".local", "../outside/empty")
	link(t, s, "config.toml", "../outside/secret.txt")

	_, err := StatIn(s.root, ".local/unfinished-write")
	refused(t, "StatIn", ".local", err)
	refused(t, "MkdirAllIn", ".local", MkdirAllIn(s.root, ".local"))
	refused(t, "MkdirAllIn below", ".local", MkdirAllIn(s.root, ".local/sub"))
	refused(t, "RemoveIn", "config.toml", RemoveIn(s.root, "config.toml"))
	refused(t, "WriteFileIn", ".local", WriteFileIn(s.root, ".local/.gitignore", []byte("*\n")))
	o.untouched(t)
	if fi, err := os.Lstat(filepath.Join(s.root, "config.toml")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("RemoveIn took the link it refused (%v)", err)
	}

	if err := MkdirAllIn(s.root, "local/sub"); err != nil {
		t.Fatal(err)
	}
	if fi, err := StatIn(s.root, "local/sub"); err != nil || !fi.IsDir() {
		t.Errorf("a directory made inside reads back as %v, %v", fi, err)
	}
	if err := WriteFileIn(s.root, "local/sub/f", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := RemoveIn(s.root, "local/sub/f"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveIn(s.root, "local/sub/f"); err != nil {
		t.Errorf("removing a file that is not there: %v, want nil", err)
	}
}

// The record of an unfinished write is the app's, in .local/, and git commits
// a link there as anywhere else (`git add -f`). Behind a link out of the
// store, the record is not read — what it says would be put back into the
// board — nor made.
func TestTheRecordOfAWriteIsNotReachedThroughALinkOutOfTheStore(t *testing.T) {
	s, _ := guardedStore(t)
	o := besideStore(t, s)
	if err := os.WriteFile(filepath.Join(o.empty, "unfinished-write"), []byte(recordHeader+"bodies/t-0001.md\t-\t-\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link(t, s, ".local", "../outside/empty")

	_, err := s.UndoUnfinished(recordName)
	refused(t, "UndoUnfinished", ".local", err)
	refused(t, "a recorded write", ".local", s.SaveBodies(map[string]string{"t-0001": "one, changed\n", "t-0002": "two\n"}))
	if got, err := os.ReadFile(filepath.Join(s.root, "bodies", "t-0001.md")); err != nil || string(got) != "# one\n" {
		t.Errorf("the body the record names is %q (%v), want it as it was", got, err)
	}
	if _, err := os.Lstat(filepath.Join(s.root, "bodies", "t-0002.md")); !os.IsNotExist(err) {
		t.Errorf("the refused write made a body (%v)", err)
	}
	if got := entries(t, o.empty); !slices.Equal(got, []string{"unfinished-write"}) {
		t.Errorf("the directory outside holds %v, want the planted record alone", got)
	}
}

// The store reaches a file by a name under its root and never by a path:
// one os.ReadFile(filepath.Join(s.root, …)) follows a link out of the board
// again, and no test of a link fails for a call it does not make. This reads
// the package's source and fails for a call of a path-taking os function that
// is not listed here, with why each listed one takes a path.
func TestTheStoreOpensNoFileByPath(t *testing.T) {
	allowed := map[string][]string{
		// The store's directory itself, which is where the root starts.
		"open":    {"OpenRoot", "Stat"},
		"makeDir": {"MkdirAll", "OpenRoot"},
		// The user-level config, by its path (its doc says why).
		"WriteFileAtomic": {"OpenRoot", "Stat"},
		// The directory the ...In functions start their root at.
		"openIn": {"OpenRoot"},
	}
	byPath := map[string]bool{}
	for _, name := range []string{
		"Chdir", "Chmod", "Chown", "Chtimes", "CopyFS", "Create", "CreateTemp", "DirFS", "Lchown", "Link", "Lstat",
		"Mkdir", "MkdirAll", "MkdirTemp", "Open", "OpenFile", "OpenInRoot", "OpenRoot", "ReadDir", "ReadFile",
		"Readlink", "Remove", "RemoveAll", "Rename", "Stat", "Symlink", "Truncate", "WriteFile",
	} {
		byPath[name] = true
	}
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	found := map[string][]string{}
	for _, src := range sources {
		if strings.HasSuffix(src, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, src, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				x, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				if x.Name == "os" && byPath[sel.Sel.Name] {
					found[fn.Name.Name] = append(found[fn.Name.Name], sel.Sel.Name)
				}
				if x.Name == "filepath" && sel.Sel.Name == "EvalSymlinks" && fn.Name.Name != "WriteFileAtomic" {
					t.Errorf("%s calls filepath.EvalSymlinks: the store follows no link by path (root.go)", fn.Name.Name)
				}
				return true
			})
		}
	}
	for fn, calls := range found {
		slices.Sort(calls)
		calls = slices.Compact(calls)
		if !slices.Equal(calls, allowed[fn]) {
			t.Errorf("%s calls os.%s by path, and may call %v: a file of the store is reached through its root (root.go) — "+
				"use the store's readFile, stat, readDir, write or unlink, or list the call here with why it takes a path",
				fn, strings.Join(calls, ", os."), allowed[fn])
		}
	}
	for fn := range allowed {
		if _, ok := found[fn]; !ok {
			t.Errorf("%s is listed here and calls no os function by path: drop it from the list", fn)
		}
	}
}

// A staging file is named .tmp-<digits>, as os.CreateTemp named it: sync
// removes what a killed write left by that shape (the app's stagingPath), and
// so does the sync of a furrow that staged with os.CreateTemp.
func TestAStagingFileIsNamedAsSyncKnowsIt(t *testing.T) {
	s := seeded(t)
	tr, err := s.open()
	if err != nil {
		t.Fatal(err)
	}
	defer tr.close()
	shape := regexp.MustCompile(`^bodies/\.tmp-[0-9]+$`)
	for range 20 {
		tmp, err := tr.stage("bodies/t-0001.md", []byte("staged\n"))
		if err != nil {
			t.Fatal(err)
		}
		if !shape.MatchString(tmp) {
			t.Errorf("a staging file is named %q, want bodies/.tmp-<digits>", tmp)
		}
	}
}

// A file where a store's directory would be is a store with nothing in it,
// for the one call that asks without reading (HasTaskShard): an add must not
// fail on an archive/ that is a file. The root's own error for it is text
// alone (notDir).
func TestAFileWhereTheStoreWouldBeHoldsNoShard(t *testing.T) {
	board := seeded(t)
	if err := os.WriteFile(filepath.Join(board.root, "archive"), []byte("not a store"), 0o644); err != nil {
		t.Fatal(err)
	}
	inside := New(filepath.Join(board.root, "archive"), lanes, "t-", "e-", 5)
	inside.Inside(board.root)
	byPath := New(filepath.Join(board.root, "archive"), lanes, "t-", "e-", 5)
	for name, s := range map[string]*Store{"inside a board": inside, "by its path": byPath} {
		if held, err := s.HasTaskShard("t-0001"); err != nil || held {
			t.Errorf("%s: HasTaskShard = %v, %v; want no shard and no error", name, held, err)
		}
	}
}
