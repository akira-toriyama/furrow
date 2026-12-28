#!/bin/sh
# check-live.sh — every guard that interrogates a BUILT furrow binary: the
# schema drift diffs (task, meta, epic, and one per read), the two
# config-template drift diffs, README parity, the generated command table, the
# docs command-list and vocabulary guards, the cap on each --help, the
# sync-task-lane pre-flight, Apply and publish steps, scripts/pre-epic-done.sh,
# and the CLI smoke. ONE list, called by BOTH scripts/check.sh and CI
# (build.yml), so the two can never disagree about what
# "the guard set" is — they used to be hand-copied twins, and the copies had
# already drifted twice: CI diffed only 3 of the 4 schemas (epic drift shipped
# green), and CI's smoke had lost the next/done leg and the two 2026-07-13
# invariants (fresh init lands writable; upgrade is a no-op on it).
#
# Usage: FURROW_BIN=/path/to/furrow sh scripts/check-live.sh
set -eu
cd "$(dirname "$0")/.."

BIN="${FURROW_BIN:?set FURROW_BIN to the built furrow binary}"

# Every mktemp dir below is removed on exit, whichever guard ends the run; they
# used to pile up under $TMPDIR, one set per run.
schemas="" tmp="" gtmp="" ctmp="" sb=""
trap 'rm -rf "$schemas" "$tmp" "$gtmp" "$ctmp" "$sb"' EXIT

# NB: run each `diff` as a bare command (not `diff … && echo`). Under `set -e`,
# a command on the LEFT of `&&` is exempt from errexit, so `diff … && echo`
# would SWALLOW a real drift and exit 0. A standalone `diff` aborts on drift
# and prints the offending diff; the confirmation echo only runs when it
# matched.
echo "→ schema drift guard"
# Through files, not a pipe into `diff … -`: Apple's diff copies a piped operand
# to a temp file in /tmp whatever $TMPDIR says, which a sandboxed session may
# not write.
schemas="$(mktemp -d "${TMPDIR:-/tmp}/check-live.XXXXXX")"
"$BIN" schema task > "$schemas/task.json"
diff -u docs/schema/furrow.task.v2.json "$schemas/task.json"
echo "  task schema matches docs/schema/furrow.task.v2.json"
"$BIN" schema meta > "$schemas/meta.json"
diff -u docs/schema/furrow.meta.v2.json "$schemas/meta.json"
echo "  meta schema matches docs/schema/furrow.meta.v2.json"
"$BIN" schema epic > "$schemas/epic.json"
diff -u docs/schema/furrow.epic.v2.json "$schemas/epic.json"
echo "  epic schema matches docs/schema/furrow.epic.v2.json"

# The reads' schemas hold the lanes of the board they are printed on, so they are
# printed on a new one: this repo has no board, and what is found from here is
# another board on every machine. The directory is compared whole, so a file that
# no read has any more is drift too.
( cd "$schemas"
  export XDG_CONFIG_HOME="$schemas/xdg"
  "$BIN" init board >/dev/null
  mkdir read
  "$BIN" vocab schemas > names
  while read -r name; do
    case "$name" in task | meta | epic) continue ;; esac
    file="$(printf '%s\n' "$name" | sed 's/ --/-/g; s/ /-/g').json"
    # $name is a command line: `epic ls`, `ls --tree`.
    # shellcheck disable=SC2086
    FURROW_DIR="$schemas/board/.furrow" "$BIN" schema $name > "read/$file"
  done < names
)
if ! diff -ru docs/schema/read "$schemas/read"; then
  echo "✖ docs/schema/read/ is not what the reads print: go test ./internal/cli -run TestReadSchemasMatchTheCommittedCopies -update-schemas" >&2
  exit 1
fi
echo "  the $(ls docs/schema/read | wc -l | tr -d ' ') read schemas match docs/schema/read/"

echo "→ config template drift guard"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/check-live.XXXXXX")"
# The same isolation as the smoke below: init reads the user config (a
# [[board]] whose scope encloses $TMPDIR would redirect it), which does not
# belong in a template diff. TZ is fixed because init adds the machine's zone to
# the template: that line, once, is the one difference allowed.
( cd "$tmp"
  export XDG_CONFIG_HOME="$tmp/xdg"
  TZ=Asia/Tokyo "$BIN" init >/dev/null
)
zone='timezone = "Asia/Tokyo"'
if [ "$(grep -c -x -F "$zone" "$tmp/.furrow/config.toml")" != 1 ]; then
  echo "✖ init under TZ=Asia/Tokyo must write the line '$zone' once" >&2
  exit 1
