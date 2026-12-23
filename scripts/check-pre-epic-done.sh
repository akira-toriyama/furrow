#!/bin/sh
# check-pre-epic-done.sh — runs scripts/pre-epic-done.sh against a BUILT furrow
# and a scratch board, with a stand-in for gh's release list.
#
# The script and the binary meet only when a session closes an epic, months
# apart: it reads `furrow epic show --json` and `furrow ls --json`, and a
# renamed key or flag turns its verdict into a guess. glyph's twin was written
# against furrow v10 (`.status`, `ls -s done`) and under v11 holds a close the
# rule passes. So the verdicts are held here against the real reads: each row
# of the rule in the script's header, the command a hold prints (run as
# printed, then the close passes), and the fail-open exits.
#
# Usage: FURROW_BIN=/path/to/furrow sh scripts/check-pre-epic-done.sh
set -eu
cd "$(dirname "$0")/.."

BIN="${FURROW_BIN:?set FURROW_BIN to the built furrow binary}"
case "$BIN" in
  /*) ;;
  *) BIN="$(pwd)/$BIN" ;;
esac
if ! command -v jq >/dev/null 2>&1; then
  echo "  skipped — jq is not installed (the script under test needs it; CI has it)"
  exit 0
fi
script="$(pwd)/scripts/pre-epic-done.sh"

work="$(mktemp -d "${TMPDIR:-/tmp}/check-pre-epic-done.XXXXXX")"
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin" "$work/board"
# The same isolation as check-live.sh's smoke: the user config could redirect
# the scratch board.
export XDG_CONFIG_HOME="$work/xdg"
export FURROW_DIR="$work/board/.furrow"

# The stand-in for gh: the release list is the file RELEASES names, and a
# missing file is the API call failing.
cat > "$work/bin/gh" <<'EOF'
#!/bin/sh
[ -f "${RELEASES:-}" ] || exit 1
cat "$RELEASES"
EOF
chmod +x "$work/bin/gh"
release() { printf '{"tag_name": "%s", "published_at": "%s", "draft": false, "prerelease": false}' "$1" "$2"; }
# Every done task in this run closes today, so 2099 is after the last refresh
# and 2000 is before it.
printf '[%s, %s]\n' "$(release v99.1.0 2099-01-01T00:00:00Z)" "$(release v99.0.1 2099-01-02T00:00:00Z)" > "$work/minor-since.json"
printf '[%s, %s]\n' "$(release v99.0.1 2099-01-02T00:00:00Z)" "$(release v1.2.0 2000-01-01T00:00:00Z)" > "$work/patch-since.json"

OURS=akira-toriyama/furrow
EXAMPLE=akira-toriyama/furrow-usage-example

# $1 = epic id, $2 = release list (a path; one that does not exist fails gh).
# Leaves the exit code in $rc, stdout in $work/out and stderr in $work/err.
verdict() {
  rc=0
  ( cd "$work/board"
    FURROW="$BIN" GH="$work/bin/gh" RELEASES="$2" sh "$script" "$1"
  ) > "$work/out" 2> "$work/err" || rc=$?
}

die() {
  echo "✖ $1" >&2
  echo "--- stdout ---" >&2
  cat "$work/out" >&2
  echo "--- stderr ---" >&2
  cat "$work/err" >&2
  exit 1
}

# pass <what>: exit 0 with nothing said. hold <what> <text>: exit 1 naming
# <text>. open <what> <text>: the fail-open exit — 0, with the reason on stderr.
pass() {
  [ "$rc" -eq 0 ] || die "$1: exit $rc, want a pass (0)"
  [ ! -s "$work/out" ] && [ ! -s "$work/err" ] || die "$1: a pass must print nothing"
}
hold() {
  [ "$rc" -eq 1 ] || die "$1: exit $rc, want a hold (1)"
  grep -qF -- "$2" "$work/out" || die "$1: the hold does not say \"$2\""
}
open() {
  [ "$rc" -eq 0 ] || die "$1: exit $rc, want the fail-open exit (0)"
  grep -qF -- "$2" "$work/err" || die "$1: stderr does not say \"$2\""
  grep -qF "the close goes ahead" "$work/err" || die "$1: stderr does not say the close goes ahead"
}

task() { "$BIN" --json add "$@" | jq -r .id; }
# An epic belongs to the repos of its tasks. The one task here is done, as an
# epic's are when it closes: the epic still belongs to $2 and uses no repo.
epic() {
  id="$("$BIN" --json epic add "$1" | jq -r .id)"
  "$BIN" done "$(task "work in $2" -e "$id" -r "$2" --lane ready)" >/dev/null
  echo "$id"
}

( cd "$work/board"
  "$BIN" init >/dev/null
  "$BIN" config set lanes.order inbox,backlog,ready,in-progress,waiting,done,icebox,bin >/dev/null
  "$BIN" config set lanes.terminal done,icebox,waiting,bin >/dev/null
)
cd "$work/board"

# An epic of another repo is not this script's to judge, whatever was released.
other="$(epic "another repo's epic" akira-toriyama/glyph)"
verdict "$other" "$work/minor-since.json"
pass "an epic that does not belong to $OURS"

# No done refresh task anywhere yet: nothing to measure from.
e="$(epic "an epic of furrow" "$OURS")"
verdict "$e" "$work/minor-since.json"
open "a board with no done refresh task" "no done examples-refresh task of $EXAMPLE on the board to measure from"

# Another repo's refresh, done, in an epic of furrow: it carries the label and
# not the example, so it neither settles the epic nor dates the last refresh.
foreign="$(task "refresh of glyph's examples" -e "$e" -l examples-refresh -r akira-toriyama/glyph-usage-example --lane ready)"
"$BIN" done "$foreign" >/dev/null
verdict "$e" "$work/minor-since.json"
open "another repo's done refresh in the epic" "no done examples-refresh task of $EXAMPLE on the board to measure from"

# The first refresh, done in an epic of its own: the board's baseline.
base="$(epic "the epic that last refreshed the example" "$OURS")"
first="$(task "refresh the example" -e "$base" -l examples-refresh -r "$EXAMPLE" --lane ready)"
verdict "$base" "$work/minor-since.json"
hold "rule 2, an open refresh task in the epic" "$first (ready)"
"$BIN" done "$first" >/dev/null
verdict "$base" "$work/minor-since.json"
pass "rule 1, a done refresh task in the epic"

# Rule 3 on the epic with no refresh task of its own.
verdict "$e" "$work/patch-since.json"
pass "rule 3, only a patch and an older minor since the last refresh"
verdict "$e" "$work/minor-since.json"
hold "rule 3, a minor since the last refresh" "furrow has published v99.1.0 since then"
verdict "$e" "$work/no-such-list.json"
open "a release list gh cannot read" "gh could not list the releases of $OURS"
verdict e-nosuchepic "$work/minor-since.json"
open "an epic furrow cannot show" "furrow epic show e-nosuchepic failed"

# The command the hold prints runs as printed, and settles the epic: open it
# holds (rule 2), in bin or done it passes (rule 1).
verdict "$e" "$work/minor-since.json"
add="$(sed -n 's/^  \(furrow add .*\)$/\1/p' "$work/out")"
[ -n "$add" ] || die "the hold prints no \`furrow add\` line"
mkdir "$work/path"
ln -s "$BIN" "$work/path/furrow"
( PATH="$work/path:$PATH" sh -c "$add" ) > "$work/add.out" 2> "$work/add.err" || {
  cat "$work/add.out" "$work/add.err" >&2
  die "the \`furrow add\` the hold prints failed: $add"
}
asked="$("$BIN" --json ls -e "$e" -l examples-refresh -r "$EXAMPLE" | jq -r '.[0].id // empty')"
[ -n "$asked" ] || die "the printed \`furrow add\` made no refresh task in $e: $add"
verdict "$e" "$work/minor-since.json"
hold "the task the printed command made, still open" "$asked (ready)"
"$BIN" move "$asked" bin >/dev/null
verdict "$e" "$work/minor-since.json"
pass "rule 1, the refresh task moved to bin"

# The last refresh still counts from the archive.
"$BIN" archive "$first" >/dev/null
later="$(epic "a later epic of furrow" "$OURS")"
verdict "$later" "$work/patch-since.json"
pass "rule 3, the last refresh read from the archive"
verdict "$later" "$work/minor-since.json"
hold "rule 3, a minor since the archived refresh" "furrow has published v99.1.0 since then"

echo "  pre-epic-done.sh: the three rules, the printed \`furrow add\`, and the fail-open exits hold against this binary"
