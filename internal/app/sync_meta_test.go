package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// defineMeta defines a meta key on a clone's board, as `furrow config set
// meta.<key>.type <type>` does.
func defineMeta(t *testing.T, clone, key, typ string) {
	t.Helper()
	if _, err := openBoard(t, clone).ConfigSetBoard("meta."+key+".type", typ); err != nil {
		t.Fatal(err)
	}
}

func setMeta(t *testing.T, clone, id string, meta map[string]string, rm ...string) {
	t.Helper()
	if _, _, _, err := openBoard(t, clone).Set(id, SetOpts{SetMeta: meta, RmMeta: rm}); err != nil {
		t.Fatal(err)
	}
}

// sync merges a task's meta key by key: two clones that set two keys both
// keep both, a key one side removed goes, and only one key set to two values
// stops, named meta.<key>. An array is one value: two lists that differ stop.
func TestSyncMergesATasksMetaKeyByKey(t *testing.T) {
	t.Parallel()
	git, cloneA, cloneB := setupClones(t)
	defineMeta(t, cloneA, "weather", "string")
	defineMeta(t, cloneA, "paths", "array")
	id := sharedTask(t, git, cloneA, cloneB, false)
	setMeta(t, cloneA, id, map[string]string{"weather": "cloudy"})
	syncGoesOn(t, git, cloneA)
	syncGoesOn(t, git, cloneB)

	setMeta(t, cloneA, id, map[string]string{"weather": "rain"})
	syncGoesOn(t, git, cloneA)
	setMeta(t, cloneB, id, map[string]string{"paths": `["docs"]`})
	b := syncGoesOn(t, git, cloneB)
	if got := metaOf(stored(t, b, id).Meta); got != `paths=["docs"] weather="rain"` {
		t.Errorf("after the merge: %s", got)
	}
	syncGoesOn(t, git, cloneA)

	setMeta(t, cloneA, id, map[string]string{"paths": `["docs","cmd"]`}, "weather")
	syncGoesOn(t, git, cloneA)
	setMeta(t, cloneB, id, map[string]string{"paths": `["docs","internal"]`})
	fe := syncStops(t, git, cloneB)
	path := ".furrow/tasks/" + id + ".json"
	if fields := conflictDetail[map[string][]string](fe, "fields"); !slices.Equal(fields[path], []string{"meta.paths"}) {
		t.Errorf("details.fields = %v, want [meta.paths] for %s", fields, path)
	}
}

// Two clones that define two keys both add a table at the end of config.toml,
// and the sync stops on the file. Taking upstream's file, syncing, and
// defining this checkout's key again ends it, with both keys defined; setting
// each key to upstream's value would not, as this checkout's table is no key
// upstream has. The sync to run again is the one that stopped: after a
// --pull-only one the sentence read "re-run furrow sync", the plain one.
func TestSyncGoesOnOnceUpstreamsConfigIsTakenAndTheKeyDefinedAgain(t *testing.T) {
	for _, again := range []string{"furrow sync", "furrow sync --pull-only"} {
		t.Run(again, func(t *testing.T) {
			t.Parallel()
			pullOnly := again != "furrow sync"
			git, cloneA, cloneB := setupClones(t)
			defineMeta(t, cloneA, "weather", "string")
			syncGoesOn(t, git, cloneA)
			defineMeta(t, cloneB, "paths", "array")
			fe := syncStopsAs(t, git, cloneB, pullOnly)
			top := toplevel(t, cloneB)
			want := "Take upstream's file with `git -C " + top + " checkout @{u} -- .furrow/config.toml`, re-run `" + again + "`, then set yours again with furrow config set."
			if !strings.Contains(fe.Msg, want) {
				t.Fatalf("the message lacks %q:\n%s", want, fe.Msg)
			}

			gittest.RunGit(t, git, cloneB, "checkout", "@{u}", "--", ".furrow/config.toml")
			goesThrough(t, cloneB, pullOnly)
			defineMeta(t, cloneB, "paths", "array")
			b := syncGoesOn(t, git, cloneB)
			if got := b.Cfg.MetaKeys; len(got) != 2 || got["weather"].Type != "string" || got["paths"].Type != "array" {
				t.Errorf("meta keys = %v; want weather and paths", got)
			}
			syncGoesOn(t, git, cloneA)
			if got := openBoard(t, cloneA).Cfg.MetaKeys; len(got) != 2 {
				t.Errorf("meta keys on A = %v; want both", got)
			}
		})
	}
}
