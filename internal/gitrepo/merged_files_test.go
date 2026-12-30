package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// MergedFiles names the files a commit holds as none of the three commits
// behind it does, and only those, with the four blobs: a file the commit holds
// as one of them does is not listed, whoever changed it.
func TestMergedFilesListsWhatNoSideHolds(t *testing.T) {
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
	// A name git quotes in a line of its listing, as the board's directory may
	// have (t-rxzd). Windows has no file of these characters.
	quoted := "b/ lead.md"
	if runtime.GOOS != "windows" {
		quoted = "b/we\"ird\\\t.md"
	}
	write(map[string]string{quoted: "base\n", "b/both.md": "base\n", "b/alike.md": "base\n", "b/ours.md": "base\n", "b/theirs.md": "base\n",
		"b/moved.md": "base\n", "b/back.md": "base\n", "other/both.md": "base\n", "b/a name.md": "base\n"})
	fork := rev("HEAD")
	gittest.RunGit(t, git, dir, "branch", "theirs")
	write(map[string]string{quoted: "ours\n", "b/both.md": "ours\n", "b/alike.md": "same\n", "b/ours.md": "ours\n", "b/moved.md": "",
		"b/added.md": "ours\n", "b/back.md": "ours\n", "other/both.md": "ours\n", "b/a name.md": "ours\n"})
	gittest.RunGit(t, git, dir, "checkout", "-q", "theirs")
	write(map[string]string{quoted: "theirs\n", "b/both.md": "theirs\n", "b/alike.md": "same\n", "b/theirs.md": "theirs\n", "b/moved.md": "",
		"b/added.md": "theirs\n", "other/both.md": "theirs\n", "b/a name.md": "theirs\n"})
	// The commit a rebase of theirs onto ours could end with: each file as one
	// side has it, or as a merge of the two that neither has.
	gittest.RunGit(t, git, dir, "checkout", "-q", "-b", "now", "main")
	write(map[string]string{quoted: "ours\ntheirs\n", "b/both.md": "ours\ntheirs\n", "b/theirs.md": "theirs\n", "b/added.md": "ours\ntheirs\n",
		"b/back.md": "ours\nleft on the way\n", "other/both.md": "ours\ntheirs\n", "b/a name.md": "ours\ntheirs\n"})

	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.MergedFiles(context.Background(), "now", fork, "main", "theirs", "b")
	if err != nil {
		t.Fatal(err)
	}
	file := func(path string) MergedFile {
		return MergedFile{Path: path, Now: rev("now:" + path), Fork: rev(fork + ":" + path), Ours: rev("main:" + path), Theirs: rev("theirs:" + path)}
	}
	added := MergedFile{Path: "b/added.md", Now: rev("now:b/added.md"), Ours: rev("main:b/added.md"), Theirs: rev("theirs:b/added.md")}
	// back.md: theirs holds it as fork does, and the file is still no side's.
	want := []MergedFile{file("b/a name.md"), added, file("b/back.md"), file("b/both.md"), file(quoted)}
	slices.SortFunc(want, func(x, y MergedFile) int { return strings.Compare(x.Path, y.Path) })
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MergedFiles = %+v\nwant %+v", got, want)
	}
	if got, err := r.MergedFiles(context.Background(), "main", fork, "main", "theirs", "b"); err != nil || len(got) != 0 {
		t.Errorf("MergedFiles of a commit that is one of the sides = %+v, %v; want nothing", got, err)
	}
	if _, err := r.MergedFiles(context.Background(), "now", fork, "main", "no-such-rev", "b"); err == nil {
		t.Error("MergedFiles of a commit git cannot read must fail, not answer that nothing was merged")
	}
	commits, err := r.CommitsTouching(context.Background(), fork, "now", "b/back.md", "b/theirs.md")
	if err != nil || !reflect.DeepEqual(commits, []string{rev("now"), rev("main")}) {
		t.Errorf("CommitsTouching = %v, %v; want the two commits that changed one of the files, newest first", commits, err)
	}
}
