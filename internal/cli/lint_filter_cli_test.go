package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v10/internal/app"
	"github.com/akira-toriyama/furrow/v10/internal/core"
)

// writeConfig overwrites the store's config.toml (initStore already wrote the
// init template) with body — for exercising [labels].required / [lint].ignore_codes.
func writeConfig(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(os.Getenv(app.EnvDir), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// lintProblems tells the problem array from the error envelope by JSON shape,
// never by substring: every error-severity finding carries "severity": "error",
// so a substring test emptied the list exactly when an error was in it.
func lintProblems(t *testing.T, args ...string) ([]core.Problem, int) {
	t.Helper()
	out, code := run(t, append([]string{"--json", "lint"}, args...)...)
	trimmed := strings.TrimSpace(out)
	if strings.HasPrefix(trimmed, "[") {
		var ps []core.Problem
		if err := json.Unmarshal([]byte(trimmed), &ps); err != nil {
			t.Fatalf("parse lint --json: %v\n%s", err, out)
		}
		return ps, code
	}
	var env map[string]json.RawMessage
	if json.Unmarshal([]byte(trimmed), &env) == nil {
		if _, ok := env["error"]; ok {
			return nil, code
		}
	}
	t.Fatalf("lint --json printed neither a problem array nor an error envelope (exit %d):\n%s", code, out)
	return nil, code
}

func hasCode(ps []core.Problem, code string) bool {
	for _, p := range ps {
		if p.Code == code {
			return true
		}
	}
	return false
}

// TestCLILintCodeAndExcludeFilter: --code is an allow-list, --exclude-code a
// deny-list, both warn-only here so the exit stays 0.
func TestCLILintCodeAndExcludeFilter(t *testing.T) {
	initStore(t)
	addTask(t, "haslink", "--body", "see [[t-zzzzz]]") // dangling-link warn

	ps, code := lintProblems(t, "--code", "dangling-link")
	if code != 0 {
		t.Fatalf("warn-only filter should exit 0, got %d", code)
	}
	if !hasCode(ps, "dangling-link") {
		t.Errorf("--code dangling-link should keep it: %v", ps)
	}

	ps, code = lintProblems(t, "--exclude-code", "dangling-link")
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if hasCode(ps, "dangling-link") {
		t.Errorf("--exclude-code dangling-link should drop it: %v", ps)
	}
}

// TestCLILintSeverityDrivesExit is the load-bearing spec: the filter drives the
// exit code. A real error (label-required) makes lint exit 2; excluding that code
// — or asking only for warnings — leaves no error in the reported set, so exit 0.
func TestCLILintSeverityDrivesExit(t *testing.T) {
	initStore(t)
	addTask(t, "no labels here")                  // add BEFORE requiring labels (add would reject it otherwise)
	writeConfig(t, "[labels]\nrequired = true\n") // now the label-less task is a label-required ERROR

	if _, code := lintProblems(t, "--severity", "error"); code != int(core.CodeValidation) {
		t.Fatalf("an error present -> exit 2, got %d", code)
	}
	ps, code := lintProblems(t, "--exclude-code", "label-required")
	if code != int(core.CodeOK) {
		t.Fatalf("excluding the only error must exit 0, got %d: %v", code, ps)
	}
	if hasCode(ps, "label-required") {
		t.Errorf("label-required should be excluded: %v", ps)
	}
	if _, code := lintProblems(t, "--severity", "warn"); code != int(core.CodeOK) {
		t.Fatalf("--severity warn hides errors -> exit 0, got %d", code)
	}
}

// TestCLILintProblemsKeepsErrorFindings pins the helper the lint tests read
// through: a board with an error-severity finding yields that finding beside
// exit 2. While lintProblems returned nil on any "error" substring, every
// "this code is absent" assertion run against such a board passed vacuously.
func TestCLILintProblemsKeepsErrorFindings(t *testing.T) {
	initStore(t)
	addTask(t, "no labels here")
	writeConfig(t, "[labels]\nrequired = true\n")

	ps, code := lintProblems(t)
	if code != int(core.CodeValidation) {
		t.Fatalf("an error present -> exit 2, got %d", code)
	}
	found := false
	for _, p := range ps {
		if p.Code == "label-required" && p.Severity == core.SevError {
			found = true
		}
	}
	if !found {
		t.Errorf("lintProblems dropped the error-severity label-required finding: %v", ps)
	}
}

// TestCLILintUnknownCodeExit2: an unknown --code / --exclude-code token is a loud
// exit 2 with the vocabulary in candidates (a closed vocabulary, like a lane) —
// never a silent empty listing.
func TestCLILintUnknownCodeExit2(t *testing.T) {
	initStore(t)
	for _, flag := range []string{"--code", "--exclude-code"} {
		fe, _ := runErr(t, "--json", "lint", flag, "no-such-code")
		if fe == nil || fe.Code != core.CodeValidation {
			t.Fatalf("%s no-such-code should be a validation error, got %+v", flag, fe)
		}
		found := false
		for _, c := range fe.Candidates {
			if c == "dangling-link" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s error should list the code vocabulary in candidates: %v", flag, fe.Candidates)
		}
	}
}

func TestCLILintUnknownSeverityExit2(t *testing.T) {
	initStore(t)
	out, code := run(t, "lint", "--severity", "info")
	if code != int(core.CodeValidation) {
		t.Fatalf("--severity info -> exit 2, got %d:\n%s", code, out)
	}
}

// TestCLILintIgnoreCodesConfig: [lint].ignore_codes suppresses a code everywhere,
// and an entry naming no real code warns (clamp-don't-reject) rather than erroring.
func TestCLILintIgnoreCodesConfig(t *testing.T) {
	initStore(t)
	writeConfig(t, "[lint]\nignore_codes = [\"dangling-link\", \"totally-made-up\"]\n")
	addTask(t, "haslink", "--body", "see [[t-zzzzz]]") // dangling-link warn

	ps, code := lintProblems(t, "--severity", "warn")
	if code != int(core.CodeOK) {
		t.Fatalf("exit = %d", code)
	}
	if hasCode(ps, "dangling-link") {
		t.Errorf("ignore_codes should suppress dangling-link everywhere: %v", ps)
	}
	// The typo'd ignore entry is surfaced as a config-clamp warn naming it.
	found := false
	for _, p := range ps {
		if p.Code == "config-clamp" && strings.Contains(p.Msg, "totally-made-up") {
			found = true
		}
	}
	if !found {
		t.Errorf("an unknown ignore_codes entry should warn (config-clamp): %v", ps)
	}
}

// TestLintCodeRegistryCoversEmitted greps every non-test .go file under internal/
// for a lint code literal and asserts it is registered in core.IsLintCode — so a
// new code that forgot to register (which would make `lint --code <new>` reject a
// real code) fails the build. Mirrors the source-grepping guards in scripts/.
func TestLintCodeRegistryCoversEmitted(t *testing.T) {
	// Patterns that spell a lint code at an emission site:
	//   Code: "x-y"            (keyed Problem literal)
	//   Problem{SevX, "x-y"    (positional Problem literal)
	//   cycleProblems(…, "x-y" / cycleProblemsGraph(…, "x-y"  (the code is the
	//   first string argument — matched by helper NAME, not by argument
	//   spelling, since anchoring on `idx,` silently skipped the Graph variant
	//   and epic-dep-cycle went unwatched)
	pats := []*regexp.Regexp{
		regexp.MustCompile(`Code:\s*"([a-z][a-z-]*)"`),
		regexp.MustCompile(`Problem\{Sev\w+,\s*"([a-z][a-z-]*)"`),
		regexp.MustCompile(`cycleProblems\w*\([^"]*"([a-z][a-z-]*)"`),
	}
	seen := map[string]string{} // code -> file where found
	root := filepath.Join("..") // internal/
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if strings.HasSuffix(path, "lint_filter.go") {
			return nil // the registry itself
		}
		if strings.HasSuffix(path, filepath.Join("app", "doctor.go")) {
			// doctor's findings are a SEPARATE closed vocabulary: they never flow
			// through lint's --code/--exclude-code/ignore_codes filter, so
			// registering them would make `lint --code board-behind` a valid
			// filter that can never match — the exact confusion the registry
			// exists to prevent. (schema-outdated, which lint ALSO emits, is
			// registered via lint's own emission site.)
			return nil
		}
		data, err := os.ReadFile(path) //nolint:gosec // test walks its own repo
		if err != nil {
			return err
		}
		for _, re := range pats {
			for _, m := range re.FindAllStringSubmatch(string(data), -1) {
				seen[m[1]] = path
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}
	for code, file := range seen {
		if !core.IsLintCode(code) {
			t.Errorf("lint code %q emitted in %s is NOT in core's lintCodes registry — add it (else `lint --code %s` rejects a real code)", code, file, code)
		}
	}
	// The reverse direction replaces the old `len(seen) < 20` tripwire, which a
	// single rotten pattern could never trip (three patterns, 40+ codes): every
	// REGISTERED code must also be seen at an emission site. A miss here means
	// either a dead registry entry (the code is never emitted — remove it) or an
	// emission form these patterns cannot read (add a pattern above).
	for _, code := range core.LintCodeList() {
		if _, ok := seen[code]; !ok {
			t.Errorf("registered lint code %q was not found at any emission site — dead registry entry, or an emission form the patterns above cannot see", code)
		}
	}
}
