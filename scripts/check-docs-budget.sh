#!/bin/sh
# check-docs-budget.sh — a size cap for each prose doc in the table below. The
# docs regrew twice (54.8k words -> 26.4k when e-anwr reduced them, back to
# 32.4k by fee8188): each feature PR wrote its contract into the command's
# --help AND a doc paragraph. A cap turns that growth into a decision — shorten
# the doc, or raise the cap HERE in the same change and say why in the commit. A
# command's --help is not the place to move the text to: it has a cap of its own
# (check-help-budget.sh). README.md has no cap: what belongs in it is decided by
# its reader (CLAUDE.md, "規約"), not by a count. Pure text, no binary needed;
# called by scripts/check.sh and by CI (build.yml).
#
# The unit is words for the English docs and bytes for CLAUDE.md, which is in
# Japanese: Japanese puts no space between words, so `wc -w` hardly grows with the
# text. Bytes, not characters, because `wc -m` depends on the locale.
set -eu
cd "$(dirname "$0")/.."

status=0
while read -r file cap unit; do
  case "$unit" in
  words) size="$(wc -w <"$file" | tr -d ' ')" ;;
  bytes) size="$(wc -c <"$file" | tr -d ' ')" ;;
  *) echo "✖ $file: unknown unit '$unit' in scripts/check-docs-budget.sh" >&2; exit 1 ;;
  esac
  if [ "$size" -gt "$cap" ]; then
    echo "✖ $file has $size $unit, over its budget of $cap: shorten it, or raise the cap in scripts/check-docs-budget.sh with a reason" >&2
    status=1
  fi
done <<'BUDGET'
docs/architecture.md 4800 words
docs/glossary.md 3300 words
docs/non-goals.md 2970 words
docs/scheduling.md 1150 words
CLAUDE.md 17300 bytes
BUDGET

if [ "$status" -eq 0 ]; then
  echo "ok — each capped doc is within its size budget"
fi
exit "$status"
