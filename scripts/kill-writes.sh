#!/bin/sh
# kill-writes.sh — a real `kill -9` in the middle of a write, then the same
# command again, against a BUILT furrow and a scratch board. The Go tests stop a
# write after each file with an injected error; this is the same question asked
# of the operating system. check.sh and CI do not call it: run it by hand after a
# change to the order or the grouping of a write (internal/app/unfinished.go,
# internal/store/fsstore).
#
# One round: put the board back, start the command, kill it after some
# milliseconds, run the same command again. The delays spread evenly from 5 ms to
# a little more than an unstopped run takes (the middle one of three), so more
# rounds make finer steps. A run that finished before the kill is not run again:
# after it, the same command is a second command.
#
# WRONG is a round whose second run
#   - exits non-zero,
#   - leaves a board that differs from the one an unstopped run leaves, in any
#     file outside .local/ or in what lint says about it (the times and the
#     random ids that the command itself writes are masked, and so is the stamp
#     that opens every line of a body record; the .tmp-… file a kill can leave
#     is not counted), or
#   - leaves the record of the stopped write, .local/unfinished-write.
# The first one is shown as a diff. Exit 0: no round is wrong. Exit 1: a round
# is wrong, or no kill landed between two files of the write, so the run shows
# nothing and needs more rounds.
#
# Usage: FURROW_BIN=/path/to/furrow sh scripts/kill-writes.sh <case> [rounds]
#   case     note | add | epic-add | attach | rm | archive | apply | done |
#            batch-done (30 repeating tasks) | epic-done (--activate --note) |
#            anchor (an epic's anchor moves five followers) |
#            upgrade (--yes, on a v13 board and its archive; run it before a
#            flag day. Only its save of the tasks is recorded: a store's version
#            is raised last, and the next run converts what this one did not)
#   rounds   default 100
#
# A round takes about 0.4 s in a sandboxed session on a 12-core Mac, so 100 take
# under a minute; a round of batch-done takes 4 s, so give it 20. Cases can run
# side by side, each on its own board. Needs perl and rsync.
set -eu

usage="usage: FURROW_BIN=/path/to/furrow sh scripts/kill-writes.sh <note|add|epic-add|attach|rm|archive|apply|done|batch-done|epic-done|anchor|upgrade> [rounds]"
case="${1:-}"
rounds="${2:-100}"
case "$rounds" in
  '' | 0* | *[!0-9]*) echo "✖ rounds must be a positive whole number, got '$rounds' — $usage" >&2; exit 2 ;;
esac
bin="${FURROW_BIN:?set FURROW_BIN to the built furrow binary}"
case "$bin" in
  /*) ;;
  *) bin="$(pwd)/$bin" ;;
esac
[ -x "$bin" ] || { echo "✖ FURROW_BIN names no program that can run: $bin" >&2; exit 2; }

v13="$(cd "$(dirname "$0")/.." && pwd)/internal/app/testdata/board-v13"

work="$(mktemp -d "${TMPDIR:-/tmp}/kill-writes.XXXXXX")"
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Nothing of this machine's own boards or config is read: the board is the
# scratch one, and HOME is empty.
unset FURROW_BOARD FURROW_DIR FURROW_AS
export HOME="$work" XDG_CONFIG_HOME="$work/.config"
board="$work/repo/.furrow"
mkdir "$work/repo"
cd "$work/repo"
# quiet <furrow args…>: a set-up command, whose output shows only when it fails.
quiet() { "$bin" "$@" >"$work/out" 2>&1 || { cat "$work/out" >&2; exit 1; }; }
quiet init
export FURROW_DIR="$board"
quiet config set due.timezone UTC

# made <furrow args…>: run a write that makes a task or an epic, print its id.
made() { "$bin" "$@" --json | sed -n 's/^ *"id": "\([te]-[^"]*\)".*/\1/p' | head -1; }

