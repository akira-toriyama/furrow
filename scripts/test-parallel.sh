#!/bin/sh
# test-parallel.sh — `go test -race ./...`, faster: the packages that take most
# of the time (`split` below) are cut into pieces by test name, and the pieces
# run side by side. Every other package runs whole, in one piece more.
#
# Each piece is a plain `go test -run '^(A|B|…)$'`, not a prebuilt binary, so it
# keeps what `go test` does (the timeout, the vet, the package's directory, the
# failure of a test that exits 0) and its result cache: linking a piece costs
# half a second, and a second run with nothing changed is served from the cache.
#
# No test can drop out unseen: the run ends by comparing the tests `go test
# -list` names with the tests that reported a result, package by package, and a
# listed test with no result fails it.
#
# One thing `go test -race ./...` sees and this does not: a data race between two
# t.Parallel tests, since a piece runs one test at a time. CI runs the former.
#
# Usage: sh scripts/test-parallel.sh
#   TEST_JOBS=N   run at most N tests at once, t.Parallel or not (default: half
#                 the CPUs, since other sessions test on the same machine).
#                 Lower it when the machine is busy: at a load average of 150,
#                 tests failed on their lock timeouts (t-xgca).
#   TEST_TIMEOUT=D  go test's -timeout for each piece, such as 90m (default:
#                 180/N minutes, at least 30: a lower TEST_JOBS raises it).
#
# The run starts by naming the folder of its logs. A failure prints the output
# of the tests that failed, and that folder again. The logs are removed only
# when everything passed. A pass names the tests that were skipped, each with
# its reason: a sandboxed session skips some.
set -eu
cd "$(dirname "$0")/.."

split="internal/cli internal/app"

cpus="$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 2)"
jobs="${TEST_JOBS:-$(( (cpus + 1) / 2 ))}"
case "$jobs" in
  '' | 0* | *[!0-9]*)
    echo "✖ TEST_JOBS must be a positive whole number, got '$jobs'" >&2
    exit 2
    ;;
esac
# go test cuts a test binary after 10 minutes unless told otherwise. A piece runs
# one test at a time, and a busy machine slows it more: at TEST_JOBS=3 and a load
# average of 25 on 8 CPUs, every internal/app piece was cut at 10 minutes with no
# test failed, and the slowest took 19 when given longer (t-5zar). A piece holds
# 1/N of its package's tests, so it gets 180/N minutes: three times that at N=3.
timeout=$(( 180 / jobs ))
[ "$timeout" -ge 30 ] || timeout=30
timeout="${TEST_TIMEOUT:-${timeout}m}"

# Under $TMPDIR: a bare `mktemp -d` on macOS ignores it, and the folder it picks
# is closed to a sandboxed session.
work="$(mktemp -d "${TMPDIR:-/tmp}/test-parallel.XXXXXX")"
keep=""
trap '[ -n "$keep" ] || rm -rf "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
# Other sessions on the same machine leave folders of the same name beside it.
echo "  logs: $work"

# Both print "package<TAB>test" lines. `go test` names the package on the line
# that closes its output. Only a subtest has a slash in its name, and a result
# can follow text a test printed without a newline, so it is matched anywhere.
listed() {
  awk -F '\t' '
    /^(Test|Fuzz|Example)[^ \t]*$/ { name[++n] = $0; next }
    /^(ok|FAIL) *\t/ { for (i = 1; i <= n; i++) print $2 "\t" name[i]; n = 0 }' "$@"
}
reported() {
  awk -F '\t' '
    match($0, /--- (PASS|FAIL|SKIP): [^ \/]+ \([0-9.]+s\)$/) {
      split(substr($0, RSTART, RLENGTH), word, " "); name[++n] = word[3]; next
    }
    /^(ok|FAIL) *\t/ { for (i = 1; i <= n; i++) print $2 "\t" name[i]; n = 0 }' "$@"
}

# Listing compiles every test, so the pieces find the build cache warm, and a
# package that does not build stops the run here, as does a TEST_TIMEOUT that is
# not a duration.
echo "  building and listing the tests"
if ! go test -race -p "$jobs" -timeout "$timeout" -list . ./... >"$work/list.out" 2>&1; then
  grep -vE '^((Test|Fuzz|Example|Benchmark)[^ ]*$|ok |\? )' "$work/list.out" >&2 || true
  echo "✖ the tests did not build or could not be listed (above); nothing ran" >&2
  exit 1
fi
# -u: a package and its _test package may each hold a test of the same name, and
# one -run pattern runs both.
listed "$work/list.out" | LC_ALL=C sort -u >"$work/listed"
[ -s "$work/listed" ] || { echo "✖ go test -list named no test" >&2; exit 1; }

