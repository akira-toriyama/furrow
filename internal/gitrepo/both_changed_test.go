package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/gittest"
)

// ChangedOnBoth names the files two branches each changed since they parted,
// and only those, with the three blobs: what the two changed alike, what one
// side changed, and what a side added or removed is not listed.
func TestChangedOnBothListsWhatEachSideChangedInItsOwnWay(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	dir := initRepo(t, git)
	write := func(files map[string]string) {
		t.Helper()
		for name, content := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if content == "" {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		gittest.RunGit(t, git, dir, "add", "-A")
		gittest.RunGit(t, git, dir, "commit", "-q", "-m", "c")
	}
	rev := func(name string) string {
		t.Helper()
		return strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", name))
	}
	write(map[string]string{"b/both.md": "base\n", "b/alike.md": "base\n", "b/ours.md": "base\n", "b/theirs.md": "base\n",
		"b/gone.md": "base\n", "other/both.md": "base\n", "b/a name.md": "base\n"})
	fork := rev("HEAD")
	gittest.RunGit(t, git, dir, "branch", "theirs")
	write(map[string]string{"b/both.md": "ours\n", "b/alike.md": "same\n", "b/ours.md": "ours\n", "b/gone.md": "ours\n",
		"b/added.md": "ours\n", "other/both.md": "ours\n", "b/a name.md": "ours\n"})
	gittest.RunGit(t, git, dir, "checkout", "-q", "theirs")
	write(map[string]string{"b/both.md": "theirs\n", "b/alike.md": "same\n", "b/theirs.md": "theirs\n", "b/gone.md": "",
		"b/added.md": "theirs\n", "other/both.md": "theirs\n", "b/a name.md": "theirs\n"})

	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.ChangedOnBoth(context.Background(), fork, "main", "theirs", "b")
	if err != nil {
		t.Fatal(err)
	}
	want := []BothChanged{
		{Path: "b/a name.md", Fork: rev(fork + ":b/a name.md"), Ours: rev("main:b/a name.md"), Theirs: rev("theirs:b/a name.md")},
		{Path: "b/both.md", Fork: rev(fork + ":b/both.md"), Ours: rev("main:b/both.md"), Theirs: rev("theirs:b/both.md")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangedOnBoth = %+v\nwant %+v", got, want)
	}
	if got, err := r.ChangedOnBoth(context.Background(), fork, fork, "theirs", "b"); err != nil || len(got) != 0 {
		t.Errorf("ChangedOnBoth with one side unchanged = %+v, %v; want nothing", got, err)
	}
	if _, err := r.ChangedOnBoth(context.Background(), fork, "main", "no-such-rev", "b"); err == nil {
		t.Error("ChangedOnBoth of a commit git cannot read must fail, not answer that nothing changed")
	}
}