# The fixture of each case, then the command to kill as the positional
# parameters.
case "$case" in
  note)
    set -- note "$(made add plain -r o/r)" progress ;;
  add)
    set -- add "new task" -r o/r ;;
  epic-add)
    set -- epic add "new epic" ;;
  attach | rm | archive | apply)
    x="$(made add target -r o/r)"
    y="$(made add dependent -r o/r --dep "$x" --body "see [[$x]]")"
    echo "not really a png" >"$work/shot.png"
    case "$case" in
      attach) set -- attach "$x" "$work/shot.png" ;;
      rm)
        "$bin" attach "$x" "$work/shot.png" >/dev/null
        set -- rm "$x" --force --yes ;;
      archive)
        "$bin" attach "$x" "$work/shot.png" >/dev/null
        "$bin" set "$y" --rm-dep "$x" >/dev/null
        "$bin" "done" "$x" >/dev/null
        set -- archive "$x" --yes ;;
      apply)
        echo "SetLane-task: $x in-progress" >"$work/pr.md"
        set -- apply --on merge --source "o/r#7" --text-file "$work/pr.md" ;;
    esac ;;
  done)
    set -- "done" "$(made add rep -r o/r --repeat daily --due 2027-01-01)" ;;
  batch-done)
    set -- "done"
    for k in $(seq 30); do
      set -- "$@" "$(made add "r$k" -r o/r --repeat daily --due 2027-01-01)"
    done
    set -- "$@" --note finished ;;
  epic-done)
    x="$(made epic add X)"
    y="$(made epic add Y)"
    "$bin" epic move "$x" active >/dev/null
    set -- epic "done" "$x" --activate "$y" --note shipped ;;
  anchor)
    x="$(made epic add E --anchor 2027-01-10)"
    for k in 1 2 3 4 5; do
      y="$(made add "f$k" -r o/r -e "$x" --due "2027-01-0$k")"
      "$bin" set "$y" --follows "$x" >/dev/null
    done
    set -- epic set "$x" --anchor 2027-01-20 --yes ;;
  upgrade)
    # The board a v13 furrow wrote, and its tasks once more, under other ids,
    # as the archive: each is a store with a version of its own.
    for part in tasks epics bodies meta.json; do
      rm -rf "$board/${part:?}"
      cp -R "$v13/$part" "$board/$part"
    done
    mkdir -p "$board/archive/tasks" "$board/archive/bodies"
    cp "$v13/meta.json" "$board/archive/meta.json"
    for f in "$v13"/tasks/t-frzn*.json "$v13"/bodies/t-frzn*.md; do
      to="$board/archive/${f#"$v13/"}"
      sed 's/t-frzn/t-arcv/g' "$f" >"$(echo "$to" | sed 's/t-frzn/t-arcv/')"
    done
    set -- upgrade --yes ;;
  *) echo "✖ unknown case '$case' — $usage" >&2; exit 2 ;;
esac
cp -R "$board" "$work/keep"
# The ids and the times of the fixture. The runs start in a later second, so a
# time they write is not among them.
known="$(find "$work/keep" -name '*.json' -exec grep -ohE '"([te]-[0-9a-z]+|[0-9-]+T[0-9:]+Z)"' {} + | tr -d '"' | sort -u | tr '\n' ' ')"
sleep 1
# Only what differs is written: a sandboxed session took 0.3 s to copy the board.
restore() { rsync -rc --delete "$work/keep/" "$board/"; }
now_ms() { perl -MTime::HiRes=time -e 'printf "%d", time * 1000'; }
recorded() { if [ -e "$board/.local/unfinished-write" ]; then echo 1; else echo 0; fi; }

