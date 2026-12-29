#!/bin/sh
# check.sh — the full local verification, runnable by you or by Claude Code with
# no TTY. It mirrors the Go core of CI (build/vet/race-test/module hygiene/
# golangci-lint/govulncheck of source AND binary) plus every repo-specific guard,
# lints at exactly the golangci-lint version CI pins (installed on first use),
# says when the local Go is not the one CI runs, and runs the workflow/TOML
# linters (actionlint, taplo, zizmor), the prose lints (vale, textlint, when the
# branch or the tree changes what they read) and the commit lint (glyph, over
# origin/main..HEAD) when they are on PATH. A green run here is NOT a green CI:
# go-bite (does each new test fail against the pre-PR source?), go-deadcode (does
# only a test call a function?), the PR-title half of commit-lint and repo-policy
# have no local pass, and a linter that is not installed is skipped with a note,
# not failed — read the "skipped" lines.
# So is a govulncheck that cannot reach its database, as in a sandboxed session:
# its line and the last line both say NOT RUN.
# Use GOTOOLCHAIN=local on a Go 1.27+ host.
#
# Usage: sh scripts/check.sh [--skip-tests]
#   --skip-tests  run everything but the go test step, for a tree whose tests
#                 already ran on their own (scripts/test-parallel.sh). The step's
#                 line and the last line both say that no test ran. No other step
#                 can be left out.
set -eu
cd "$(dirname "$0")/.."

skip_tests=""
for arg in "$@"; do
  case "$arg" in
    --skip-tests) skip_tests=1 ;;
    *)
      echo "✖ unknown argument '$arg', nothing was run — usage: sh scripts/check.sh [--skip-tests]" >&2
      exit 2
      ;;
  esac
done
export GOTOOLCHAIN=local
# What the last line says this run did not cover; a step that could not run adds
# its name.
ci_only="CI-only gates not covered here: go-bite, go-deadcode, the PR-title half of commit-lint, repo-policy"

echo "→ marshaller single-path guard"
sh scripts/check-marshal-singlepath.sh

echo "→ schema write guard (no ordinary write may raise a board's schema)"
sh scripts/check-schema-write-guard.sh

echo "→ board-hook template syntax guard (POSIX sh -n)"
for h in scripts/board-hooks/post-merge scripts/board-hooks/post-rewrite scripts/board-hooks/pre-push; do
  sh -n "$h"
done
echo "  scripts/board-hooks/* parse clean"

# Mirrors go-ci.yml's module-hygiene step (build.yml calls that reusable), so a
# green run here matches CI. `go mod tidy -diff` prints the needed changes and
# exits non-zero WITHOUT touching go.mod/go.sum — under `set -e` it aborts on
# drift on its own, so no bare-`diff` footgun applies here. `go mod verify`
# then checks the cached module downloads haven't been altered since download
# (a cache-integrity check, not a go.sum re-derivation).
echo "→ module hygiene (go mod tidy -diff + verify)"
go mod tidy -diff
go mod verify

# CI runs `go-version: stable` (build.yml), the CURRENT Go release, while a
# host may sit on an older one; the lint broke twice on exactly that skew
# (build.yml's golangci note), so say when the two differ: pure text plus one
# 3-second lookup of what stable is today, skipped quietly offline.
ci_go="$(sed -n 's/^[[:space:]]*go-version:[[:space:]]*\([^[:space:]#]*\).*/\1/p' .github/workflows/build.yml | head -1)"
local_go="$(go env GOVERSION)"
if [ "$ci_go" = "stable" ]; then
  stable_go="$(curl -fsS --max-time 3 'https://go.dev/VERSION?m=text' 2>/dev/null | head -1 || true)"
  if [ -z "$stable_go" ]; then
    echo "→ go toolchain (local $local_go; CI runs go-version: stable — could not resolve stable offline, verdicts can differ)"
  elif [ "$stable_go" != "$local_go" ]; then
    echo "→ go toolchain (WARNING: local $local_go but CI runs stable = $stable_go, build.yml go-version: stable — verdicts can differ)"
  else
    echo "→ go toolchain ($local_go, matches CI's stable)"
  fi
