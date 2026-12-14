package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// previewFixture builds a board and returns one selection write (without
// --yes) plus what its preview must say: the rows refused, or — want "error"
// — the kind the preview and --yes both exit 2 with, or "pass".
type previewFixture struct {
	name  string
	build func(t *testing.T) (args []string, refused []string)
	want  string // "row" | "error" | "pass"
	kind  string // want "error": the error kind
	// candidates: want "error" whose envelope must carry the did-you-mean list.
	candidates bool
}

func storeTree(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	root := os.Getenv(app.EnvDir)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		out[p] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// editShard rewrites a store JSON file by hand, as an operator's edit would.
func editShard(t *testing.T, rel string, edit func(map[string]any)) {
	t.Helper()
	p := filepath.Join(os.Getenv(app.EnvDir), rel)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	data, err = json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The eight shapes a preview used to promise and --yes then refused (t-ns53):
// C1–C3 and C5–C6 refuse rows; C4 (a repo pair resolves against the board,
// not a row), C7 and C8 refuse the whole write.
func refusalFixtures() []previewFixture {
	c6 := func(cmd ...string) func(t *testing.T) ([]string, []string) {
		return func(t *testing.T) ([]string, []string) {
			r := addTask(t, "c6 a", "-l", "c6", "--due", "2126-12-10", "--repeat", "weekly")
			addTask(t, "c6 b", "-l", "c6")
			editShard(t, filepath.Join("tasks", r+".json"), func(m map[string]any) { delete(m, "due") })
			return append(cmd, "-l", "c6"), []string{r}
		}
	}
	c5 := func(cmd ...string) func(t *testing.T) ([]string, []string) {
		return func(t *testing.T) ([]string, []string) {
			g := addTask(t, "c5 a", "-l", "c5", "-r", "o/glyph")
			addTask(t, "c5 b", "-l", "c5")
			armGuard(t, 5*time.Second)
			return append([]string{cmd[0], "-l", "c5"}, cmd[1:]...), []string{g}
		}
	}
	older := func(cmd ...string) func(t *testing.T) ([]string, []string) {
		return func(t *testing.T) ([]string, []string) {
			addTask(t, "c8 a", "-l", "c8")
			editShard(t, "meta.json", func(m map[string]any) { m["schema_version"] = m["schema_version"].(float64) - 1 })
			return append([]string{cmd[0], "-l", "c8"}, cmd[1:]...), nil
		}
	}
	return []previewFixture{
		{name: "C1 set --repeat on a closed row", want: "row", build: func(t *testing.T) ([]string, []string) {
			a := addTask(t, "c1 a", "-l", "c1", "--due", "2126-12-10")
			addTask(t, "c1 b", "-l", "c1", "--due", "2126-12-10")
			mustRun(t, "done", a)
			return []string{"set", "-l", "c1", "--repeat", "weekly"}, []string{a}
		}},
		{name: "C2 set a rule that cannot bind", want: "row", build: func(t *testing.T) ([]string, []string) {
			a := addTask(t, "c2 a", "-l", "c2", "--due", "2126-12-10")
			return []string{"set", "-l", "c2", "--repeat", "weekly until 2126-12-01"}, []string{a}
		}},
		{name: "C3 set --rm-label strips a required last label", want: "row", build: func(t *testing.T) ([]string, []string) {
			mustRun(t, "config", "set", "labels.required", "true")
			a := addTask(t, "c3 a", "-l", "c3")
			addTask(t, "c3 b", "-l", "c3,keep")
			return []string{"set", "-l", "c3", "--rm-label", "c3"}, []string{a}
		}},
		{name: "C4 set --add-repo that does not resolve", want: "error", kind: core.KindRepoUnknown, candidates: true, build: func(t *testing.T) ([]string, []string) {
			addTask(t, "c4 a", "-l", "c4", "-r", "o/glyph")
			addTask(t, "c4 b", "-l", "c4")
			return []string{"set", "-l", "c4", "--add-repo", "nosuchrepo"}, nil
		}},
		{name: "C4 set --rm-repo that does not resolve", want: "error", kind: core.KindRepoUnknown, candidates: true, build: func(t *testing.T) ([]string, []string) {
			addTask(t, "c4 a", "-l", "c4", "-r", "o/glyph")
			addTask(t, "c4 b", "-l", "c4")
			return []string{"set", "-l", "c4", "--rm-repo", "nosuchrepo"}, nil
		}},
		{name: "C5 set beside a busy session", want: "row", build: c5("set", "--value", "3")},
		{name: "C5 done beside a busy session", want: "row", build: c5("done")},
		{name: "C5 move beside a busy session", want: "row", build: c5("move", "ready")},
		{name: "C6 done of a repeating row with no due", want: "row", build: c6("done")},
		{name: "C6 move done of a repeating row with no due", want: "row", build: func(t *testing.T) ([]string, []string) {
			args, ids := c6("move")(t)
			return append(args, "done"), ids
		}},
		{name: "C6 set --lane done of a repeating row with no due", want: "row", build: c6("set", "--lane", "done")},
		{name: "C7 done --note empty", want: "error", kind: core.KindValidation, build: func(t *testing.T) ([]string, []string) {
			addTask(t, "c7 a", "-l", "c7")
			return []string{"done", "-l", "c7", "--note", ""}, nil
		}},
		{name: "C8 set on an older board", want: "error", kind: core.KindSchemaUpgradeRequired, build: older("set", "--value", "4")},
		{name: "C8 done on an older board", want: "error", kind: core.KindSchemaUpgradeRequired, build: older("done")},
		{name: "C8 move on an older board", want: "error", kind: core.KindSchemaUpgradeRequired, build: older("move", "ready")},
	}
}

// What --yes would refuse, the preview refuses first, in the write's words:
// a refused row is marked, the count says 0, and the store is untouched by the
// preview and by the refused --yes alike; a refusal of the whole write is the
// preview's error, of the same kind as --yes's.
func TestPreviewRefusalsCLI(t *testing.T) {
	for _, f := range refusalFixtures() {
		t.Run(f.name, func(t *testing.T) {
			initStore(t)
			args, refused := f.build(t)
			before := storeTree(t)
			out, code := run(t, args...)
			yes, _ := runErr(t, append(args, "--yes")...)
			if f.want == "error" {
				pfe, _ := runErr(t, args...)
				if code != 2 || pfe == nil || pfe.Kind != f.kind || yes == nil || yes.Kind != f.kind {
					t.Errorf("preview exit %d (%v), --yes %v; want both exit 2 kind %s\n%s", code, pfe, yes, f.kind, out)
				}
				if f.candidates && (pfe == nil || len(pfe.Candidates) == 0) {
					t.Errorf("the preview's envelope lost the candidates: %+v", pfe)
				}
			} else {
				if code != 0 || !strings.Contains(out, "refused") || !strings.Contains(out, " 0 of ") {
					t.Errorf("preview exit %d must mark the refused rows and promise 0:\n%s", code, out)
				}
				for _, id := range refused {
					if !strings.Contains(out, "refused "+id) && !strings.Contains(out, ", "+id) {
						t.Errorf("no refusal line names %s:\n%s", id, out)
					}
				}
				var pv struct {
					Refused  []string         `json:"refused"`
					Refusals []map[string]any `json:"refusals"`
					Moves    any              `json:"moves"`
					Series   any              `json:"series"`
				}
				js := mustRun(t, append([]string{"--json"}, args...)...)
				if err := json.Unmarshal([]byte(js), &pv); err != nil || !slices.Equal(pv.Refused, refused) || len(pv.Refusals) == 0 || pv.Moves != nil || pv.Series != nil {
					t.Errorf("JSON preview %s (%v); want refused %v, refusals, no moves/series", js, err, refused)
				}
				if yes == nil || yes.Code != core.CodeValidation {
					t.Errorf("--yes must exit 2 where the preview refused, got %v", yes)
				}
			}
			if after := storeTree(t); !reflect.DeepEqual(after, before) {
				t.Error("the store changed")
			}
		})
	}
}

func passFixtures() []previewFixture {
	plain := func(cmd ...string) func(t *testing.T) ([]string, []string) {
		return func(t *testing.T) ([]string, []string) {
			addTask(t, "ok a", "-l", "ok", "--due", "2126-12-10")
			addTask(t, "ok b", "-l", "ok")
			return append([]string{cmd[0], "-l", "ok"}, cmd[1:]...), nil
		}
	}
	series := func(cmd ...string) func(t *testing.T) ([]string, []string) {
		return func(t *testing.T) ([]string, []string) {
			addTask(t, "chore", "-l", "rep", "--due", "2126-12-10", "--repeat", "weekly")
			return append([]string{cmd[0], "-l", "rep"}, cmd[1:]...), nil
		}
	}
	return []previewFixture{
		{name: "set --value", want: "pass", build: plain("set", "--value", "2")},
		{name: "set --due-shift", want: "pass", build: func(t *testing.T) ([]string, []string) {
			addTask(t, "ok a", "-l", "ok", "--due", "2126-12-10")
			return []string{"set", "-l", "ok", "--due-shift", "+7d"}, nil
		}},
		{name: "done", want: "pass", build: plain("done")},
		{name: "done --note", want: "pass", build: plain("done", "--note", "wrapped")},
		{name: "move", want: "pass", build: plain("move", "ready")},
		{name: "done of a series", want: "pass", build: series("done")},
		{name: "set --lane done of a series", want: "pass", build: series("set", "--lane", "done")},
	}
}

// A preview is a promise about --yes: no refusal at exit 0 means --yes exits
// 0, a refusal means --yes exits 2, a preview error means --yes errors of the
// same kind — and no preview moves a byte of the store.
func TestPreviewYesMeansYes(t *testing.T) {
	for _, f := range append(refusalFixtures(), passFixtures()...) {
		t.Run(f.name, func(t *testing.T) {
			initStore(t)
			args, _ := f.build(t)
			before := storeTree(t)
			pfe, out := runErr(t, args...)
			jfe, _ := runErr(t, append([]string{"--json"}, args...)...)
			if after := storeTree(t); !reflect.DeepEqual(after, before) {
				t.Fatal("a preview changed the store")
			}
			yes, _ := runErr(t, append(args, "--yes")...)
			switch {
			case pfe != nil:
				if jfe == nil || yes == nil || yes.Kind != pfe.Kind || yes.Code != pfe.Code {
					t.Errorf("preview errs %v (json %v), --yes %v: want the same kind", pfe, jfe, yes)
				}
			case strings.Contains(out, "refused"):
				if yes == nil || yes.Code != core.CodeValidation {
					t.Errorf("preview refused, --yes %v: want exit 2\n%s", yes, out)
				}
			default:
				if yes != nil {
					t.Errorf("preview promised the write, --yes %v\n%s", yes, out)
				}
			}
			if got := map[bool]string{true: "error", false: map[bool]string{true: "row", false: "pass"}[strings.Contains(out, "refused")]}[pfe != nil]; got != f.want {
				t.Errorf("preview verdict %s, want %s\n%s", got, f.want, out)
			}
		})
	}
}

// An option the write refuses is never a row's refusal: a one-row selection
// and a three-row one exit 2 with the same error, before any row.
func TestSetSelectionOptionRefusalIgnoresSize(t *testing.T) {
	initStore(t)
	addTask(t, "one", "-l", "one", "-l", "three")
	addTask(t, "two", "-l", "three")
	addTask(t, "three", "-l", "three")
	for _, bad := range [][]string{{"--lane", "nope"}, {"-e", "nosuchbox"}, {"--repeat", "every blue moon"}} {
		for _, yes := range [][]string{nil, {"--yes"}} {
			one, _ := runErr(t, append(append([]string{"set", "-l", "one"}, bad...), yes...)...)
			three, _ := runErr(t, append(append([]string{"set", "-l", "three"}, bad...), yes...)...)
			if one == nil || three == nil || one.Code != core.CodeValidation || one.Kind != three.Kind || one.Msg != three.Msg || one.Subject != three.Subject {
				t.Errorf("%v %v: one row %+v, three rows %+v", bad, yes, one, three)
			}
		}
	}
}