# One file per piece holds the arguments after `go test`: a -run pattern and
# the packages. The names are dealt out in turn, so slow neighbours part. The
# pieces start in the order of their file names: the rest comes first, since it
# is the longest piece and would otherwise run on alone at the end.
module="$(go list -m)"
rest="$(go list ./...)"
order=1
for pkg in $split; do
  order=$((order + 1))
  rest="$(printf '%s\n' "$rest" | grep -vxF "$module/$pkg")"
  awk -F '\t' -v pkg="$module/$pkg" -v jobs="$jobs" -v out="$work/$order-${pkg##*/}" '
    $1 == pkg { i = n++ % jobs; run[i] = run[i] (run[i] == "" ? "" : "|") $2 }
    END { for (i in run) printf "^(%s)$\n%s\n", run[i], pkg >(out "-" i ".piece") }' "$work/listed"
done
printf '.\n%s\n' "$rest" >"$work/1-rest.piece"

# go test's own exit code is dropped on purpose: each piece leaves a .failed
# file instead, so one failure does not stop the pieces still waiting.
cat >"$work/run.sh" <<'EOF'
timeout="$1" piece="$2"
{ read -r run; pkgs="$(cat)"; } <"$piece"
# $pkgs is a list of import paths: split it.
# shellcheck disable=SC2086
go test -race -v -p 1 -parallel 1 -timeout "$timeout" -run "$run" $pkgs >"${piece%.piece}.log" 2>&1 || : >"${piece%.piece}.failed"
EOF
echo "  running $(wc -l <"$work/listed" | tr -d ' ') tests, at most $jobs at once (TEST_JOBS), each piece cut after $timeout (TEST_TIMEOUT)"
find "$work" -name '*.piece' | LC_ALL=C sort | tr '\n' '\0' | xargs -0 -n 1 -P "$jobs" sh "$work/run.sh" "$timeout"

reported "$work"/*.log | LC_ALL=C sort -u >"$work/reported"
LC_ALL=C comm -23 "$work/listed" "$work/reported" >"$work/no-result"

for failed in "$work"/*.failed; do
  [ -e "$failed" ] || continue
  keep=1
  log="${failed%.failed}.log"
  # Under -v go test prints every test's output. Keep it by top-level test (the
  # `=== … NAME` and `--- …: NAME` lines say whose turn it is), print the tests
  # that failed, and print what ends the whole process (a panic, a race report)
  # whoever it interrupted.
  awk '
    function top(name) { sub(/\/.*/, "", name); return name }
    /^=== [A-Z]+ / { cur = top($3) }
    match($0, /--- (PASS|FAIL|SKIP): [^ ]+ \([0-9.]+s\)$/) {
      split(substr($0, RSTART, RLENGTH), word, " ")
      cur = top(word[3]); if (word[2] == "FAIL:") bad[cur] = 1
    }
    /^(panic: |fatal error: |WARNING: DATA RACE)/ { cur = "/process"; bad[cur] = 1 }
    /^(ok|FAIL) *\t/ { flush(); if ($1 == "FAIL") print; next }
    /^(PASS|FAIL)$/ { next }
    /^=== (RUN|PAUSE|CONT|NAME) / { next }
    { if (!(cur in text)) order[++n] = cur; text[cur] = text[cur] $0 "\n" }
    END { flush() }
    function flush(  i) {
      for (i = 1; i <= n; i++) if (order[i] in bad) { printf "%s", text[order[i]]; shown = 1 }
      split("", text); split("", bad); n = 0; cur = ""
    }' "$log" >"$work/shown"
  # A process that died without naming a test: show how it ended.
  grep -qvE '^FAIL' "$work/shown" || tail -n 40 "$log" >"$work/shown"
  cat "$work/shown" >&2
done

if [ -s "$work/no-result" ]; then
  keep=1
  echo "✖ $(wc -l <"$work/no-result" | tr -d ' ') listed tests reported no result (they did not run, or the process died first):" >&2
  head -n 20 "$work/no-result" >&2
fi
if [ -n "$keep" ]; then
  find "$work" -type f ! -name '*.log' -exec rm -f {} +
  if grep -q '^panic: test timed out' "$work"/*.log; then
    echo "✖ a piece ran past its $timeout: give it longer with TEST_TIMEOUT, or lower TEST_JOBS" >&2
  fi
  echo "✖ go test failed; full logs: $work" >&2
  exit 1
fi
# t.Skip prints its reason on the line before the result.
awk -F '\t' '
  /^=== / { why = ""; next }
  match($0, /--- SKIP: [^ \/]+ \([0-9.]+s\)$/) {
    split(substr($0, RSTART, RLENGTH), word, " "); skip[++n] = word[3] ": " why; next
  }
  /^(ok|FAIL) *\t/ { for (i = 1; i <= n; i++) print "  skipped: " $2 " " skip[i]; n = 0; next }
  { why = $0; sub(/^ +/, "", why) }' "$work"/*.log
echo "  $(wc -l <"$work/reported" | tr -d ' ') tests passed or skipped, all that go test -list names"