elif [ -n "$ci_go" ] && [ "go$ci_go" != "$local_go" ] && [ "$ci_go" != "$local_go" ]; then
  echo "→ go toolchain (WARNING: local $local_go but CI pins go-version: $ci_go in build.yml — verdicts can differ)"
else
  echo "→ go toolchain ($local_go, matches build.yml)"
fi

echo "→ go build"
go build ./...

echo "→ go vet"
go vet ./...

if [ -n "$skip_tests" ]; then
  echo "→ go test -race (skipped by --skip-tests — NO TEST RAN; sh scripts/test-parallel.sh runs them)"
else
  echo "→ go test -race (all packages, side by side)"
  sh scripts/test-parallel.sh
fi

# golangci-lint runs at exactly the version build.yml pins, installed into a
# directory of its own. Not the PATH binary: that one tracks the fleet go-ci.yml
# default every other repo's CI runs, so it cannot also match this repo's pin,
# and a binary off the pin can give other verdicts (v2.12.x replays a deleted
# worktree's findings without their //nolint — t-fnzr). It must also be built
# by the Go that runs here, since it typechecks the stdlib with the go/types it
# was built with: a build from before a Go upgrade fails on the new stdlib. So
# the directory is named for both versions; with one directory for every Go, two
# sessions on different Go versions each deleted the build the other was using
# (t-nf2d). It is reinstalled whenever its version line does not name both, which
# catches a file that no longer runs, and its result cache goes with it. An
# install that cannot reach the proxy retries from the module cache; one that
# still fails stops here, since CI cannot install a pin with no release either.
# A sandboxed session can run what is in that directory but not write there: it
# lints with a result cache under $TMPDIR, and an install stops before it builds.
ci_lint="$(sed -nE "s/^[[:space:]]*golangci-lint-version:[[:space:]]+(v([0-9]+\.[0-9]+\.[0-9]+)|\"v([0-9]+\.[0-9]+\.[0-9]+)\"|'v([0-9]+\.[0-9]+\.[0-9]+)')([[:space:]]+#.*)?[[:space:]]*\$/\2\3\4/p" .github/workflows/build.yml | head -1)"
if [ -z "$ci_lint" ]; then
  echo "✖ no exact golangci-lint-version vX.Y.Z pin in .github/workflows/build.yml — check.sh reads only a plain or quoted vX.Y.Z on the key's own line, and lints at that pin" >&2
  exit 1
fi
go_ver="$(go env GOVERSION)"
lint_dir="${XDG_CACHE_HOME:-$HOME/.cache}/furrow-check/golangci-lint-v$ci_lint-$go_ver"
# A build made under a GOEXPERIMENT reports its Go as go1.N.M-X:<experiment>.
lint_ok() {
  "$lint_dir/golangci-lint" version 2>/dev/null |
    grep -qF -e "version $ci_lint built with $go_ver " -e "version $ci_lint built with $go_ver-X:"
}
# A real write, since the sandbox refuses one that the file modes allow.
can_write() {
  mkdir -p "$1" 2>/dev/null && probe="$(mktemp "$1/.probe.XXXXXX" 2>/dev/null)" && rm -f "$probe"
}
if ! lint_ok; then
  if ! can_write "$lint_dir"; then
    echo "✖ could not install golangci-lint v$ci_lint with $go_ver: this session cannot write $lint_dir — run sh scripts/check.sh once outside the sandbox, and every later run finds it there" >&2
    exit 1
  fi
  echo "→ golangci-lint v$ci_lint: installing the CI pin with $go_ver into $lint_dir"
  # go install skips a target whose build ID still reads as current, which a
  # truncated binary can, so the old file goes first.
  rm -rf "$lint_dir/golangci-lint" "$lint_dir/cache"
  lint_pkg="github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$ci_lint"
  GOBIN="$lint_dir" go install "$lint_pkg" ||
    GOBIN="$lint_dir" GOPROXY="file://$(go env GOMODCACHE)/cache/download" go install "$lint_pkg" ||
    true
  if ! lint_ok; then
    echo "✖ could not install golangci-lint v$ci_lint with $go_ver (the go error is above): a pin with no release fails CI too, and offline the module cache needs a copy" >&2
    exit 1
  fi
