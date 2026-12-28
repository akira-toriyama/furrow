package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// A sync refuses a board that its reads refuse, before it commits anything,
// with the kind and the exit of that read: a meta.json that does not parse,
// is empty, declares no version or a newer one, and a task or epic shard that
// does not decode, of the board or of its archive. It committed and pushed
// each of them at exit 0, and every clone that pulled was refused (t-p6p3).
// The remote is left as it was, and once the file is restored the sync runs.
func TestSyncRefusesABoardItsReadsRefuse(t *testing.T) {
	t.Parallel()
	marker := "{\"id\": <<<<<<< HEAD\n"
	cases := []struct {
		name, rel, data string
		read            func(*App) error // the read whose refusal the sync's matches
	}{
		{"meta-not-json", "meta.json", "{\n", listHot},
		{"meta-empty", "meta.json", "", listHot},
		{"meta-newer", "meta.json", "{\"schema_version\": 99}\n", listHot},
		{"meta-no-version", "meta.json", "{}\n", listHot},
		{"task-shard", "tasks/<task>.json", marker, listHot},
		{"epic-shard", "epics/<epic>.json", marker, listEpics},
		{"archive-meta", "archive/meta.json", "{\n", listArchived},
		{"archive-shard", "archive/tasks/<retired>.json", marker, listArchived},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			git, clone, _ := setupClones(t)
			a := openBoard(t, clone)
			task, err := a.Add("on the board", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			epic, err := a.EpicAdd("an epic", EpicAddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			retired, err := a.Add("to archive", AddOpts{})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := a.DoneMany([]string{retired.ID}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := a.ArchiveIDs([]string{retired.ID}, false); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
				t.Fatalf("the sync before the damage: %v", err)
			}
			origin := strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin"))
			published := gittest.RunGit(t, git, origin, "rev-parse", "main")

			if _, err := a.Add("a write to commit", AddOpts{}); err != nil {
				t.Fatal(err)
			}
			rel := strings.NewReplacer("<task>", task.ID, "<epic>", epic.ID, "<retired>", retired.ID).Replace(c.rel)
			if err := os.WriteFile(filepath.Join(a.Dir, filepath.FromSlash(rel)), []byte(c.data), 0o644); err != nil {
				t.Fatal(err)
			}
			want := core.AsError(c.read(openBoard(t, clone)))
			if want == nil {
				t.Fatalf("the read of a board with a damaged %s did not refuse", rel)
			}

			p, err := a.Sync(context.Background(), SyncOpts{})
			fe := core.AsError(err)
			if fe == nil || fe.Kind != want.Kind || fe.Code != want.Code || fe.Subject != want.Subject ||
				!strings.HasPrefix(fe.Msg, want.Msg) || !strings.Contains(fe.Msg, "nothing was committed, pulled or pushed") {
				t.Fatalf("sync = %+v\nwant the read's refusal %+v, then what sync did not do", err, want)
			}
			if p.Committed || p.Pulled || p.Pushed {
				t.Errorf("progress = %+v; want nothing committed, pulled or pushed", p)
			}
			if got := gittest.RunGit(t, git, origin, "rev-parse", "main"); got != published {
				t.Errorf("origin's main moved from %s to %s", published, got)
			}
			if status := gittest.RunGit(t, git, clone, "status", "--porcelain", "--", ".furrow/"+rel); !strings.Contains(status, rel) {
				t.Errorf("the damaged %s is not left uncommitted: %q", rel, status)
			}

			gittest.RunGit(t, git, clone, "checkout", "--", ".furrow/"+rel)
			if p, err := a.Sync(context.Background(), SyncOpts{}); err != nil || !p.Pushed {
				t.Fatalf("the sync after the restore: %v (progress %+v)", err, p)
			}
		})
	}
}

func listHot(a *App) error {
	_, err := a.List(QueryOpts{})
	return err
}

func listEpics(a *App) error {
	_, err := a.EpicList(EpicQueryOpts{})
	return err
}

func listArchived(a *App) error {
	_, err := a.List(QueryOpts{Archived: true})
	return err
}

