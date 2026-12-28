package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/gittest"
)

// WorktreeBlobs names the blob a commit of the file holds, whatever git does
// with the file's line ends on the way. The case `git hash-object` gets wrong
// is the first: under core.autocrlf, git leaves a file alone whose blob in the
// index holds a CRLF, and hash-object, which reads no index, converts it.
func TestWorktreeBlobsNamesTheBlobACommitHolds(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	for _, c := range []struct {
		name                string
		committed, autocrlf string // the blob in the index, and the clone's core.autocrlf
		append              string // what is written after it, in the working tree
	}{
		{"a CRLF blob under core.autocrlf", "# one\r\n\r\ntext\r\n", "true", "\r\nmore\r\n"},
		{"a CRLF blob under core.autocrlf=input", "# one\r\n\r\ntext\r\n", "input", "\r\nmore\r\n"},
		{"an LF blob checked out with CRLF", "# one\n\ntext\n", "true", "\r\nmore\r\n"},
		{"a CRLF blob and no conversion", "# one\r\n\r\ntext\r\n", "false", "\r\nmore\r\n"},
		{"an LF blob and no conversion", "# one\n\ntext\n", "false", "\nmore\n"},
		{"bytes git takes for binary", "a\x00b\r\nc\r\n", "true", "d\r\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := initRepo(t, git)
			const path = "b/one.md"
			full := filepath.Join(dir, filepath.FromSlash(path))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(c.committed), 0o644); err != nil {
				t.Fatal(err)
			}
			gittest.RunGit(t, git, dir, "add", "-A")
			gittest.RunGit(t, git, dir, "commit", "-q", "-m", "c")
			// As a clone with this setting checks the file out.
			gittest.RunGit(t, git, dir, "config", "core.autocrlf", c.autocrlf)
			if err := os.Remove(full); err != nil {
				t.Fatal(err)
			}
			gittest.RunGit(t, git, dir, "checkout", "-q", "--", path)
			r, err := Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			head := func() string {
				t.Helper()
				return strings.TrimSpace(gittest.RunGit(t, git, dir, "rev-parse", "HEAD:"+path))
			}

			if got := r.WorktreeBlobs(ctx, path)[path]; got != head() {
				t.Fatalf("WorktreeBlobs of the file as checked out = %s; want HEAD's blob %s", got, head())
			}
			if out := gittest.RunGit(t, git, dir, "status", "--porcelain"); out != "" {
				t.Fatalf("git status = %q; want a clean checkout", out)
			}

			checkedOut, err := os.ReadFile(full)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, append(checkedOut, c.append...), 0o644); err != nil {
				t.Fatal(err)
			}
			got := r.WorktreeBlobs(ctx, path)[path]
			if got == "" || got == head() {
				t.Fatalf("WorktreeBlobs of the changed file = %q; want another blob than HEAD's %s", got, head())
			}
			// It wrote no object, and neither the index nor a file beside it.
			if _, _, err := runGit(ctx, git, dir, "cat-file", "-e", got); err == nil {
				t.Errorf("git cat-file -e %s succeeded; want no object written", got)
			}
			if out := gittest.RunGit(t, git, dir, "status", "--porcelain"); strings.TrimSpace(out) != "M "+path {
				t.Errorf("git status = %q; want the file changed and not staged", out)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, ".git", "furrow-index-*")); len(left) != 0 {
				t.Errorf("scratch index left behind: %v", left)
			}

			texts := r.WorktreeTexts(ctx, path)
			gittest.RunGit(t, git, dir, "commit", "-q", "-a", "-m", "more")
			if got != head() {
				t.Errorf("WorktreeBlobs of the changed file = %s; want the blob its commit holds, %s", got, head())
			}
			if want := gittest.RunGit(t, git, dir, "cat-file", "blob", head()); string(texts[path]) != want {
				t.Errorf("WorktreeTexts = %q; want the bytes its commit holds, %q", texts[path], want)
			}
		})
	}
}

// A path that holds no regular file is absent from both answers.
func TestWorktreeBlobsLeavesOutWhatIsNotAFile(t *testing.T) {
	t.Parallel()
	git := gittest.GitOrSkip(t)
	ctx := context.Background()
	dir := initRepo(t, git)
	if err := os.WriteFile(filepath.Join(dir, "new.md"), []byte("untracked\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	blobs := r.WorktreeBlobs(ctx, "new.md", "gone.md")
	want := strings.TrimSpace(gittest.RunGit(t, git, dir, "hash-object", "new.md"))
	if len(blobs) != 1 || blobs["new.md"] != want {
		t.Errorf("WorktreeBlobs = %v; want the untracked file alone, as %s", blobs, want)
	}
	if texts := r.WorktreeTexts(ctx, "new.md", "gone.md"); len(texts) != 1 || string(texts["new.md"]) != "untracked\r\n" {
		t.Errorf("WorktreeTexts = %q; want the untracked file alone", texts)
	}
	if out := gittest.RunGit(t, git, dir, "status", "--porcelain"); strings.TrimSpace(out) != "?? new.md" {
		t.Errorf("git status = %q; want the file still untracked", out)
	}
}
