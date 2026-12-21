#!/bin/sh
# check-docs-budget.sh — a word cap for each prose doc in the table below. The
# docs regrew twice (54.8k words -> 26.4k when e-anwr reduced them, back to
# 32.4k by fee8188): each feature PR wrote its contract into the command's
# --help AND a doc paragraph. A cap turns that growth into a decision — move the
# detail into the command's --help and point at it, or raise the cap HERE in the
# same change and say why in the commit. README.md has no cap: what belongs in it
# is decided by its reader (CLAUDE.md, "Conventions"), not by a count. Pure text,
# no binary needed; called by scripts/check.sh and by CI (build.yml).
set -eu
cd "$(dirname "$0")/.."

status=0
while read -r file cap; do
  words="$(wc -w <"$file" | tr -d ' ')"
  if [ "$words" -gt "$cap" ]; then
    echo "✖ $file has $words words, over its budget of $cap: move command detail into that command's --help and point at it, or raise the cap in scripts/check-docs-budget.sh with a reason" >&2
    status=1
  fi
done <<'BUDGET'
docs/architecture.md 4800
docs/glossary.md 3300
docs/non-goals.md 2970
docs/scheduling.md 1150
CLAUDE.md 1800
BUDGET

if [ "$status" -eq 0 ]; then
  echo "ok — each capped doc is within its word budget"
fi
exit "$status"