// A meta.json that is gone is meta-missing, exit 2, at every read and at the
// sync: one committed and pushed by hand is in no working-tree change for the
// lost-meta pre-flight to see, and the read refusal stops the sync instead.
func TestSyncRefusesABoardWhoseMetaJSONWasCommittedAway(t *testing.T) {
	t.Parallel()
	git, clone, _ := setupClones(t)
	a := openBoard(t, clone)
	if _, err := a.Add("on the board", AddOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
		t.Fatal(err)
	}
	gittest.RunGit(t, git, clone, "rm", "-q", ".furrow/meta.json")
	gittest.RunGit(t, git, clone, "commit", "-qm", "lose meta.json")

	if fe := core.AsError(listHot(openBoard(t, clone))); fe == nil || fe.Kind != core.KindMetaMissing || fe.Code != core.CodeValidation {
		t.Fatalf("ls = %+v, want meta-missing, exit 2", fe)
	}
	p, err := a.Sync(context.Background(), SyncOpts{})
	if fe := core.AsError(err); fe == nil || fe.Kind != core.KindMetaMissing || fe.Code != core.CodeValidation || fe.Subject != "meta" {
		t.Fatalf("sync = %+v, want meta-missing, exit 2", err)
	}
	if p.Pushed {
		t.Errorf("progress = %+v; want nothing pushed", p)
	}
	origin := strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin"))
	if tree := gittest.RunGit(t, git, origin, "ls-tree", "-r", "--name-only", "main"); !strings.Contains(tree, ".furrow/meta.json") {
		t.Errorf("origin's main lost meta.json: %q", tree)
	}
}

// Damage that reached upstream some other way (a hand commit, a web edit) is
// on every clone that pulled it, and the repair arrives there as every change
// does, by a sync. So a sync that sends nothing goes on where reads refuse,
// and one with a file to commit is refused.
func TestSyncBringsTheRepairOfABoardItsReadsRefuse(t *testing.T) {
	t.Parallel()
	for _, pullOnly := range []bool{false, true} {
		for _, damaged := range []string{"meta.json", "tasks/<task>.json"} {
			t.Run(fmt.Sprintf("%s pull-only=%v", damaged, pullOnly), func(t *testing.T) {
				t.Parallel()
				git, cloneA, cloneB := setupClones(t)
				a := openBoard(t, cloneA)
				task, err := a.Add("on the board", AddOpts{})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
					t.Fatal(err)
				}
				rel := strings.Replace(damaged, "<task>", task.ID, 1)
				if err := os.WriteFile(filepath.Join(a.Dir, filepath.FromSlash(rel)), []byte("{\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gittest.RunGit(t, git, cloneA, "commit", "-qam", "damage")
				gittest.RunGit(t, git, cloneA, "push", "-q")

				sync := func(when string) {
					t.Helper()
					if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{PullOnly: pullOnly}); err != nil || !p.Pulled {
						t.Fatalf("the sync %s: %v (progress %+v)", when, err, p)
					}
				}
				sync("that brings the damage")
				want := core.AsError(listHot(openBoard(t, cloneB)))
				if want == nil {
					t.Fatalf("the read of a board with a damaged %s did not refuse", rel)
				}
				sync("before the repair is there")

				config := filepath.Join(cloneB, ".furrow", "config.toml")
				before, err := os.ReadFile(config)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(config, append([]byte("# a line to commit\n"), before...), 0o644); err != nil {
					t.Fatal(err)
				}
				if p, err := openBoard(t, cloneB).Sync(context.Background(), SyncOpts{}); core.AsError(err) == nil ||
					core.AsError(err).Kind != want.Kind || !strings.Contains(err.Error(), "`furrow sync --pull-only`") || p.Committed || p.Pulled || p.Pushed {
					t.Fatalf("a sync with a file to commit = %v (progress %+v), want the read's refusal %v", err, p, want)
				}
				gittest.RunGit(t, git, cloneB, "checkout", "--", ".furrow/config.toml")

				gittest.RunGit(t, git, cloneA, "revert", "--no-edit", "HEAD")
				gittest.RunGit(t, git, cloneA, "push", "-q")
				sync("that brings the repair")
				if err := listHot(openBoard(t, cloneB)); err != nil {
					t.Errorf("the read after the repair: %v", err)
				}
			})
		}
	}
}
