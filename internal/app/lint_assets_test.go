package app

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// assetWarns counts the warn-severity findings whose message contains all of the
// given substrings — the scan-for-my-finding predicate the app lint tests use.
func assetWarns(ps []core.Problem, subs ...string) int {
	return len(problemsWhere(ps, func(p core.Problem) bool {
		if p.Severity != core.SevWarn {
			return false
		}
		for _, s := range subs {
			if !strings.Contains(p.Msg, s) {
				return false
			}
		}
		return true
	}))
}

func TestHumanBytes(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1.0 KiB"},
		{1536, "1.5 KiB"},
		{core.DefaultAssetWarnBytes, "5.0 MiB"},
		{core.DefaultAssetWarnBytes + 1, "5.0 MiB"},
		{1 << 30, "1.0 GiB"},
	}
	for _, c := range cases {
		if got := humanBytes(c.in); got != c.want {
			t.Errorf("humanBytes(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestLintReportsOrphanAsset(t *testing.T) {
	a := newApp()
	task, _ := a.Add("has an unused asset", AddOpts{Lane: "ready"})
	// Save an asset but never reference it from the body -> orphan.
	name, err := a.Store.SaveAsset(task.ID, "orphan.png", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	if got := assetWarns(ps, name, "not referenced"); got != 1 {
		t.Errorf("expected one orphan-asset warn for %q, got %d: %+v", name, got, ps)
	}
	if core.HasErrors(ps) {
		t.Errorf("an orphan asset is warn-only and must not fail lint: %+v", ps)
	}
}

func TestLintReportsDanglingAssetRef(t *testing.T) {
	a := newApp()
	task, _ := a.Add("refs a missing asset", AddOpts{Lane: "ready"})
	missing := task.ID + "-missing.png"
	if err := a.Store.SaveBody(task.ID, "# t\n\n![shot]("+core.AssetRef(missing)+")\n"); err != nil {
		t.Fatal(err)
	}
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	if got := assetWarns(ps, missing, "is missing"); got != 1 {
		t.Errorf("expected one dangling-asset warn for %q, got %d: %+v", missing, got, ps)
	}
	if core.HasErrors(ps) {
		t.Errorf("a dangling asset ref is warn-only and must not fail lint: %+v", ps)
	}
}

func TestLintDanglingAssetRefInCodeIgnored(t *testing.T) {
	// A ref written as a documented example inside a code fence must not be
	// treated as live — the asset scan reuses ExtractAssetRefs' code stripping.
	a := newApp()
	task, _ := a.Add("documents attach", AddOpts{Lane: "ready"})
	body := "# doc\n\n```\n![x](assets/" + task.ID + "-x.png)\n```\n"
	if err := a.Store.SaveBody(task.ID, body); err != nil {
		t.Fatal(err)
	}
	ps, _ := a.Lint()
	if got := assetWarns(ps, "is missing"); got != 0 {
		t.Errorf("an assets/ ref inside a code fence must not dangle, got %d: %+v", got, ps)
	}
}

func TestLintReportsOversizedAsset(t *testing.T) {
	a := newApp()
	task, _ := a.Add("big asset", AddOpts{Lane: "ready"})
	big := make([]byte, core.DefaultAssetWarnBytes+1)
	name, err := a.Store.SaveAsset(task.ID, "clip.mp4", big)
	if err != nil {
		t.Fatal(err)
	}
	// Reference it so it is NOT also flagged orphan — isolate the oversized signal.
	if err := a.Store.SaveBody(task.ID, "# t\n\n[clip]("+core.AssetRef(name)+")\n"); err != nil {
		t.Fatal(err)
	}
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	if got := assetWarns(ps, name, "warning threshold"); got != 1 {
		t.Errorf("expected one oversized-asset warn for %q, got %d: %+v", name, got, ps)
	}
	if got := assetWarns(ps, name, "not referenced"); got != 0 {
		t.Errorf("a referenced asset must not be reported orphan: %+v", ps)
	}
	if core.HasErrors(ps) {
		t.Errorf("an oversized asset is warn-only and must not fail lint: %+v", ps)
	}
}

func TestLintCleanAssetNoFindings(t *testing.T) {
	a := newApp()
	task, _ := a.Add("clean attach", AddOpts{Lane: "ready"})
	if _, err := a.Attach(task.ID, "shot.png", []byte("small")); err != nil {
		t.Fatal(err)
	}
	ps, err := a.Lint()
	if err != nil {
		t.Fatal(err)
	}
	if got := assetWarns(ps, "asset"); got != 0 {
		t.Errorf("a small referenced asset must produce no asset findings, got %d: %+v", got, ps)
	}
	if core.HasErrors(ps) {
		t.Errorf("a clean board must not fail lint: %+v", ps)
	}
}

// Two files that a disk which folds case holds as one: `attach` makes no such
// pair, so it comes from an older furrow or by hand, and only a disk that
// tells them apart shows both.
func TestLintReportsAssetNamesThatDifferInCase(t *testing.T) {
	t.Parallel()
	a := newApp()
	task, err := a.Add("two screenshots", AddOpts{Lane: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{task.ID + "-Shot.png", task.ID + "-shot.png", task.ID + "-shot-2.png"} {
		if err := a.Store.SaveAssetRaw(name, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	got := problemsWithCode(mustLint(t, a), "asset-case-clash")
	if len(got) != 1 || got[0].ID != task.ID || got[0].Severity != core.SevWarn ||
		!strings.Contains(got[0].Msg, "bodies/assets/"+task.ID+"-Shot.png and bodies/assets/"+task.ID+"-shot.png") {
		t.Errorf("asset-case-clash = %+v; want one warn naming the two", got)
	}
}
