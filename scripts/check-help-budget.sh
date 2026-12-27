#!/bin/sh
# check-help-budget.sh — a cap on the words of each command's --help, and one on
# all of them together. Nine tenths of what a coding agent reads of furrow is
# --help, and it pays for the length each time. With no cap, the helps grew from
# 30.5k words to 39.4k while v12 was built, and then had to be cut to 18.2k. A cap
# turns the next growth into a decision: shorten the help, or raise its cap HERE in
# the same change and say why in the commit.
#
# What to leave out first: how the command works inside (a comment beside the
# code), what an error message says already, and what another command's help says
# (name that help).
#
# A cap is the length when it was set plus 5%, or plus 40 words where that is
# more, rounded up to a multiple of 10. That leaves room for a correction and for
# a flag or two, which take about 20 words each. total_cap is the sum plus 5%,
# rounded up to a multiple of 100, so it is reached before every help has used its
# own room.
#
# The cut aimed at 1,200 words at most for a help, and at half of its length for
# one that had more than 400. A row that missed either has its reason above it.
#
# Usage: [FURROW_BIN=/path/to/furrow] sh scripts/check-help-budget.sh
# Without FURROW_BIN it builds bin/furrow. check-live.sh calls it, so check.sh and
# CI do.
set -eu
cd "$(dirname "$0")/.."

self=scripts/check-help-budget.sh
total_cap=19200

bin="${FURROW_BIN:-}"
if [ -z "$bin" ]; then
  GOTOOLCHAIN=local go build -o bin/furrow ./cmd/furrow
  bin="$(pwd)/bin/furrow"
fi

dir="$(mktemp -d "${TMPDIR:-/tmp}/check-help-budget.XXXXXX")"
trap 'rm -rf "$dir"' EXIT

cat >"$dir/caps" <<'BUDGET'
1130 furrow
960 furrow add
440 furrow apply
310 furrow archive
220 furrow attach
# What each JSON key means: `furrow schema board` sends its reader here.
450 furrow board
480 furrow brief
230 furrow check
160 furrow config
200 furrow config init
380 furrow config set
290 furrow doctor
720 furrow done
700 furrow edit
# The epic lanes and `slot_repos`: `epic move` and `epic show` send their reader here.
540 furrow epic
# Its usage and flags alone are half of it.
320 furrow epic add
500 furrow epic done
300 furrow epic ls
400 furrow epic move
250 furrow epic rm
# Its usage and flags alone are half of it.
340 furrow epic search
700 furrow epic set
# The dep stages: the glossary sends its reader here.
410 furrow epic show
240 furrow init
350 furrow lint
1060 furrow ls
# What `ready-blocked` refuses: `set` and `lint` send their reader here.
440 furrow move
530 furrow next
420 furrow note
250 furrow reconcile
580 furrow revisit
270 furrow rm
360 furrow schema
530 furrow search
1250 furrow set
560 furrow show
350 furrow stats
# 18 failure kinds, each with what a re-run does about it.
1280 furrow sync
220 furrow tidy
250 furrow unarchive
630 furrow upgrade
100 furrow version
90 furrow vocab
BUDGET

# Every command: the root, each row of `furrow commands`, and the parent of a
# nested one (`epic set` -> `epic`), which has no row. A row's command ends at
# its first argument. Through a file, not a pipe, which would hide a failure of
# the binary.
"$bin" commands >"$dir/table"
sed -n 's/^| `\([^`]*\)`.*/furrow \1/p' "$dir/table" | awk '
  {
    path = ""
    for (i = 1; i <= NF && $i ~ /^[a-z][a-z-]*$/; i++) {
      path = path (i > 1 ? " " : "") $i
      if (!seen[path]++) print path
    }
  }' >"$dir/commands"

status=0
total=0
while read -r command; do
  # The words after `furrow` are the arguments that name the command.
  # shellcheck disable=SC2086
  "$bin" ${command#furrow} --help >"$dir/help"
  words="$(wc -w <"$dir/help" | tr -d ' ')"
  total=$((total + words))
  cap="$(sed -n "s/^\([0-9][0-9]*\) $command\$/\1/p" "$dir/caps")"
  if [ -z "$cap" ]; then
    room=$((words / 20))
    [ "$room" -ge 40 ] || room=40
    echo "✖ \`$command --help\` has $words words and no cap: add the row \"$(((words + room + 9) / 10 * 10)) $command\" to $self" >&2
    status=1
  elif ! [ "$words" -le "$cap" ]; then # fails on two rows too, which -gt lets pass
    echo "✖ \`$command --help\` has $words words, over its cap of $cap: shorten it, or raise the cap in $self with a reason" >&2
    status=1
  fi
done <"$dir/commands"

sed -n 's/^[0-9][0-9]* //p' "$dir/caps" >"$dir/capped"
while read -r command; do
  if ! grep -qxF "$command" "$dir/commands"; then
    echo "✖ $self caps \`$command\`, which is not a command: remove its row" >&2
    status=1
  fi
done <"$dir/capped"

if [ "$total" -gt "$total_cap" ]; then
  echo "✖ the --help of every command together has $total words, over the cap of $total_cap: shorten one, or raise total_cap in $self with a reason" >&2
  status=1
fi

if [ "$status" -eq 0 ]; then
  echo "ok — each --help is within its cap, and all $(wc -l <"$dir/commands" | tr -d ' ') together have $total words of $total_cap"
fi
exit "$status"
