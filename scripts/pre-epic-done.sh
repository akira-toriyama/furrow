#!/bin/sh
# pre-epic-done.sh <epic-id> — before an epic of furrow closes, ask whether the
# worked example has fallen behind furrow, and if it has, hold the close until
# the epic carries a task that brings the example up to date.
#
# Why: akira-toriyama/furrow-usage-example is documentation. The README links
# it as the board to read before writing one, and a board left at an older
# minor or major stops showing what furrow does now — after a major it is
# read-only for the reader who follows the link (user instruction 2026-12-11,
# projects t-eqv9). glyph holds its own examples the same way, with a script
# of the same name.
#
# Who runs it: claude-epic-guard (dotfiles), when a Claude Code session runs
# `furrow epic done <epic>`, or `furrow epic move <epic>... <lane>` to a closed
# lane, on the board and the epic's repos include a clone that holds this file.
# A human can run it by hand; it reads the board furrow resolves from where it
# is run.
#
# The decision reads the epic E and its refresh tasks — the members that carry
# BOTH the label examples-refresh and the repo of the example — so it can never
# loop, and another repo's refresh never answers for this one:
#   1. E has a refresh task in done or bin -> pass. bin is the human's ruling
#      that this close refreshes nothing (claude-epic-guard asks the human
#      before any move into bin).
#   2. E has a refresh task in any other lane -> hold: finish it.
#   3. Otherwise compare furrow's releases with the last refresh: the latest
#      `closed` of a done refresh task on the board, hot or archived. A
#      published vX.Y.0 (a minor or a major; patches never count) after that
#      time holds the close and prints the `furrow add` that makes the task.
#      Nothing newer passes.
# So an epic is asked for at most one refresh, and only when furrow shipped a
# minor or a major since the last one.
#
# An epic that does not belong to akira-toriyama/furrow passes untouched. That
# is `member_repos`, the repos of all its tasks: `repos` leaves out the done
# ones, and an epic about to close has little else.
#
# What a refresh checks, in a clone of the example with the new release's
# binary (record what each step found in the task; each change is a pull
# request of the example, written by the example's own CLAUDE.md):
#   a. The layout: `furrow board` says the board is writable. When the
#      release raised the layout, `furrow upgrade`, then `furrow sync`
#      (`furrow upgrade --help` gives the order of a flag day).
#   b. `.furrow/config.toml` against the template the new `furrow init`
#      writes: `furrow lint` names a key the release dropped (config-clamp).
#   c. `sh seed/rebuild.sh` runs to its end, and `furrow lint` on the board it
#      rebuilt exits 0.
#   d. Every command CLAUDE.md, README.md, seed/README.md and the rules of
#      docs/drills.md teach, run as written. The drill logs under
#      docs/drills/runs/ are history and stay as they were recorded.
#   e. A change a user sees in the new release that the board does not show
#      yet: add it as board content when the dinner's plan can carry it. The
#      board holds only the restaurant.
#
# Fail-open: a missing furrow, gh or jq, an epic furrow cannot show, a read
# whose JSON has another shape than this script was written for, a board with
# no done refresh task to start from, or a release list gh cannot read ->
# exit 0 with one line on stderr. A broken check must not look like a verdict.
#
# Exit: 0 pass, 1 hold (stdout says why and what to run), 2 no epic id given.
# The FURROW and GH variables name the binaries, for the guard that runs this
# against a built furrow (scripts/check-pre-epic-done.sh).
set -u

EPIC="${1:-}"
if [ -z "$EPIC" ]; then
  echo "usage: sh scripts/pre-epic-done.sh <epic-id>" >&2
  exit 2
fi
FURROW="${FURROW:-furrow}"
GH="${GH:-gh}"
LABEL=examples-refresh
REPO=akira-toriyama/furrow
EXAMPLE=akira-toriyama/furrow-usage-example

skip() {
  echo "pre-epic-done: $1 — the worked example was not checked; the close goes ahead" >&2
  exit 0
}

command -v jq >/dev/null 2>&1 || skip "jq is not installed"
command -v "$FURROW" >/dev/null 2>&1 || skip "furrow is not on PATH"

epic=$("$FURROW" epic show "$EPIC" --json --no-body 2>/dev/null) || skip "furrow epic show $EPIC failed"
ours=$(printf '%s' "$epic" | jq -r --arg r "$REPO" '(.member_repos // []) | index($r) != null' 2>/dev/null) || skip "furrow epic show $EPIC printed no JSON object"
[ "$ours" = true ] || exit 0

# 1 and 2: a refresh task already in the epic. A member with no lane is a read
# this script does not understand (the key was `status` before furrow v11), and
# must not be taken for an open task.
member=$(printf '%s' "$epic" | jq -r --arg l "$LABEL" --arg x "$EXAMPLE" '
  [(.tasks // [])[] | select(((.labels // []) | index($l) != null) and ((.repos // []) | index($x) != null))] as $r
  | if ($r | any((.lane | type) != "string")) then error("a member has no lane")
    elif ($r | any(.lane == "done" or .lane == "bin")) then "settled"
    elif ($r | length) > 0 then ($r | map(.id + " (" + .lane + ")") | join(", "))
    else "" end' 2>/dev/null) || skip "the members of $EPIC could not be read"
case $member in
  settled) exit 0 ;;
  "") ;;
  *)
    echo "$EPIC holds the refresh of $EXAMPLE, $member: finish it (the header of scripts/pre-epic-done.sh lists what a refresh checks), or move it to bin if this close refreshes nothing, then close $EPIC."
    exit 1
    ;;
esac

# 3: the last refresh, then furrow's minors and majors after it. -r names the
# example, so the read does not depend on the repo scope of the directory this
# runs in.
hot=$("$FURROW" ls -l "$LABEL" -r "$EXAMPLE" --lane done --json 2>/dev/null) || skip "furrow ls could not list the done $LABEL tasks"
archived=$("$FURROW" ls -l "$LABEL" -r "$EXAMPLE" --lane done --json --archived 2>/dev/null) || skip "furrow ls --archived could not list the done $LABEL tasks"
since=$(printf '%s\n%s\n' "$hot" "$archived" | jq -rs '[.[][] | .closed // empty] | max // empty' 2>/dev/null) || skip "the done $LABEL tasks could not be read"
[ -n "$since" ] || skip "no done $LABEL task of $EXAMPLE on the board to measure from"

command -v "$GH" >/dev/null 2>&1 || skip "gh is not on PATH"
releases=$("$GH" api "repos/$REPO/releases?per_page=100" 2>/dev/null) || skip "gh could not list the releases of $REPO"
behind=$(printf '%s' "$releases" | jq -r --arg since "$since" '
  [.[] | select((.draft | not) and (.prerelease | not)
                and (.tag_name | test("^v[0-9]+\\.[0-9]+\\.0$"))
                and (.published_at // "") > $since)
   | .tag_name] | join(", ")' 2>/dev/null) || skip "the release list of $REPO could not be read"
[ -n "$behind" ] || exit 0

cat <<EOF
$EXAMPLE was last refreshed at $since, and furrow has published $behind since then.
Add the refresh to $EPIC, carry it out (the header of scripts/pre-epic-done.sh lists what it checks), then close $EPIC:
  furrow add "Refresh furrow-usage-example for furrow $behind" -e $EPIC -l $LABEL -r $EXAMPLE --lane ready
If this close should refresh nothing, move that task to bin instead (the human decides).
EOF
exit 1
