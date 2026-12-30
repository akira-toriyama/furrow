package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// A body that no task or epic owns, committed and then edited by hand, is left
// pending like any edited body. The note named it for --include-body, which
// refuses its id, and the refusal offered that id back as its candidate: each
// sent the reader to the other. Both now say what the file is and the one way
// on, and following it leaves the sync complete.
func TestSyncNamesTheWayOnFromAnEditedBodyNoRecordOwns(t *testing.T) {
	for _, mode := range [][]string{{"sync"}, {"sync", "--pull-only"}} {
		t.Run(strings.Join(mode, " "), func(t *testing.T) {
			root := initGitBoard(t)
			id := addTask(t, "one")
			orphan := filepath.Join(root, app.DirName, "bodies", "t-zzzzz.md")
			if err := os.WriteFile(orphan, []byte("left behind\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			mustRun(t, "sync")
			for _, path := range []string{orphan, filepath.Join(root, app.DirName, "bodies", id+".md")} {
				if err := os.WriteFile(path, []byte("edited by hand\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			_, se := mustSplit(t, mode...)
			named := core.ShellQuote(orphan) + " is a body that no task or epic owns (lint's orphan-body)"
			want := []string{
				"1 body edit(s) left uncommitted — commit yours with `furrow sync --include-body <id>` (" + id + "); " +
					"--all-bodies commits ALL dirty bodies and is safe only on a checkout that is yours alone",
				"1 body edit(s) left uncommitted that --include-body does not take — " + named + ". " + app.OrphanBodyWayOn,
			}
			for _, note := range want {
				if !strings.Contains(se, "note: "+note+"\n") {
					t.Errorf("stderr lacks the note %q:\n%s", note, se)
				}
			}

			fe, _ := runErr(t, "sync", "--include-body", "t-zzzzz")
			if fe == nil || fe.Kind != core.KindValidation || !strings.HasSuffix(fe.Msg, ". "+named+": --include-body does not take one. "+app.OrphanBodyWayOn) {
				t.Fatalf("sync --include-body t-zzzzz = %+v; want the refusal to say what the file is, and the way on", fe)
			}
			if len(fe.Candidates) != 1 || fe.Candidates[0] != id {
				t.Errorf("candidates = %v; want the one body --include-body takes, %s", fe.Candidates, id)
			}

			if err := os.Remove(orphan); err != nil {
				t.Fatal(err)
			}
			out, se := mustSplit(t, "sync", "--include-body", id, "--json")
			if !strings.Contains(out, `"complete": true`) || strings.Contains(se, "left uncommitted") {
				t.Errorf("the sync after the file is deleted = %s, stderr %q; want it complete, with no note", out, se)
			}
		})
	}
}
