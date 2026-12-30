package cli

import (
	"fmt"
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
// on, for one such body and for two, and following it leaves the sync complete.
func TestSyncNamesTheWayOnFromAnEditedBodyNoRecordOwns(t *testing.T) {
	for _, tc := range []struct {
		orphans    []string
		are, wayOn string
	}{
		{[]string{"t-zzzzz"}, " is a body that no task or epic owns (lint's orphan-body)",
			"Delete the file, after `furrow add \"<title>\" --body-file <path>` has filed its text as a task " +
				"where that text is still wanted: a plain `furrow sync` then publishes the removal"},
		{[]string{"t-yyyyy", "t-zzzzz"}, " are bodies that no task or epic owns (lint's orphan-body)",
			"Delete the files, after `furrow add \"<title>\" --body-file <path>` has filed the text of each as a task " +
				"where that text is still wanted: a plain `furrow sync` then publishes the removals"},
	} {
		for _, mode := range [][]string{{"sync"}, {"sync", "--pull-only"}} {
			t.Run(fmt.Sprintf("%d, %s", len(tc.orphans), strings.Join(mode, " ")), func(t *testing.T) {
				root := initGitBoard(t)
				id := addTask(t, "one")
				bodies := filepath.Join(root, app.DirName, "bodies")
				write := func(id, text string) {
					t.Helper()
					if err := os.WriteFile(filepath.Join(bodies, id+".md"), []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				var paths, include []string
				for _, orphan := range tc.orphans {
					write(orphan, "left behind\n")
					paths = append(paths, core.ShellQuote(filepath.Join(bodies, orphan+".md")))
					include = append(include, "--include-body", orphan)
				}
				mustRun(t, "sync")
				for _, edited := range append([]string{id}, tc.orphans...) {
					write(edited, "edited by hand\n")
				}

				_, se := mustSplit(t, mode...)
				named := strings.Join(paths, ", ") + tc.are
				want := []string{
					"1 body edit(s) left uncommitted — commit yours with `furrow sync --include-body <id>` (" + id + "); " +
						"--all-bodies commits ALL dirty bodies and is safe only on a checkout that is yours alone",
					fmt.Sprintf("%d body edit(s) left uncommitted that --include-body does not take — %s. %s", len(tc.orphans), named, tc.wayOn),
				}
				for _, note := range want {
					if !strings.Contains(se, "note: "+note+"\n") {
						t.Errorf("stderr lacks the note %q:\n%s", note, se)
					}
				}

				fe, _ := runErr(t, append([]string{"sync"}, include...)...)
				if fe == nil || fe.Kind != core.KindValidation || !strings.HasSuffix(fe.Msg, ". "+named+": --include-body does not take one. "+tc.wayOn) {
					t.Fatalf("sync %v = %+v; want the refusal to say what is named, and the way on", include, fe)
				}
				if len(fe.Candidates) != 1 || fe.Candidates[0] != id {
					t.Errorf("candidates = %v; want the one body --include-body takes, %s", fe.Candidates, id)
				}

				for _, orphan := range tc.orphans {
					if err := os.Remove(filepath.Join(bodies, orphan+".md")); err != nil {
						t.Fatal(err)
					}
				}
				out, se := mustSplit(t, "sync", "--include-body", id, "--json")
				if !strings.Contains(out, `"complete": true`) || strings.Contains(se, "left uncommitted") {
					t.Errorf("the sync after the deletion = %s, stderr %q; want it complete, with no note", out, se)
				}
			})
		}
	}
}