# masked: stdin with the times and the ids that are not the fixture's masked: a
# shard the command has stamped still differs from one it has not. Sorted after
# the masking, so that two boards whose new ids differ compare equal.
#
# The stamp that opens a body record (`epic move`, `epic done`: "2026-12-25
# 22:00 someday → active — shipped") keeps only the minute, so a run in the
# fixture's minute writes the fixture's text: it is masked on every line, the
# fixture's too. The record's file, line number and the rest of its line
# still compare. Unmasked, every round was WRONG when the unstopped run and
# the rounds fell in two minutes.
masked() {
  awk -v known=" $known" '
    {
      # "<file>.md:<n>: " and the 17 characters of "YYYY-MM-DD hh:mm ".
      if (match($0, /^[^:]*\.md:[0-9]+: [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9] /))
        $0 = substr($0, 1, RLENGTH - 17) "STAMP " substr($0, RLENGTH + 1)
      out = ""
      while (match($0, /[te]-[0-9a-z]+|[0-9-]+T[0-9:]+Z/)) {
        word = substr($0, RSTART, RLENGTH)
        out = out substr($0, 1, RSTART - 1) (index(known, " " word " ") ? word : "NEW")
        $0 = substr($0, RSTART + RLENGTH)
      }
      print out $0
    }' | sort
}
# snapshot: every file of the board and its numbered lines, one per line.
snapshot() {
  (
    cd "$board"
    find . -path ./.local -prune -o -type f ! -name '.tmp-*' -print >"$work/files"
    cat "$work/files"
    xargs awk '{ print FILENAME ":" FNR ": " $0 }' <"$work/files"
  ) | masked
}
# linted: what lint says. The mask hides a body and a shard whose new ids do not
# match, and lint reports the two.
linted() { { "$bin" lint 2>&1 || true; } | masked; }

snapshot >"$work/before"
: >"$work/times"
for run in 1 2 3; do
  restore
  start="$(now_ms)"
  if ! "$bin" "$@" >/dev/null 2>"$work/err"; then
    echo "✖ the unstopped run of '$case' failed:" >&2
    cat "$work/err" >&2
    exit 1
  fi
  echo $(($(now_ms) - start)) >>"$work/times"
  snapshot >"$work/unstopped$run"
  if ! cmp -s "$work/unstopped1" "$work/unstopped$run"; then
    echo "✖ two unstopped runs of '$case' leave different boards, so there is nothing to compare a stopped one with:" >&2
    diff "$work/unstopped1" "$work/unstopped$run" >&2 || true
    exit 1
  fi
done
mv "$work/unstopped1" "$work/want"
{ cat "$work/want"; linted; } >"$work/want-linted"
first=5
took="$(sort -n "$work/times" | sed -n 2p)"
last=$((took + took / 10 + first))

untouched=0 half=0 complete=0 records=0 finished=0 inside=0 told=0 wrong=0
i=0
while [ "$i" -lt "$rounds" ]; do
  ms=$((first + i * (last - first + 1) / rounds))
  i=$((i + 1))
  restore
  "$bin" "$@" >/dev/null 2>&1 &
  pid=$!
  sleep "$((ms / 1000)).$(printf %03d $((ms % 1000)))"
  { kill -9 "$pid"; wait "$pid"; } 2>/dev/null || true

  snapshot >"$work/after"
  record="$(recorded)"
  records=$((records + record))
  if cmp -s "$work/after" "$work/want"; then
    complete=$((complete + 1))
    if [ "$record" = 0 ]; then
      finished=$((finished + 1))
      continue
    fi
    inside=$((inside + 1))
  elif cmp -s "$work/after" "$work/before"; then
    untouched=$((untouched + 1))
  else
    half=$((half + 1))
    inside=$((inside + 1))
  fi

  rc=0
  "$bin" "$@" >/dev/null 2>"$work/err" || rc=$?
  if grep -q "stopped before it finished" "$work/err"; then told=$((told + 1)); fi
  { snapshot; linted; } >"$work/final"
  if [ "$rc" != 0 ] || [ "$(recorded)" != 0 ] || ! cmp -s "$work/final" "$work/want-linted"; then
    wrong=$((wrong + 1))
    if [ "$wrong" = 1 ]; then
      echo "the first wrong round: killed after $ms ms; the second run exited $rc, record left: $(recorded)"
      cat "$work/err"
      echo "an unstopped run (<) and the second run (>):"
      diff "$work/want-linted" "$work/final" | cut -c1-200 | head -30 || true
    fi
  fi
done

echo "case=$case rounds=$rounds delays=$first..${last}ms"
echo "  after the kill: untouched $untouched, half-written $half, complete $complete; the record was left $records times"
echo "  finished before the kill, not run again: $finished; the second run said it undid a stopped write: $told"
echo "  WRONG after the second run: $wrong"
if [ "$wrong" -gt 0 ]; then
  exit 1
fi
if [ "$inside" = 0 ]; then
  echo "✖ no kill landed between two files of the write, so this shows nothing — run it with more rounds" >&2
  exit 1
fi
