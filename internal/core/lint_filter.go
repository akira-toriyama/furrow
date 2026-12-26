package core

import (
	"fmt"
	"maps"
	"slices"
)

// lintCodes is the authoritative registry of every stable kebab-case `code` that
// `furrow lint` can emit. It is the closed vocabulary two features check against:
//
//   - `lint --code`/`--exclude-code`, and a `config set` of the two keys below,
//     VALIDATE their tokens against it (CheckLintCodes) — an unknown token is
//     exit 2 with these as `candidates` (symmetric with an unknown lane:
//     clamp-don't-reject is a config-file policy, never for an explicit CLI arg).
//   - `[lint].ignore_codes` and `[lint.severity]`, as READ, are CLAMPED against
//     it — an unknown entry is a harmless no-op (it matches nothing) that `furrow
//     lint` warns about, never an error.
//
// Codes are produced at scattered emission sites across core, app, and cli — so
// this list, NOT those sites, is the single source of truth. EVERY new lint
// code MUST be registered here, or `lint --code <new>` would reject it as unknown
// and `ignore_codes = ["<new>"]` would warn about a code that really exists.
// TestLintCodeRegistryCoversEmitted (internal/cli) greps the tree and fails if an
// emitted code is missing here.
//
// What may be added: a check on furrow's own concepts, never one board's
// operating convention — not even switched off by default (docs/non-goals.md,
// "No board conventions in lint"). A candidate passes on either question:
//
//  1. Does a furrow command hide, refuse or get something wrong in that state
//     (next/brief's scope, a write, sync)?
//  2. Can it be written in furrow's own concepts alone, so that switching it on
//     for a board run differently raises nothing false? A board may hand it a
//     number or a switch whose meaning rides on a role furrow defines (the
//     default lane, an epic). It fails when the board hands it WORDS and the
//     message fixes what those words mean.
//
// title-scope-marker and provenance-missing failed both and left in v11: each
// shipped switched off, was switched on by one board, and made furrow carry
// words whose meaning only that board knew. A board that wants such a rule
// runs its own linter over `furrow ls --json`.
var lintCodes = map[string]bool{
	"anchor-invalid":          true,
	"anchor-missing":          true,
	"anchor-on-repeat":        true,
	"anchor-undated":          true,
	"anchor-unset":            true,
	"archive-backlog":         true,
	"asset-case-clash":        true,
	"asset-missing":           true,
	"blank-entry":             true,
	"updated-in-future":       true,
	"priority-duplicate":      true,
	"config-clamp":            true,
	"conflict-marker":         true,
	"control-char":            true,
	"dangling-link":           true,
	"dep-cycle":               true,
	"dep-missing":             true,
	"done-draft":              true,
	"done-unclosed":           true,
	"due-inversion":           true,
	"due-overdue":             true,
	"due-today":               true,
	"duplicate-id":            true,
	"effort-range":            true,
	"empty-id":                true,
	"epic-closed":             true,
	"epic-dep-cycle":          true,
	"epic-dep-missing":        true,
	"epic-dep-open":           true,
	"epic-duplicate-id":       true,
	"epic-empty":              true,
	"epic-id-pattern":         true,
	"epic-missing":            true,
	"epic-multi-active":       true,
	"epic-no-active":          true,
	"epic-open-closed":        true,
	"epic-required":           true,
	"epic-successor-closed":   true,
	"epic-successor-dep":      true,
	"epic-successor-missing":  true,
	"epic-successor-standing": true,
	"epic-unknown-lane":       true,
	"id-pattern":              true,
	"meta-type":               true,
	"missing-body":            true,
	"orphan-asset":            true,
	"orphan-body":             true,
	"oversized-asset":         true,
	"ready-blocked":           true,
	"reconcile-gap":           true,
	"repeat-fork":             true,
	"repeat-invalid":          true,
	"repeat-no-timezone":      true,
	"repeat-on-closed":        true,
	"archived-not-done":       true,
	"repeat-orphan-anchor":    true,
	"repo-as-label":           true,
	"repo-shape":              true,
	"shard-misnamed":          true,
	"shard-outdated":          true,
	"stale-inbox":             true,
	"start-passed":            true,
	"unknown-lane":            true,
	"unknown-meta-key":        true,
	"unknown-shard-key":       true,
	"value-range":             true,
}

// IsLintCode reports whether code is a known lint code (see lintCodes).
func IsLintCode(code string) bool { return lintCodes[code] }

