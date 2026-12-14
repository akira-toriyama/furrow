#!/bin/sh
# check-publish-step.sh — runs sync-task-status.yml's "Apply SetStatus-task
# directives" and "Commit and push status changes" step scripts, byte for
# byte, the way the runner starts them (`bash -e`), as two jobs writing one
# scratch tracker: two clones of one bare remote, a BUILT furrow.
#
# The two jobs are two PRs that name the same task and merge seconds apart.
# Each job applies its footer to the checkout it made, and the later push
# stops on the task's `status`: `furrow sync` aborts with the terminal
# sync-conflict, since it cannot know which side is right. The publish step
# can, and applies the PR's directives again on the other job's board. Before
# it did, the later job failed and the task kept the lane of whichever job
# pushed first (t-1c29). So this holds:
#   - both jobs succeed, in either push order and when they run at once;
#   - the task's lane does not depend on that order when one footer names a
#     terminal lane (a merge never reopens a terminal task), and both PRs are
#     in its body;
#   - two closes of one repeating task leave one next occurrence;
#   - a conflict that returns every round ends as a lost write after three
#     rounds, and a failure that is not a conflict is not applied again.
# Between two non-terminal targets, or two terminal ones, the footer applied
# last stays: that is `furrow apply`'s rule, not this step's, and is not held
# here.
#
# Usage: FURROW_BIN=/path/to/furrow sh scripts/check-publish-step.sh
set -eu
cd "$(dirname "$0")/.."

BIN="${FURROW_BIN:?set FURROW_BIN to the built furrow binary}"
wf=.github/workflows/sync-task-status.yml

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin" "$work/real"
case "$BIN" in
  /*) ;;
  *) BIN="$(pwd)/$BIN" ;;
esac
ln -s "$BIN" "$work/real/furrow"

# The same isolation as check-apply-step.sh, plus git's: the steps commit and
# push, and a developer's global config (a signing key, hooks, a default
# branch) is not the runner's.
export XDG_CONFIG_HOME="$work/xdg"
unset CLAUDECODE
export GIT_CONFIG_GLOBAL="$work/gitconfig" GIT_CONFIG_NOSYSTEM=1
git config --global user.name "check-publish-step"
git config --global user.email "check-publish-step@example.invalid"
git config --global init.defaultBranch main

# The furrow the steps find on PATH. It is the built binary, except that a
# scenario may leave an executable $work/before-sync: it then runs before each
# `furrow sync`, in the gap between a job's commit and its push where another
# job's write lands on a runner.
cat > "$work/bin/furrow" <<EOF
#!/bin/sh
if [ "\${1:-}" = sync ] && [ -x "$work/before-sync" ]; then
  "$work/before-sync" >/dev/null 2>&1
fi
exec "$work/real/furrow" "\$@"
EOF
chmod +x "$work/bin/furrow"
furrow() { "$work/real/furrow" "$@"; }

# $1 = step name, $2 = file. The step's `run: |` block scalar: every line under
# it, down to the first non-blank line indented less than the block. Exit 3
# when the step names a `shell:` (see check-apply-step.sh).
extract_step() {
  rc=0
  awk -v name="$1" '
    $0 == "      - name: " name { step = 1; next }
    step && /^      - / { exit }
    step && /^        shell:/ { shell = 1 }
    step && /^        run: \|$/ { run = 1; next }
    run && !/^          / && !/^[[:space:]]*$/ { run = 0 }
    run { sub(/^          /, ""); print }
    END { exit shell ? 3 : 0 }
  ' "$wf" > "$2" || rc=$?
  if [ "$rc" -eq 3 ]; then
    echo "✖ the \"$1\" step in $wf now sets shell: — this guard runs its script as \`bash -e\`, the runner's default; run it the way the step declares" >&2
    exit 1
  fi
  grep -q 'furrow' "$2" || {
    echo "✖ could not extract the \"$1\" step's run block from $wf — the step was renamed or reshaped; update this guard" >&2
    exit 1
  }
}
extract_step "Apply SetStatus-task directives" "$work/apply.sh"
extract_step "Commit and push status changes" "$work/publish.sh"
if grep -qE '^(    )?defaults:' "$wf"; then
  echo "✖ $wf now carries a defaults: block, which can replace the shell the steps start in — this guard assumes the runner's default, \`bash -e\`" >&2
  exit 1
fi

# The publish step applies again with its own copy of the Apply step's call.
# The two must stay one call: a flag on one alone gives the second round other
# rules than the first.
call() { grep -A1 'furrow apply --on' "$1" | sed 's/^ *//; s/ > .*//'; }
[ -n "$(call "$work/apply.sh")" ] && [ "$(call "$work/apply.sh")" = "$(call "$work/publish.sh")" ] || {
  echo "✖ the publish step's \`furrow apply\` is no longer the Apply step's call:" >&2
  echo "  apply:   $(call "$work/apply.sh" | tr '\n' ' ')" >&2
  echo "  publish: $(call "$work/publish.sh" | tr '\n' ' ')" >&2
  exit 1
}