fi
lint_cache="${GOLANGCI_LINT_CACHE:-$lint_dir/cache}"
if [ -z "${GOLANGCI_LINT_CACHE:-}" ] && ! can_write "$lint_cache"; then
  lint_cache="${TMPDIR:-/tmp}/furrow-check-golangci-lint-v$ci_lint-$go_ver-cache"
  echo "→ golangci-lint: this session cannot write $lint_dir/cache, so the result cache is $lint_cache"
fi
echo "→ golangci-lint (v$ci_lint, the CI pin)"
# golangci-lint locks one file in $TMPDIR, whichever repo it lints, and exits 3
# when another run holds it for 5 seconds, so --allow-parallel-runners turns the
# lock off: the result cache is safe to share without it, being the go command's
# own cache code, which reads an entry another run is still writing as a miss.
GOLANGCI_LINT_CACHE="$lint_cache" "$lint_dir/golangci-lint" run --allow-parallel-runners ./...


# The release pipeline only ever runs on a tag, so a defect in .goreleaser.yaml /
# release.yml normally surfaces AFTER the draft is published and the cask pushed
# (v0.8.0). A snapshot build exercises it for real — the same job runs on every
# PR, so this is just the local mirror. Needs syft: without it the `sboms:` pipe
# (the thing that broke) does not run at all.
if command -v goreleaser >/dev/null 2>&1 && command -v syft >/dev/null 2>&1; then
  echo "→ release dry-run (goreleaser snapshot + artifact-shape assertions)"
  # The cask template reads HOMEBREW_TAP_DEPLOY_KEY even under --snapshot; the
  # dummy mirrors build.yml's, so the dry-run fails only for a real defect
  # (measured: without it every machine with syft failed here on the template).
  HOMEBREW_TAP_DEPLOY_KEY="${HOMEBREW_TAP_DEPLOY_KEY:-dry-run-not-a-real-key}" \
    goreleaser release --snapshot --clean --skip=publish,announce >/dev/null
  sh scripts/check-release-artifacts.sh dist
else
  echo "→ release dry-run (skipped — needs goreleaser + syft; CI runs it on every PR)"
fi

echo "→ build binary for live checks"
go build -o bin/furrow ./cmd/furrow
BIN="$(pwd)/bin/furrow"

# Both govulncheck modes CI runs (govulncheck.yml via the hub's go-vuln.yml):
# the source, and the compiled binary — the latter is what catches a stdlib
# vuln reachable in the shipped artifact (GO-2025-3595 shipped past a
# source-only scan, t-e8hm).
#
# vuln_scan <what> <govulncheck argument…>: a scan whose request for the database
# got no answer (offline, or the proxy or the TLS check of a sandbox) did not
# run, and the steps after it still do. Everything else fails as govulncheck
# does: a vulnerability (exit 3), a package that does not load, an HTTP status
# that is not 200. Only the request's own error starts with the method and the
# URL.
vuln_scan() {
  what="$1"
  shift
  echo "→ govulncheck ($what)"
  rc=0
  out="$(govulncheck "$@" 2>&1)" || rc=$?
  printf '%s\n' "$out"
  if [ "$rc" -eq 1 ] && printf '%s\n' "$out" | grep -q 'fetching vulnerabilities: Get "http'; then
    echo "→ govulncheck ($what: NOT RUN — no answer from its database, the error is above; CI runs it)"
    ci_only="$ci_only, govulncheck ($what: NOT RUN, no answer from its database)"
    return 0
  fi
  return "$rc"
}
if command -v govulncheck >/dev/null 2>&1; then
  vuln_scan source ./...
  vuln_scan "shipped binary" -mode binary "$BIN"
else
  echo "→ govulncheck (skipped — not installed; CI runs it)"
fi

# Every guard that interrogates the built binary lives in ONE shared script,
# called verbatim by CI (build.yml) — the two lists used to be hand-copied and
# drifted (CI missed the epic schema diff and most of the smoke).
FURROW_BIN="$BIN" sh scripts/check-live.sh

echo "→ release-pin guard (no version literal in sync-task-lane.yml, flake vendorHash freshness)"
sh scripts/check-version-lockstep.sh

# Release CONFIG/behavior invariants (ldflags -X path resolves to the real
# version package; GoReleaser publishes non-draft; release.yml's body comes from
# glyph's release-notes action). Pure text — no goreleaser needed, so unlike the
# artifact dry-run it always runs.
echo "→ release-config invariants guard"
sh scripts/check-release-invariants.sh

