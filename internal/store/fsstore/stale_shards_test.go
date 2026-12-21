package fsstore

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// An epic shard as a pre-v7 furrow wrote it: no `deps`, `standing` or `pinned`
// (the central board's e-0007, verbatim but for the title). Fixed bytes, not
// produced by the code under test.
const preV7Epic = `{
  "id": "e-0007",
  "title": "an old epic",
  "goal": "",
  "active": false,
  "labels": [
    "web"
  ],
  "repos": [
    "akira-toriyama/vista"
  ],
  "meta": {},
  "created": "2026-06-25T02:57:43Z",
  "updated": "2026-07-16T08:36:29Z",
  "closed": "2026-07-16T08:36:29Z",
  "body": "bodies/e-0007.md"
}
`

func writeShard(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// StaleEpicShards names exactly the shards a re-save would change: not the one
// the marshaller wrote, not one filed under another id's name (re-saving it
// would write a second file), and nothing on a store with no epics/.
func TestStaleEpicShards(t *testing.T) {
	s, root := epicStore(t)
	if got, err := s.StaleEpicShards(); err != nil || got != nil {
		t.Fatalf("no epics/: got %v, %v; want nil, nil", got, err)
	}
	if err := s.Save(&core.Index{Tasks: []core.Task{}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEpic(epicNamed("e-fresh", "written today")); err != nil {
		t.Fatal(err)
	}
	writeShard(t, filepath.Join(root, "epics", "e-0007.json"), preV7Epic)
	writeShard(t, filepath.Join(root, "epics", "e-misfiled.json"), preV7Epic)

	got, err := s.StaleEpicShards()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"e-0007"}; !reflect.DeepEqual(got, want) {
		t.Errorf("stale = %v, want %v", got, want)
	}

	// Listing is a read: the old shard is still the old bytes.
	if b, _ := os.ReadFile(filepath.Join(root, "epics", "e-0007.json")); string(b) != preV7Epic {
		t.Errorf("StaleEpicShards wrote the shard:\n%s", b)
	}

	// A shard that does not parse fails the call, as it fails LoadEpics, and
	// the error says which file.
	writeShard(t, filepath.Join(root, "epics", "e-torn.json"), "{")
	_, err = s.StaleEpicShards()
	if err == nil {
		t.Fatal("an unparsable epic shard must fail the listing")
	}
	if want := "epics/e-torn.json: "; !strings.HasPrefix(err.Error(), want) {
		t.Errorf("the error must lead with the store-relative shard path (%s): %v", want, err)
	}
	if ce := core.AsError(err); ce == nil || ce.Kind != core.KindValidation {
		t.Errorf("a parse failure stays a validation error: %+v", ce)
	}
}

// Load and the epic loads name the shard that does not parse, as
// StaleEpicShards does: core's decoder sees bytes, and its error alone says
// "task shard is not valid JSON" for whichever of the board's files it was.
func TestLoadNamesTheShardThatDoesNotParse(t *testing.T) {
	root := t.TempDir()
	s := New(root, lanes, "t-", "e-", 4)
	if err := s.Save(&core.Index{Tasks: []core.Task{mkTask("t-good", "fine", "ready", 100)}}); err != nil {
		t.Fatal(err)
	}
	writeShard(t, filepath.Join(root, "tasks", "t-torn.json"), "<<<<<<< HEAD\n{}\n")
	writeShard(t, filepath.Join(root, "epics", "e-torn.json"), "{")

	check := func(name string, err error, where, subject string) {
		t.Helper()
		ce := core.AsError(err)
		if ce == nil || ce.Kind != core.KindValidation || ce.Subject != subject || !strings.HasPrefix(ce.Msg, where+": ") {
			t.Errorf("%s: want a validation error about %s leading with %q, got %+v", name, subject, where+": ", err)
		}
	}
	_, err := s.Load()
	check("Load", err, "tasks/t-torn.json", "t-torn")
	_, err = s.LoadEpics()
	check("LoadEpics", err, "epics/e-torn.json", "e-torn")
	_, _, err = s.LoadEpic("e-torn")
	check("LoadEpic", err, "epics/e-torn.json", "e-torn")
}