// LintCodeList returns the known lint codes, sorted — the did-you-mean
// `candidates` array for an unknown `lint --code`/`--exclude-code` token.
func LintCodeList() []string { return slices.Sorted(maps.Keys(lintCodes)) }

// CheckLintCodes rejects the first token that is not a known lint code, with the
// full vocabulary in Candidates — the did-you-mean guard a closed vocabulary gets
// (symmetric with an unknown lane), so a typo'd code on a command line is a loud
// exit 2: `lint --code` would list nothing, and `config set` would store a key
// that does nothing.
func CheckLintCodes(codes []string) error {
	for _, c := range codes {
		if !IsLintCode(c) {
			return &Error{
				Code:       CodeValidation,
				Kind:       KindValidation,
				Msg:        fmt.Sprintf("unknown lint code %q (`furrow vocab lint-codes` prints the vocabulary)", c),
				Candidates: LintCodeList(),
			}
		}
	}
	return nil
}

// ProblemFilter narrows a lint problem set. The zero value filters nothing.
//
// It drives BOTH the printed problems AND lint's exit code: a problem removed
// here is treated as if lint never found it, so excluding or ignoring the last
// error makes `furrow lint` exit 0. That is the whole point — a permanently-dead
// check (a `reconcile-gap` that will always fire, say) can be silenced so it stops
// reddening CI, without hand-grepping `--json`.
type ProblemFilter struct {
	// IgnoreCodes drops these codes entirely ([lint].ignore_codes: a check the
	// operator has permanently opted out of). An entry naming no real code matches
	// nothing here — the warning about the typo is raised by app.Lint.
	IgnoreCodes []string
	// Codes is an allow-list: when non-empty, ONLY these codes survive (--code).
	Codes []string
	// ExcludeCodes drops these codes (--exclude-code). It wins over Codes when a
	// code appears in both — an explicit exclusion is the stronger intent.
	ExcludeCodes []string
	// Severity, when non-empty, keeps only problems of exactly this severity
	// ("error" | "warn"): --severity error is the errors-only CI view, --severity
	// warn the warnings-only view. An EXACT match (not a floor), since there are
	// only two levels and "only warns" is the useful reading of the second.
	Severity string
}

// FilterProblems returns the subset of ps that survives f, in the original order.
// Application order per problem: ignore, then allow-list (Codes), then exclude,
// then severity — so ExcludeCodes overrides Codes, and Severity narrows whatever
// the code filters left.
func FilterProblems(ps []Problem, f ProblemFilter) []Problem {
	ignore := setFromSlice(f.IgnoreCodes)
	allow := setFromSlice(f.Codes)
	exclude := setFromSlice(f.ExcludeCodes)
	out := make([]Problem, 0, len(ps))
	for _, p := range ps {
		if ignore[p.Code] {
			continue
		}
		if len(allow) > 0 && !allow[p.Code] {
			continue
		}
		if exclude[p.Code] {
			continue
		}
		if f.Severity != "" && p.Severity != f.Severity {
			continue
		}
		out = append(out, p)
	}
	return out
}

// ApplySeverity rewrites each problem's Severity per the overrides map (lint
// code -> SevError | SevWarn) — the [lint.severity] board policy, applied
// in-place-by-value so callers get a slice they may sort or filter without
// aliasing the input. It is deliberately a TRANSFORM separate from
// FilterProblems: the override changes what a finding IS (its level, and with
// it lint's exit code and the sync ride-along's error count), not whether it is
// shown, and it must land BEFORE any severity-keyed sort or --severity filter
// so those see the effective level. Idempotent. Callers pass a VALIDATED map — unknown codes are harmless here (they
// match nothing), but level validation is the config loader's job and code
// vocabulary warnings are app.Lint's.
func ApplySeverity(ps []Problem, overrides map[string]string) []Problem {
	if len(overrides) == 0 {
		return ps
	}
	out := make([]Problem, len(ps))
	for i, p := range ps {
		if lv, ok := overrides[p.Code]; ok && (lv == SevError || lv == SevWarn) {
			p.Severity = lv
		}
		out[i] = p
	}
	return out
}

// setFromSlice builds a membership set, or nil for an empty input (so callers can
// cheaply test len()==0 / a nil map reads false for any key).
func setFromSlice(ss []string) map[string]bool {
	if len(ss) == 0 {
		return nil
	}
	m := make(map[string]bool, len(ss))
	for _, s := range ss {
		m[s] = true
	}
	return m
}
