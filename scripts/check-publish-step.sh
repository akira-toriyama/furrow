#!/bin/sh
# check-publish-step.sh — runs sync-task-lane.yml's "Apply SetLane-task
# directives" and "Commit and push lane changes" step scripts, byte for
# byte, the way the runner starts them (`bash -e`), as two jobs writing one
# scratch tracker: two clones of one bare remote, a BUILT furrow.
#
# The two jobs are two PRs that name the same task and merge seconds apart.
# Each job applies its footer to the checkout it made, and the later push
# stops on the task's `lane`: `furrow sync` aborts with the terminal
# sync-conflict, since it cannot know which side is right. The publish step
# can, and applies the PR's directives again on the other job's board. Before
# it did, the later job failed and the task kept the lane of whichever job
# pushed first (t-1c29). So this holds:
#   - both jobs succeed, in either push order and when they run at once;
#   - the task's lane does not depend on that order when one footer names a
#     terminal lane (a merge never reopens a terminal task), and both PRs are
#     in its body;
#   - two closes of one repeating task leave one next occurrence;
#   - a directive that fails only in the second round is handed to the
#     comment steps, beside the directives that round did publish, and the
#     report, which can quote the PR body, is neither printed in the log nor
#     handed on as an output, which the `env:` of a later step would print;
#   - a second round that cannot report, a conflict that returns every round
#     (three rounds), and a failure that is not a conflict (one attempt) each
#     end as a lost write.
# Between two non-terminal targets, or two terminal ones, the footer applied
# last stays: that is `furrow apply`'s rule, not this step's, and is not held
# here.
#
# Usage: FURROW_BIN=/path/to/furrow sh scripts/check-publish-step.sh
set -eu
cd "$(dirname "$0")/.."

BIN="${FURROW_BIN:?set FURROW_BIN to the built furrow binary}"
wf=.github/workflows/sync-task-lane.yml