echo "→ docs size-budget guard"
sh scripts/check-docs-budget.sh

# The workflow/TOML linters CI runs as separate gates (actionlint.yml, taplo.yml,
# zizmor.yml — each a thin caller of the hub reusable). Run when installed, with
# the reusables' own flags; skipped with a note otherwise.
if command -v actionlint >/dev/null 2>&1; then
  echo "→ actionlint (workflow syntax + shellcheck over run: blocks)"
  actionlint -color
else
  echo "→ actionlint (skipped — not installed; CI runs it)"
fi
if command -v taplo >/dev/null 2>&1; then
  echo "→ taplo lint + fmt --check"
  taplo lint
  taplo fmt --check
else
  echo "→ taplo (skipped — not installed; CI runs it)"
fi
if command -v zizmor >/dev/null 2>&1; then
  echo "→ zizmor (Actions security, offline audits)"
  zizmor --no-online-audits .github/workflows
else
  echo "→ zizmor (skipped — not installed; CI runs it)"
fi

# The prose lints CI runs (vale.yml, textlint.yml, each a thin caller of the hub
# reusable), with the reusables' own flags and files, and like CI only when what
# they read has changed: on the branch since origin/main, or in the tree and not
# committed yet. A new file counts before it is added, or it would fail first in
# CI. CI pins its own version of each, so a verdict can differ.
prose_changed() {
  base="$(git merge-base origin/main HEAD 2>/dev/null)" || return 0
  [ -n "$(git diff --name-only "$base" -- "$@")$(git ls-files --others --exclude-standard -- "$@")" ]
}
# prose_files <pathspec…>: the files to lint, NUL-separated for xargs -0, without
# one that is deleted and not staged.
prose_files() {
  git -c core.quotePath=false ls-files --cached --others --exclude-standard -- "$@" |
    while IFS= read -r file; do
      if [ -e "$file" ]; then printf '%s\0' "$file"; fi
    done
}
if ! prose_changed '*.md' .vale.ini .github/vale; then
  echo "→ vale (skipped — no Markdown changed since origin/main)"
elif command -v vale >/dev/null 2>&1; then
  echo "→ vale (English prose over the Markdown)"
  prose_files '*.md' | xargs -0 vale --no-global
else
  echo "→ vale (NOT RUN — not installed; CI runs it on this change)"
  ci_only="$ci_only, vale"
fi
set -- ':(glob)**/CLAUDE.md' ':(glob)**/.claude/**/*.md'
if ! prose_changed "$@" .github/textlint.yml; then
  echo "→ textlint (skipped — no document for Claude changed since origin/main)"
elif command -v textlint >/dev/null 2>&1; then
  echo "→ textlint $(textlint --version) (Japanese prose over the documents for Claude; CI runs the version pinned in akira-toriyama/.github actions/textlint, so its verdict can differ)"
  prose_files "$@" | xargs -0 textlint --config .github/textlint.yml
else
  echo "→ textlint (NOT RUN — not installed; CI runs it on this change)"
  ci_only="$ci_only, textlint"
fi

# The commit half of CI's commit-lint gate (the PR title has no local pass):
# every commit on the branch, the range CI lints. A push that fails it costs a
# round trip, so it runs here when glyph is on PATH, skipped with a note like
# the other linters. origin/main may be absent on a fresh clone — then there is
# no range to lint and CI remains the authority.
if ! command -v glyph >/dev/null 2>&1; then
  echo "→ glyph lint (skipped — not installed; CI runs it)"
elif ! git rev-parse --verify -q origin/main >/dev/null 2>&1; then
  echo "→ glyph lint (skipped — no origin/main to range against; CI runs it)"
else
  echo "→ glyph lint (commit convention over origin/main..HEAD, what commit-lint runs in CI)"
  glyph lint --range origin/main..HEAD
fi

if [ -n "$skip_tests" ]; then
  echo "✓ every check but the tests passed — NO TEST RAN (--skip-tests); sh scripts/test-parallel.sh runs them ($ci_only)"
else
  echo "✓ all checks passed ($ci_only)"
fi
