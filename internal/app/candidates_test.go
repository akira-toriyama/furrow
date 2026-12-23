package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// A closed vocabulary (lanes) — and any almost-resolving reference (an epic) —
// must ALWAYS fail with the candidates in
// Candidates — CLAUDE.md tells agents to branch on that array and never regex
// the prose, so a gate that omits it is a silent contract break, not a cosmetic
// one. Before this test, the closed-vocabulary gate had no coverage at all and
// AddMany rebuilt both messages with Validationf, so `add --stdin --lane ghots`
// exited 2
// with NO candidates while `add --lane ghots` had them (the bulk-vs-single
// divergence class of t-adx9 / t-ek9y, this time in the error shape).
func TestClosedVocabularyGatesCarryCandidates(t *testing.T) {
	lanes := []string{"inbox", "backlog", "ready", "in-progress", "waiting", "done", "icebox", "bin"}

	// The epic cases need an epic to suggest: candidates are the board's epic ids,
	// not a compiled-in vocabulary, so a helper seeds one and reports its id.
	seedEpic := func(a *App) []string { return []string{mustEpic(t, a, "seed epic", EpicAddOpts{})} }

	cases := []struct {
		name string
		call func(a *App) error
		want []string
		// wantFn seeds the board and returns the expected candidates, for the cases
		// whose vocabulary is DATA (epic ids) rather than a compiled-in list.
		wantFn func(a *App) []string
		inMsg  string // a substring the message must keep (bulk gates say WHICH spec)
	}{
		{
			name: "add --lane",
			call: func(a *App) error { _, err := a.Add("x", AddOpts{Lane: "ghots"}); return err },
			want: lanes,
		},
		{
			name:   "add -e",
			call:   func(a *App) error { _, err := a.Add("x", AddOpts{Epic: "no-such-epic"}); return err },
			wantFn: seedEpic,
		},
		{
			name: "add --stdin --lane",
			call: func(a *App) error {
				_, err := a.AddMany([]AddSpec{{Title: "bulk", AddOpts: AddOpts{Lane: "ghots"}, Line: 1}}, "--stdin")
				return err
			},
			want:  lanes,
			inMsg: `--stdin line 1 ("bulk")`,
		},
		{
			name: "add --stdin -e",
			call: func(a *App) error {
				_, err := a.AddMany([]AddSpec{{Title: "bulk", AddOpts: AddOpts{Epic: "no-such-epic"}, Line: 1}}, "--stdin")
				return err
			},
			wantFn: seedEpic,
			inMsg:  `--stdin line 1 ("bulk")`,
		},
		{
			name: "set -e",
			call: func(a *App) error {
				task, err := a.Add("x", AddOpts{})
				if err != nil {
					return err
				}
				bad := "no-such-epic"
				_, _, _, err = a.Set(task.ID, SetOpts{Epic: &bad})
				return err
			},
			wantFn: seedEpic,
		},
		{
			name: "ls --lane",
			call: func(a *App) error { _, err := a.List(QueryOpts{Lane: "ghots"}); return err },
			want: lanes,
		},
		{
			name: "move",
			call: func(a *App) error {
				task, err := a.Add("x", AddOpts{})
				if err != nil {
					return err
				}
				_, err = a.Move(task.ID, "ghots")
				return err
			},
			want: lanes,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newApp()
			want := tc.want
			if tc.wantFn != nil {
				want = tc.wantFn(a) // seeds the board AND names the expected candidates
			}
			err := tc.call(a)
			if err == nil {
				t.Fatal("a value outside the closed vocabulary must fail")
			}
			fe := core.AsError(err)
			if fe == nil {
				t.Fatalf("want a *core.Error, got %T: %v", err, err)
			}
			if fe.Code != core.CodeValidation {
				t.Errorf("code = %d, want %d (bad input, do not retry)", fe.Code, core.CodeValidation)
			}
			if !slices.Equal(fe.Candidates, want) {
				t.Errorf("candidates = %v, want %v — an agent branches on this array", fe.Candidates, want)
			}
			if tc.inMsg != "" && !strings.Contains(fe.Msg, tc.inMsg) {
				t.Errorf("message %q lost the context saying which line failed (%q) — a bulk failure must say which input", fe.Msg, tc.inMsg)
			}
		})
	}
}

// A prefixed error must be a COPY: prefixing per spec inside a loop may not
// mutate the shared value the next iteration reads.
func TestWithPrefixfCopiesAndKeepsCandidates(t *testing.T) {
	base := &core.Error{Code: core.CodeValidation, Kind: core.KindUnknownLane, Subject: "t-1", Msg: "unknown lane", Candidates: []string{"inbox"}}
	got := base.WithPrefixf("--stdin line %d (%q): ", 2, "title")

	if base.Msg != "unknown lane" {
		t.Errorf("WithPrefixf mutated the receiver: %q", base.Msg)
	}
	if got.Msg != `--stdin line 2 ("title"): unknown lane` {
		t.Errorf("Msg = %q", got.Msg)
	}
	if got.Code != base.Code || got.Kind != base.Kind || got.Subject != base.Subject || !slices.Equal(got.Candidates, base.Candidates) {
		t.Errorf("WithPrefixf dropped a field: %+v", got)
	}
}