work="$(mktemp -d "${TMPDIR:-/tmp}/check-publish-step.XXXXXX")"
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin" "$work/real"
case "$BIN" in
  /*) ;;
  *) BIN="$(pwd)/$BIN" ;;
esac
ln -s "$BIN" "$work/real/furrow"

# The same isolation as check-apply-step.sh, plus git's, since the steps
# commit and push. A developer's global config (a signing key, hooks) is not
# the runner's. And git exports the repository it runs in to a hook or a
# `rebase -x` command: with those variables left set, every git below would
# write to the repository this guard was started from, not to the scratch one.
export XDG_CONFIG_HOME="$work/xdg"
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY \
  GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE GIT_PREFIX
: > "$work/gitconfig"
export GIT_CONFIG_GLOBAL="$work/gitconfig" GIT_CONFIG_NOSYSTEM=1
# This guard's own commits. No `git config --global`: a git that does not know
# GIT_CONFIG_GLOBAL would write the developer's own file.
gitc() { git -c user.name=check-publish-step -c user.email=check-publish-step@example.invalid "$@"; }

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
extract_step "Apply SetLane-task directives" "$work/apply.sh"
extract_step "Commit and push lane changes" "$work/publish.sh"
if grep -qE '^(    )?defaults:' "$wf"; then
  echo "✖ $wf now carries a defaults: block, which can replace the shell the steps start in — this guard assumes the runner's default, \`bash -e\`" >&2
  exit 1
fi

# The publish step applies again with its own copy of the Apply step's call.
# The two must stay one call: a flag on one alone gives the second round other
# rules than the first. The call is every line from `furrow apply` to the first
# that does not end in a backslash, less the redirections, which differ.
call() {
  awk '
    /furrow apply --on/ { on = 1 }
    on { print; if ($0 !~ /\\$/) exit }
  ' "$1" | tr -s ' \\\n' ' ' | sed 's/ --json .*/ --json/; s/^ //'
}
[ -n "$(call "$work/apply.sh")" ] && [ "$(call "$work/apply.sh")" = "$(call "$work/publish.sh")" ] || {
  echo "✖ the publish step's \`furrow apply\` is no longer the Apply step's call:" >&2
  echo "  apply:   $(call "$work/apply.sh")" >&2
  echo "  publish: $(call "$work/publish.sh")" >&2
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
  git -C "$t/remote.git" symbolic-ref HEAD refs/heads/main
  git clone -q "$t/remote.git" "$t/seed" 2>/dev/null
  git -C "$t/seed" symbolic-ref HEAD refs/heads/main
  ( cd "$t/seed" && furrow init >/dev/null && furrow config set due.timezone UTC >/dev/null )
}
# $1.. = `furrow add` arguments, run in the seed. Sets $id.
seed_task() {
  ( cd "$t/seed" && furrow --json add "$@" > "$t/add.json" 2>/dev/null )
  id="$(sed -n 's/.*"id": "\([^"]*\)".*/\1/p' "$t/add.json" | head -1)"
  [ -n "$id" ] || { echo "✖ could not read the scratch task's id" >&2; cat "$t/add.json" >&2; exit 1; }
}
publish_seed() {
  ( cd "$t/seed" && gitc add -A && gitc commit -q -m seed && gitc push -q origin HEAD:main )
}

# One job's checkout, as actions/checkout leaves it: a clone on main. $1 = name.
checkout() {
  git clone -q "$t/remote.git" "$t/$1"
  mkdir "$t/$1.rt"
  : > "$t/$1.applied"
  : > "$t/$1.published"
  : > "$t/$1.log"
}
# $1 = job, $2 = step script, $3 = the step's GITHUB_OUTPUT, $4 = PR body,
# $5 = ref. The step's exit code.
step() {
  printf '%s' "$4" | jq -Rs '{pull_request: {body: .}}' > "$t/$1.event.json"
  ( cd "$t/$1"
    PATH="$work/bin:$PATH" GITHUB_EVENT_PATH="$t/$1.event.json" REF="$5" MODE=merge OPEN_LANE=in-progress \
      RUNNER_TEMP="$t/$1.rt" GITHUB_OUTPUT="$3" bash -e "$2"
  ) >> "$t/$1.log" 2>&1
}
# The two steps' outputs are kept apart, as `steps.apply.outputs` and
# `steps.publish.outputs` are: $t/<job>.applied and $t/<job>.published.
apply() { step "$1" "$work/apply.sh" "$t/$1.applied" "$2" "$3"; }
publish() { step "$1" "$work/publish.sh" "$t/$1.published" "" "$2"; }

# Another writer, for the scenarios that need one between a job's commit and
# its push: $1 = shell commands, run once in a third clone before the job's
# next `furrow sync` and pushed. `again` as $2 runs them before every sync.
other_writer() {
  [ -d "$t/other" ] || git clone -q "$t/remote.git" "$t/other"
  {
    echo '#!/bin/sh'
    [ "${2:-}" = again ] || echo "rm -f \"$work/before-sync\""
    echo "cd \"$t/other\" || exit 1"
    echo "furrow() { \"$work/real/furrow\" \"\$@\"; }"
    echo "g() { git -c user.name=other -c user.email=other@example.invalid \"\$@\"; }"
    echo "g pull -q --rebase origin main"
    echo "$1"
    echo "g add -A && g commit -q -m 'another writer' && g push -q origin HEAD:main"
  } > "$work/before-sync"
  chmod +x "$work/before-sync"
}

die() {
  echo "✖ $1" >&2
  for j in A B; do
    [ -f "$t/$j.log" ] || continue
    echo "--- job $j log ---" >&2
    cat "$t/$j.log" >&2
    echo "--- job $j Apply step outputs ---" >&2
    cat "$t/$j.applied" >&2
    echo "--- job $j publish step outputs ---" >&2
    cat "$t/$j.published" >&2
    echo "--- job $j report ---" >&2
    cat "$t/$j.rt/apply.json" >&2 || true
  done
  exit 1
}

# The tracker as the next reader finds it.
final() { git clone -q "$t/remote.git" "$t/final"; }
lane() { sed -n 's/.*"lane": "\([^"]*\)".*/\1/p' "$t/final/.furrow/tasks/$1.json"; }
# $1 = what ran, for the message.
want_done_with_both_refs() {
  final
  [ "$(lane "$id")" = "done" ] || die "$1: the task ended in $(lane "$id"), not done — a \`done\` footer and a \`backlog\` footer must end in done whichever job pushes first"
  for ref in guard-a#1 guard-b#2; do
    grep -qF "\`$ref\` merged" "$t/final/.furrow/bodies/$id.md" || die "$1: the task's body does not name $ref"
  done
}
# $1 = job, $2 = what ran, $3 = the error kind the step must report.
want_lost() {
  grep -qx 'outcome=lost' "$t/$1.published" || die "$2: the write was not reported as outcome=lost"
  grep -qx "error_kind=$3" "$t/$1.published" || die "$2: the lost write does not carry error_kind=$3"
}

# 1 and 2: the measured shape, one push order then the other. Both jobs apply
# before either publishes, so the second push always meets the conflict.
for first in A B; do
  second=B
  [ "$first" = A ] || second=A
  new_tracker
  seed_task "two PRs, one task" --lane in-progress
  publish_seed
  checkout A
  checkout B
  apply A "SetLane-task: $id done" "guard-a#1" || die "job A's Apply step failed"
  apply B "SetLane-task: $id backlog" "guard-b#2" || die "job B's Apply step failed"
  for j in "$first" "$second"; do
    ref="guard-a#1"
    [ "$j" = A ] || ref="guard-b#2"
    rc=0
    publish "$j" "$ref" || rc=$?
    [ "$rc" -eq 0 ] || die "job $j's publish step exited $rc when job $first pushed first — the later job must apply its directives again, not lose its write"
  done
  grep -q 'kind=sync-conflict' "$t/$second.log" || die "job $second pushed second and met no sync-conflict — this guard no longer builds the race it holds"
  grep -qx 'code=0' "$t/$second.published" || die "job $second applied its directives again and did not hand on that round's code=0"
  want_done_with_both_refs "job $first pushed first"
done

# 3: the two jobs whole, at once. Whichever interleaving the machine gives,
# both succeed and the lane is the same.
new_tracker
seed_task "two PRs at once" --lane in-progress
publish_seed
checkout A
checkout B
( apply A "SetLane-task: $id done" "guard-a#1" && publish A "guard-a#1" ) &
pid_a=$!
( apply B "SetLane-task: $id backlog" "guard-b#2" && publish B "guard-b#2" ) &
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
seed_task "weekly chore" --lane in-progress --due +7d --repeat weekly
publish_seed
checkout A
checkout B
apply A "SetLane-task: $id done" "guard-a#1" || die "job A's Apply step failed"
apply B "SetLane-task: $id done" "guard-b#2" || die "job B's Apply step failed"
publish A "guard-a#1" || die "job A's publish step failed on a repeating task"
rc=0
publish B "guard-b#2" || rc=$?
[ "$rc" -eq 0 ] || die "two closes of a repeating task: job B's publish step exited $rc"
grep -q 'kind=sync-conflict' "$t/B.log" || die "two closes of a repeating task met no sync-conflict — this guard no longer builds the fork it holds"
final
[ "$(lane "$id")" = "done" ] || die "two closes of a repeating task: the task ended in $(lane "$id")"
count="$(find "$t/final/.furrow/tasks" -name '*.json' | wc -l | tr -d ' ')"
[ "$count" -eq 2 ] || die "two closes of a repeating task left $count tasks, not 2 (the closed one and one next occurrence)"

# 5: a directive that fails only in the second round. Another writer removes
# one of the PR's two tasks. The round that follows publishes the other task
# and must hand the failed directive to the comment steps: the Apply step's
# report, which found both tasks, describes a commit that is gone.
new_tracker
seed_task "removed by another writer" --lane ready
gone="$id"
seed_task "still there" --lane ready
publish_seed
checkout A
apply A "SetLane-task: $gone in-progress
SetLane-task: $id in-progress" "guard-a#1" || die "job A's Apply step failed"
grep -qx 'code=0' "$t/A.applied" || die "a directive failing in the second round: the first round was to succeed, and did not"
other_writer "furrow rm $gone --yes"
rc=0
publish A "guard-a#1" || rc=$?
[ "$rc" -eq 0 ] || die "a directive failing in the second round: the publish step exited $rc — the valid directive beside it must still be published"
grep -q 'kind=sync-conflict' "$t/A.log" || die "a task removed by another writer met no sync-conflict — this guard no longer builds the race it holds"
grep -qx 'code=1' "$t/A.published" || die "a directive that failed in the second round was not handed on as code=1 — only this step's log would say so"
jq -e --arg id "$gone" '.outcomes[] | select(.id == $id and .action == "error")' "$t/A.rt/apply.json" >/dev/null || die "the report the comment step reads does not carry the directive that failed in the second round"
if grep -q '"outcomes"' "$t/A.log" "$t/A.applied" "$t/A.published"; then
  die "a step printed the report in the job's log, or handed it on as an output for a later step's \`env:\` to print — it can quote lines of the PR body, and a public repo's log is public"
fi
final
[ "$(lane "$id")" = "in-progress" ] || die "a directive failing in the second round: the valid directive beside it was not published (the task is in $(lane "$id"))"

# 6: a second round that cannot report. Another writer moves the task and
# leaves a board this furrow cannot read, so `furrow apply` fails with no
# report: nothing can be published, and the write is lost under apply's kind.
new_tracker
seed_task "board raised by another writer" --lane ready
publish_seed
checkout A
apply A "SetLane-task: $id in-progress" "guard-a#1" || die "job A's Apply step failed"
other_writer "furrow move $id backlog
sed 's/\"schema_version\": [0-9]*/\"schema_version\": 999/' .furrow/meta.json > meta.tmp && mv meta.tmp .furrow/meta.json"
rc=0
publish A "guard-a#1" || rc=$?
[ "$rc" -eq 1 ] || die "a second round that cannot report: the publish step exited $rc, not 1"
want_lost A "a second round that cannot report" schema-too-new

# 7: a conflict that returns every round. Before each sync of job A another
# writer moves the task again, so no round can publish; the step gives up
# after three and reports the write lost, as it did after one.
new_tracker
seed_task "contended" --lane ready
publish_seed
checkout A
apply A "SetLane-task: $id in-progress" "guard-a#1" || die "job A's Apply step failed"
other_writer "to=backlog
grep -q '\"lane\": \"backlog\"' .furrow/tasks/$id.json && to=ready
furrow move $id \$to" again
rc=0
publish A "guard-a#1" || rc=$?
rm -f "$work/before-sync"
[ "$rc" -eq 1 ] || die "a conflict that returns every round: the publish step exited $rc, not 1"
rounds="$(grep -c 'kind=sync-conflict' "$t/A.log" || true)"
[ "$rounds" -eq 3 ] || die "a conflict that returns every round was tried $rounds times, not 3"
want_lost A "a conflict that returns every round" sync-conflict
grep -q "^paths=.*tasks/$id.json" "$t/A.published" || die "a write lost after three rounds does not name the conflicted shard"

# 8: a terminal failure that is not a conflict. The checkout's own pre-push
# hook refuses, which no second round can change, and the checkout still has
# the upstream a second round would reset to: one attempt, reported lost.
new_tracker
seed_task "push refused" --lane ready
publish_seed
checkout A
apply A "SetLane-task: $id in-progress" "guard-a#1" || die "job A's Apply step failed"
printf '#!/bin/sh\nexit 1\n' > "$t/A/.git/hooks/pre-push"
chmod +x "$t/A/.git/hooks/pre-push"
rc=0
publish A "guard-a#1" || rc=$?
[ "$rc" -eq 1 ] || die "a refused push: the publish step exited $rc, not 1"
tries="$(grep -c 'furrow sync failed' "$t/A.log" || true)"
[ "$tries" -eq 1 ] || die "a refused push was tried $tries times — only a sync-conflict is applied again"
want_lost A "a refused push" git-failed

echo "  two jobs naming one task both publish, in either order and at once; the lane is the terminal footer's; a second round's failed directive is handed on; a conflict that returns is lost after three rounds"