fi
grep -v -x -F "$zone" "$tmp/.furrow/config.toml" > "$tmp/config.toml"
diff -u config.toml "$tmp/config.toml"
echo "  config.toml matches init template, the machine's timezone line apart"

echo "→ global config template drift guard"
gtmp="$(mktemp -d "${TMPDIR:-/tmp}/check-live.XXXXXX")"
# Run from a dir with no enclosing .furrow so `config init` derives nothing and
# writes the placeholder template; XDG_CONFIG_HOME isolates where it lands.
( cd "$gtmp"
  export XDG_CONFIG_HOME="$gtmp/xdg"
  "$BIN" config init >/dev/null
)
diff -u config.global.toml "$gtmp/xdg/furrow/config.toml"
echo "  config.global.toml matches config-init placeholder template"

echo "→ README pin + schema-version guard"
sh scripts/check-readme-parity.sh

# The command table between the README's commands:begin/end markers is
# GENERATED from the cobra tree (`furrow commands`, spliced by
# scripts/gen-command-table.sh). Hand-kept lists kept losing commands (the
# audit found four missing), so the block must equal a fresh run byte-for-byte.
echo "→ README command-table drift guard"
ctmp="$(mktemp -d "${TMPDIR:-/tmp}/check-live.XXXXXX")"
"$BIN" commands > "$ctmp/want.md"
awk '/<!-- commands:begin/{f=1;next} /<!-- commands:end/{f=0} f' README.md > "$ctmp/got.md"
diff -u "$ctmp/want.md" "$ctmp/got.md"
echo "  command table matches the binary (README.md; regen: scripts/gen-command-table.sh)"

# docs/architecture.md keeps its OWN hand-written command list (not the generated
# table), which had no guard and silently lost commands. Assert it names every
# top-level command the binary registers.
echo "→ docs command-list drift guard"
FURROW_BIN="$BIN" sh scripts/check-docs-commands.sh

# The generalization of the guard above, over every closed vocabulary rather than
# just the commands: each claimed prose region must name every member the owning
# registry has (`complete`), or — for a region that lists examples only — must
# name none that has ceased to exist (`subset`). It self-tests first: the first
# version printed a real failure and then exited 0, so it now plants drift in a
# fixture, in both directions, and requires itself to catch that before believing
# a green run on the real docs.
echo "→ docs vocabulary drift guard"
FURROW_BIN="$BIN" sh scripts/check-docs-vocab.sh

echo "→ help size-budget guard"
FURROW_BIN="$BIN" sh scripts/check-help-budget.sh

echo "→ sync-task-lane pre-flight and Apply step guard (the steps' own scripts under bash -e)"
FURROW_BIN="$BIN" sh scripts/check-apply-step.sh

echo "→ sync-task-lane publish step guard (two jobs moving one task, the steps' own scripts)"
FURROW_BIN="$BIN" sh scripts/check-publish-step.sh

echo "→ pre-epic-done guard (the worked example's refresh rule, against this binary's reads)"
FURROW_BIN="$BIN" sh scripts/check-pre-epic-done.sh

echo "→ smoke: version / init / add / ls --json / next / apply / done / lint / board / upgrade / config init / doctor"
"$BIN" version >/dev/null
sb="$(mktemp -d "${TMPDIR:-/tmp}/check-live.XXXXXX")"
( cd "$sb"
  export XDG_CONFIG_HOME="$sb/xdg"   # isolate from the dev's real ~/.config/furrow
  "$BIN" init >/dev/null
  id="$("$BIN" --json add "smoke" --lane ready | sed -n 's/.*"id": "\([^"]*\)".*/\1/p' | head -1)"
  "$BIN" ls --json | grep -q '"smoke"'
  "$BIN" next --json | grep -q '"smoke"'
  # A failure can print a note first; its envelope is still the last line, whole.
  err="$(printf 'SetLane-task: %s backlog\nSetLane-task: t-none done\n' "$id" | "$BIN" apply --on open 2>&1 >/dev/null)" || true
  printf '%s\n' "$err" | head -n 1 | grep -q '^note: '
  printf '%s\n' "$err" | tail -n 1 | jq -e '.error.kind == "apply-failed"' >/dev/null
  "$BIN" done "$id" >/dev/null
  "$BIN" lint
  # A fresh init must land WRITABLE under the strict write gate (it is the one
  # place Save may stamp meta.json), and upgrade must be a clean no-op on it.
  "$BIN" board --json | grep -q '"writable": true'
  "$BIN" upgrade --json | grep -q '"pending": false'
  "$BIN" config init >/dev/null
  "$BIN" doctor --json | jq -r .config | grep -q "furrow/config.toml"
)
echo "ok — live checks passed (schemas, templates, docs, smoke)"