# A fresh tracker, in a directory of its own ($t) that also takes the jobs'
# checkouts: a bare remote whose main holds a board.
n=0
t="$work"
new_tracker() {
  n=$((n + 1))
  t="$work/t$n"
  mkdir "$t"
  git init -q --bare "$t/remote.git"
  git clone -q "$t/remote.git" "$t/seed" 2>/dev/null
  ( cd "$t/seed" && furrow init >/dev/null && furrow config set due.timezone UTC >/dev/null )
}
# $1.. = `furrow add` arguments, run in the seed. Sets $id.
seed_task() {
  ( cd "$t/seed" && furrow --json add "$@" > "$t/add.json" 2>/dev/null )
  id="$(sed -n 's/.*"id": "\([^"]*\)".*/\1/p' "$t/add.json" | head -1)"
  [ -n "$id" ] || { echo "✖ could not read the scratch task's id" >&2; cat "$t/add.json" >&2; exit 1; }
}
publish_seed() {
  ( cd "$t/seed" && git add -A && git commit -q -m seed && git push -q origin HEAD:main )
}

# One job's checkout, as actions/checkout leaves it: a clone on main. $1 = name.
checkout() {
  git clone -q "$t/remote.git" "$t/$1"
  mkdir "$t/$1.rt"
  : > "$t/$1.out"
  : > "$t/$1.log"
}
# $1 = job, $2 = step script, $3 = PR body, $4 = ref. The step's exit code.
step() {
  ( cd "$t/$1"
    PATH="$work/bin:$PATH" PR_BODY="$3" REF="$4" MODE=merge OPEN_LANE=in-progress \
      RUNNER_TEMP="$t/$1.rt" GITHUB_OUTPUT="$t/$1.out" bash -e "$2"
  ) >> "$t/$1.log" 2>&1
}
apply() { step "$1" "$work/apply.sh" "$2" "$3"; }
publish() { step "$1" "$work/publish.sh" "" "$2"; }

die() {
  echo "✖ $1" >&2
  for j in A B; do
    [ -f "$t/$j.log" ] || continue
    echo "--- job $j log ---" >&2
    cat "$t/$j.log" >&2
    echo "--- job $j GITHUB_OUTPUT ---" >&2
    cat "$t/$j.out" >&2
  done
  exit 1
}

# The tracker as the next reader finds it.
final() { git clone -q "$t/remote.git" "$t/final"; }
lane() { sed -n 's/.*"status": "\([^"]*\)".*/\1/p' "$t/final/.furrow/tasks/$1.json"; }
# $1 = what ran, for the message.
want_done_with_both_refs() {
  final
  [ "$(lane "$id")" = "done" ] || die "$1: the task ended in $(lane "$id"), not done — a \`done\` footer and a \`backlog\` footer must end in done whichever job pushes first"
  for ref in guard-a#1 guard-b#2; do
    grep -qF "\`$ref\` merged" "$t/final/.furrow/bodies/$id.md" || die "$1: the task's body does not name $ref"
  done
}

# 1 and 2: the measured shape, one push order then the other. Both jobs apply
# before either publishes, so the second push always meets the conflict.
for first in A B; do
  second=B
  [ "$first" = A ] || second=A
  new_tracker
  seed_task "two PRs, one task" -s in-progress
  publish_seed
  checkout A
  checkout B
  apply A "SetStatus-task: $id done" "guard-a#1" || die "job A's Apply step failed"
  apply B "SetStatus-task: $id backlog" "guard-b#2" || die "job B's Apply step failed"
  for j in "$first" "$second"; do
    ref="guard-a#1"
    [ "$j" = A ] || ref="guard-b#2"
    rc=0
    publish "$j" "$ref" || rc=$?
    [ "$rc" -eq 0 ] || die "job $j's publish step exited $rc when job $first pushed first — the later job must apply its directives again, not lose its write"
  done
  grep -q 'kind=sync-conflict' "$t/$second.log" || die "job $second pushed second and met no sync-conflict — this guard no longer builds the race it holds"
  want_done_with_both_refs "job $first pushed first"
done

# 3: the two jobs whole, at once. Whichever interleaving the machine gives,
# both succeed and the lane is the same.
new_tracker
seed_task "two PRs at once" -s in-progress
publish_seed
checkout A
checkout B
( apply A "SetStatus-task: $id done" "guard-a#1" && publish A "guard-a#1" ) &
pid_a=$!
( apply B "SetStatus-task: $id backlog" "guard-b#2" && publish B "guard-b#2" ) &
pid_b=$!
rc_a=0
rc_b=0
wait "$pid_a" || rc_a=$?
wait "$pid_b" || rc_b=$?
[ "$rc_a" -eq 0 ] && [ "$rc_b" -eq 0 ] || die "two jobs at once: job A exited $rc_a and job B exited $rc_b — both must succeed"
want_done_with_both_refs "two jobs at once"

# 4: two closes of one repeating task. Each job's close creates the next
# occurrence under an id of its own, which `furrow sync` refuses before the
# rebase as a forked series. The second job's round applies to a task that
# is already closed, so its own occurrence is never published.
new_tracker
seed_task "weekly chore" -s in-progress --due +7d --repeat weekly
publish_seed
checkout A
checkout B
apply A "SetStatus-task: $id done" "guard-a#1" || die "job A's Apply step failed"
apply B "SetStatus-task: $id done" "guard-b#2" || die "job B's Apply step failed"
publish A "guard-a#1" || die "job A's publish step failed on a repeating task"
rc=0
publish B "guard-b#2" || rc=$?
[ "$rc" -eq 0 ] || die "two closes of a repeating task: job B's publish step exited $rc"
grep -q 'kind=sync-conflict' "$t/B.log" || die "two closes of a repeating task met no sync-conflict — this guard no longer builds the fork it holds"
final
[ "$(lane "$id")" = "done" ] || die "two closes of a repeating task: the task ended in $(lane "$id")"
count="$(find "$t/final/.furrow/tasks" -name '*.json' | wc -l | tr -d ' ')"
[ "$count" -eq 2 ] || die "two closes of a repeating task left $count tasks, not 2 (the closed one and one next occurrence)"

# 5: a conflict that returns every round. Before each sync of job A another
# writer moves the task again, so no round can publish; the step gives up
# after three and reports the write lost, as it did after one.
new_tracker
seed_task "contended" -s ready
publish_seed
checkout A
git clone -q "$t/remote.git" "$t/other"
cat > "$work/before-sync" <<EOF
#!/bin/sh
cd "$t/other" || exit 1
git pull -q --rebase origin main
to=backlog
grep -q '"status": "backlog"' ".furrow/tasks/$id.json" && to=ready
"$work/real/furrow" move "$id" "\$to"
git add -A
git commit -q -m "another writer"
git push -q origin HEAD:main
EOF
chmod +x "$work/before-sync"
apply A "SetStatus-task: $id in-progress" "guard-a#1" || die "job A's Apply step failed"
rc=0
publish A "guard-a#1" || rc=$?
rm -f "$work/before-sync"
[ "$rc" -eq 1 ] || die "a conflict that returns every round: the publish step exited $rc, not 1"
rounds="$(grep -c 'kind=sync-conflict' "$t/A.log" || true)"
[ "$rounds" -eq 3 ] || die "a conflict that returns every round was tried $rounds times, not 3"
grep -qx 'outcome=lost' "$t/A.out" || die "a write lost after three rounds was not reported as outcome=lost"
grep -qx 'error_kind=sync-conflict' "$t/A.out" || die "a write lost after three rounds does not carry error_kind=sync-conflict"
grep -q "^paths=.*tasks/$id.json" "$t/A.out" || die "a write lost after three rounds does not name the conflicted shard"

# 6: a terminal failure that is not a conflict. The checkout has lost its
# upstream, which no second round can change: one attempt, reported lost.
new_tracker
seed_task "no upstream" -s ready
publish_seed
checkout A
apply A "SetStatus-task: $id in-progress" "guard-a#1" || die "job A's Apply step failed"
git -C "$t/A" branch -q --unset-upstream
rc=0
publish A "guard-a#1" || rc=$?
[ "$rc" -eq 1 ] || die "a sync with no upstream: the publish step exited $rc, not 1"
tries="$(grep -c 'furrow sync failed' "$t/A.log" || true)"
[ "$tries" -eq 1 ] || die "a sync with no upstream was tried $tries times — only a sync-conflict is applied again"
grep -qx 'outcome=lost' "$t/A.out" || die "a failed publish was not reported as outcome=lost"
grep -qx 'error_kind=sync-no-upstream' "$t/A.out" || die "a failed publish does not carry the sync's error kind"

echo "  two jobs naming one task both publish, in either order and at once; the lane is the terminal footer's; a conflict that returns is lost after three rounds"
