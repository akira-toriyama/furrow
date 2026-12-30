package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// A sync refuses to publish the removal of the board's meta.json, or of its
// archive's, before it commits anything: once pushed, no clone could read the
// board (t-mh2d). The remote keeps the file.
func TestSyncRefusesToPublishALostMetaJSON(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"meta.json", "archive/meta.json"} {
		t.Run(strings.ReplaceAll(rel, "/", "-"), func(t *testing.T) {
			t.Parallel()
			git, clone, _ := setupClones(t)
			a := openBoard(t, clone)
			meta := filepath.Join(a.Dir, filepath.FromSlash(rel))
			if rel != "meta.json" {
				data, err := os.ReadFile(filepath.Join(a.Dir, "meta.json"))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(meta), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(meta, data, 0o644); err != nil {
					t.Fatal(err)
				}
				gittest.RunGit(t, git, clone, "add", "-A")
				gittest.RunGit(t, git, clone, "commit", "-qm", "archive")
				gittest.RunGit(t, git, clone, "push", "-q")
			}
			if _, err := a.Add("a write to commit", AddOpts{}); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(meta); err != nil {
				t.Fatal(err)
			}
			p, err := a.Sync(context.Background(), SyncOpts{})
			fe := core.AsError(err)
			if fe == nil || fe.Subject != "meta" || !strings.Contains(fe.Msg, "restore it from git") || !strings.Contains(fe.Msg, ".furrow/"+rel) {
				t.Fatalf("want the refusal that names %s, got %+v", rel, err)
			}
			if p.Committed || p.Pulled || p.Pushed {
				t.Errorf("progress = %+v; want nothing committed, pulled or pushed", p)
			}
			origin := strings.TrimSpace(gittest.RunGit(t, git, clone, "remote", "get-url", "origin"))
			if tree := gittest.RunGit(t, git, origin, "ls-tree", "-r", "--name-only", "main"); !strings.Contains(tree, ".furrow/"+rel) {
				t.Errorf("origin's main lost %s: %q", rel, tree)
			}
			_, step, _ := strings.Cut(fe.Msg, "(`")
			step, _, _ = strings.Cut(step, "`)")
			fix := strings.Fields(step)
			gittest.RunGit(t, git, clone, fix[3:]...)
			if _, err := a.Sync(context.Background(), SyncOpts{}); err != nil {
				t.Fatalf("the sync after the restore the message names: %v", err)
			}
		})
	}
}
