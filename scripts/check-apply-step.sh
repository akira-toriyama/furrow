#!/bin/sh
# check-apply-step.sh — runs sync-task-lane.yml's "Apply SetLane-task
# directives" step script, and the pre-flight step's before it, byte for byte,
# the way the runner starts them (`bash -e`), against a BUILT furrow and a
# scratch board.
#
# The step and the binary ship in one release and meet only on a runner: the
# step shipped for four months ending at `furrow apply`'s first non-zero exit,
# and a reading of the YAML had declared that fixed (t-264j). So this holds the
# two outcomes the step must tell apart, neither of which the exit code names
# (1 and 2 mean both):
#   - a report with a failed directive → the step succeeds and hands the code
#     and the report on, with the valid directive applied;
#   - no report at all → the step fails with apply's exit code.
# And two inputs a PR can send that are neither: a PR with no description is an
# empty report, code 0, and a body can be longer than Linux allows in one
# environment variable.
#
# It also holds that nothing written in the PR body reaches the job's log,
# which a public repo keeps public after the author has edited the body: no
# `env:` of the workflow takes the body, and the step's log quotes none of it.
#
# The two steps after them, the comment on the PR and the warning, it runs on a
# report of each kind: a task that waits on an unfinished dep has a correct
# footer, and both steps told its author to fix it (t-7ahy).
#
# The step that reports a lost write it runs as a failed publish leaves it, and
# as a job leaves it that never got to publish: a checkout that hung to the
# job's limit left a merged PR's task open and told nobody (t-5d3x). A PR
# without a footer lost nothing, so the step says nothing there.
#
# Of the pre-flight it holds that a board this furrow cannot write fails the
# job with the advice for that board: raise the pin for a newer one, raise the
# board for an older one, restore the file for an unreadable one. One message
# for all three sent the reader of an older board to lower the pin.
#
# Usage: FURROW_BIN=/path/to/furrow sh scripts/check-apply-step.sh
set -eu
cd "$(dirname "$0")/.."

BIN="${FURROW_BIN:?set FURROW_BIN to the built furrow binary}"
wf=.github/workflows/sync-task-lane.yml

work="$(mktemp -d "${TMPDIR:-/tmp}/check-apply-step.XXXXXX")"
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin" "$work/board" "$work/empty" "$work/rt"
case "$BIN" in
  /*) ;;
  *) BIN="$(pwd)/$BIN" ;;
esac
ln -s "$BIN" "$work/bin/furrow"

# The same isolation as check-live.sh's smoke: the user config could redirect
# the scratch board.
export XDG_CONFIG_HOME="$work/xdg"

# $1 = step name, $2 = a command the step's script runs, $3 = file. The step's
# `run: |` block scalar: every line under it, down to the first non-blank line
# indented less than the block. Exit 3 when the step names a `shell:` — the
# scripts are started below as the runner's DEFAULT shell, which a workflow- or
# job-level `defaults:` block would replace as well.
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
  ' "$wf" > "$3" || rc=$?
  if [ "$rc" -eq 3 ]; then
    echo "✖ the \"$1\" step in $wf now sets shell: — this guard runs its script as \`bash -e\`, the runner's default; run it the way the step declares" >&2
    exit 1
  fi
  grep -q "$2" "$3" || {
    echo "✖ could not extract the \"$1\" step's run block from $wf — the step was renamed or reshaped; update this guard" >&2
    exit 1
  }
}
extract_step "Pre-flight — the pinned furrow must speak the board's schema" 'furrow board' "$work/preflight.sh"
extract_step "Apply SetLane-task directives" 'furrow apply' "$work/step.sh"
extract_step "Surface refused directives as a warning (job stays green)" '::warning' "$work/warn.sh"
# $1 = step name, $2 = file. The step's `script: |`, which actions/github-script
# runs.
extract_script() {
  awk -v name="$1" '
    $0 == "      - name: " name { step = 1; next }
    step && /^      - / { exit }
    step && /^          script: \|$/ { run = 1; next }
    run && !/^            / && !/^[[:space:]]*$/ { exit }
    run { sub(/^            /, ""); print }
  ' "$wf" > "$2"
  grep -q 'createComment' "$2" || {
    echo "✖ could not extract the \"$1\" step's script from $wf — the step was renamed or reshaped; update this guard" >&2
    exit 1
  }
}
extract_script "Comment refused directives on the PR" "$work/comment.js"
extract_script "Report a lost tracker write" "$work/lost.js"
if grep -qE '^(    )?defaults:' "$wf"; then
  echo "✖ $wf now carries a defaults: block, which can replace the shell the steps start in — this guard assumes the runner's default, \`bash -e\`; read the block, and run the scripts the way it declares" >&2
  exit 1
fi

# The script below cannot show what the runner prints of the YAML around it.
if grep -nE '\$\{\{[^}]*pull_request\.body' "$wf" >&2; then
  echo "✖ $wf expands the PR body in an expression (above): the runner prints it in the job's log, and a public repo's log is public — read the body from \$GITHUB_EVENT_PATH" >&2
  exit 1
fi

# $1 = directory to run in, stdin = the event's `pull_request`. Leaves the
# step's exit code in $rc, its GITHUB_OUTPUT in $work/out, its report in
# $work/rt/apply.json and its log in $work/log.
run_step_on() {
  : > "$work/out"
  rm -f "$work/rt/apply.json"
  jq '{pull_request: .}' > "$work/event.json"
  rc=0
  ( cd "$1"
    PATH="$work/bin:$PATH" GITHUB_EVENT_PATH="$work/event.json" REF="guard#1" MODE=open OPEN_LANE=in-progress \
      RUNNER_TEMP="$work/rt" GITHUB_OUTPUT="$work/out" bash -e "$work/step.sh"
  ) > "$work/log" 2>&1 || rc=$?
}
# $1 = directory to run in, $2 = PR body.
run_step() {
  printf '%s' "$2" | jq -Rs '{body: .}' > "$work/pr.json"
  run_step_on "$1" < "$work/pr.json"
}

die() {
  echo "✖ $1" >&2
  echo "--- step log ---" >&2
  cat "$work/log" >&2
  echo "--- GITHUB_OUTPUT ---" >&2
  cat "$work/out" >&2
  echo "--- report ---" >&2
  cat "$work/rt/apply.json" >&2 || true
  exit 1
}

( cd "$work/board"
  "$BIN" init >/dev/null
  "$BIN" --json add "apply-step guard" --lane backlog > "$work/add.json"
)
id="$(sed -n 's/.*"id": "\([^"]*\)".*/\1/p' "$work/add.json" | head -1)"
[ -n "$id" ] || { echo "✖ could not read the scratch task's id" >&2; cat "$work/add.json" >&2; exit 1; }

# $1 = the board's meta.json, $2 = the exit code the pre-flight must end with,
# $3 = text its log must hold.
preflight() {
  printf '%s\n' "$1" > "$work/board/.furrow/meta.json"
  : > "$work/out"
  rc=0
  ( cd "$work/board" && PATH="$work/bin:$PATH" bash -e "$work/preflight.sh" ) > "$work/log" 2>&1 || rc=$?
  [ "$rc" -eq "$2" ] || die "the pre-flight exited $rc, not $2, on a board whose meta.json is $1"
  grep -qF "$3" "$work/log" || die "the pre-flight's log does not say \"$3\" on a board whose meta.json is $1"
}
meta="$(cat "$work/board/.furrow/meta.json")"
schema="$(printf '%s' "$meta" | jq .schema_version)"
preflight "{\"schema_version\": $((schema + 1))}" 1 "raise this repo's sync-task-lane.yml@vX.Y.Z pin"
preflight "{\"schema_version\": $((schema - 1))}" 1 "leave the pin as it is"
preflight '{"schema_' 1 "title=furrow board unreadable::"
preflight "$meta" 0 "board schema v$schema — writable"

run_step "$work/board" "SetLane-task: $id in-progress
SetLane-task: t-nosuchtask done"
[ "$rc" -eq 0 ] || die "a failed directive ended the Apply step with exit $rc — it must succeed so the publish and comment steps run"
grep -qx 'code=1' "$work/out" || die "the Apply step did not hand on code=1 for an unknown task id"
grep -q '"id": "t-nosuchtask"' "$work/rt/apply.json" || die "the Apply step's report does not carry the failed directive"
grep -qF 'guard#1' "$work/board/.furrow/bodies/$id.md" || die "the valid directive beside a failed one was not applied"

# $1 = the script, stdin = the PR body. Runs it as actions/github-script does,
# with an API that prints the comment, or refuses it when REFUSE is set. An
# annotation goes to $work/annotation.
github_script() {
  : > "$work/annotation"
  # Not under the XDG_CONFIG_HOME above: a `node` that is a version manager's
  # shim reads its own config there.
  RUNNER_TEMP="$work/rt" ANNOTATION="$work/annotation" env -u XDG_CONFIG_HOME node -e '
    const fs = require("fs");
    const run = Object.getPrototypeOf(async () => {}).constructor;
    const core = { error: (m, p) => fs.appendFileSync(process.env.ANNOTATION, `${p.title}::${m}\n`) };
    const createComment = async (c) => {
      if (process.env.REFUSE) throw new Error("API rate limit exceeded");
      console.log(c.body);
    };
    const github = { rest: { issues: { createComment } } };
    const context = {
      serverUrl: "https://github.example", runId: 7, repo: { owner: "o", repo: "r" },
      payload: { pull_request: { number: 1, body: fs.readFileSync(0, "utf8") || null } },
    };
    new run("github", "context", "core", "require", fs.readFileSync(process.argv[1], "utf8"))(github, context, core, require);
  ' "$1"
}

# What the two steps after a non-zero code say, for the report that the last
# run_step left. $1 = the mode, $2 = what the comment and the warning must
# hold, $3 = what neither may.
follow_up() {
  MODE="$1" OPEN_LANE=in-progress github_script "$work/comment.js" </dev/null > "$work/comment.md" || die "the comment step failed on this report"
  RUNNER_TEMP="$work/rt" CODE=1 bash -e "$work/warn.sh" > "$work/warning" || die "the warning step failed on this report"
  # The report itself is in the comment, below the words.
  sed '/^```json$/,$d' "$work/comment.md" > "$work/words"
  for f in "$work/words" "$work/warning"; do
    grep -qF "$2" "$f" || { cat "$f" >&2; die "the $(basename "$f") does not say \"$2\""; }
    if [ -n "$3" ] && grep -qF "$3" "$f"; then
      cat "$f" >&2
      die "the $(basename "$f") says \"$3\""
    fi
  done
}
follow_up open "invalid" "unfinished dep"

# The footer of a task that waits on an unfinished dep is correct, alone and
# beside one that is not.
( cd "$work/board" && "$BIN" --json add "waits" --lane backlog --dep "$id" > "$work/add.json" )
held="$(sed -n 's/.*"id": "\([^"]*\)".*/\1/p' "$work/add.json" | head -1)"
run_step "$work/board" "SetLane-task: $held done"
[ "$rc" -eq 0 ] || die "a task that waits on an unfinished dep ended the Apply step with exit $rc"
grep -q '"kind": "ready-blocked"' "$work/rt/apply.json" || die "the report does not say ready-blocked for a task that waits on an unfinished dep"
follow_up open "unfinished dep" "invalid"
grep -qF "\`furrow move $held in-progress\`" "$work/words" || die "the comment does not name the command that moves the task when its dep is done"
follow_up merge "unfinished dep" "still closes"
grep -qF "\`furrow move $held done\`" "$work/words" || die "the comment on a merge does not name the footer's own lane"
run_step "$work/board" "SetLane-task: $held done
SetLane-task: t-nosuchtask done"
follow_up open "unfinished dep" ""
follow_up open "invalid" ""

# A line that starts with another `Set…-task…:` word is a failed directive
# too. It used to match nothing, so the step handed on code=0 and neither the
# comment nor the warning step ran: the footer passed for no footer (t-e2f8).
run_step "$work/board" "SetLanes-task: $id done"
[ "$rc" -eq 0 ] || die "a line that is not a directive ended the Apply step with exit $rc — it must succeed so the comment step runs"
grep -qx 'code=1' "$work/out" || die "the Apply step did not hand on code=1 for a line that is not a directive"
grep -q '"kind": "validation"' "$work/rt/apply.json" || die "the Apply step's report does not carry the line that is not a directive"

# Words of the body: in prose, in a line that is not a directive (the report
# quotes it), and as the task and the lane of a directive that fails.
run_step "$work/board" "A private-word in prose.
Setup-tasks: private-word
SetLane-task: private-word
SetLane-task: $id private-word
SetLane-task: $id in-progress"
[ "$rc" -eq 0 ] || die "three failed directives beside a valid one ended the Apply step with exit $rc"
jq -e '.outcomes[] | select(.id == null) | .message | contains("private-word")' "$work/rt/apply.json" >/dev/null || die "the report no longer quotes a line that is not a directive — this guard needs another way for the body to reach the report"
if grep -q 'private-word' "$work/log" "$work/out"; then
  die "text from the PR body reached the Apply step's log or outputs — a public repo's log keeps it public after the body is edited"
fi
grep -q "$id" "$work/log" || die "the Apply step's log does not name the task the valid directive found"

# A directive in a closed code block or an HTML comment is an example: it fails
# nothing, moves nothing, and the log says that it was not read, without its text.
# Below a fence that never closes it is a failed directive, or a PR whose real
# footer lost its place would merge with neither a comment nor a move.
before="$(cat "$work/board/.furrow/tasks/$id.json")"
run_step "$work/board" "\`\`\`
SetLane-task: $id private-word
\`\`\`
<!--
SetLane-task: $id private-word
-->"
[ "$rc" -eq 0 ] || die "a directive in a code block and one in a comment ended the Apply step with exit $rc"
grep -qx 'code=0' "$work/out" || die "the Apply step did not hand on code=0 for directives that are examples"
grep -qx 'not read: line 2, code-block' "$work/log" && grep -qx 'not read: line 5, html-comment' "$work/log" || die "the Apply step's log does not name the lines that were not read"
if grep -q 'private-word' "$work/log" "$work/out"; then
  die "text of a line that was not read reached the Apply step's log or outputs"
fi
run_step "$work/board" "\`\`\`
SetLane-task: $id done"
[ "$rc" -eq 0 ] || die "a directive below an unclosed code block ended the Apply step with exit $rc"
grep -qx 'code=1' "$work/out" || die "the Apply step did not hand on code=1 for a directive below an unclosed code block"
[ "$(cat "$work/board/.furrow/tasks/$id.json")" = "$before" ] || die "a directive in a code block or a comment changed its task"

# A PR with no description, as null and as an empty string.
for pr in '{"body": null}' '{"body": ""}'; do
  printf '%s' "$pr" > "$work/pr.json"
  run_step_on "$work/board" < "$work/pr.json"
  [ "$rc" -eq 0 ] || die "a PR with no description ($pr) ended the Apply step with exit $rc"
  grep -qx 'code=0' "$work/out" || die "the Apply step did not hand on code=0 for a PR with no description ($pr)"
done

# 157 KB. GitHub takes a body of 206 KB, and with one of 157 KB in the step's
# `env:` the runner could not start the script: "Argument list too long"
# (glyph-livefire#260, 2026-12-24).
long="$(awk 'BEGIN { for (i = 0; i < 1300; i++) print "長い本文の一行。長い本文の一行。長い本文の一行。長い本文の一行。長い本文の一行。" }')"
run_step "$work/board" "$long
SetLane-task: $id in-progress"
[ "$rc" -eq 0 ] || die "a PR body of $(printf '%s' "$long" | wc -c | tr -d ' ') bytes ended the Apply step with exit $rc"
grep -q "\"id\": \"$id\"" "$work/rt/apply.json" || die "the directive at the end of a long PR body was not read"

# The report of a lost write. The variables are the outputs of the publish step:
# all empty when an earlier step failed or timed out, or when the publish step
# itself timed out.
lost_die() {
  echo "✖ $1" >&2
  echo "--- comment ---" >&2
  cat "$work/lost.md" >&2
  echo "--- annotation ---" >&2
  cat "$work/annotation" >&2
  exit 1
}
footer="Some words.

> SetLane-task: https://github.com/o/tracker/blob/main/.furrow/bodies/$id.md done"
printf '%s' "$footer" | OUTCOME= ERROR_KIND= PATHS= MODE=merge github_script "$work/lost.js" > "$work/lost.md" || lost_die "the report of a job that never published failed"
grep -qF 'did not reach the board' "$work/lost.md" && grep -qF 'https://github.example/o/r/actions/runs/7' "$work/lost.md" || lost_die "the comment on a job that never published does not say so, or does not link the run"
grep -q '^furrow tracker write lost::the job stopped before' "$work/annotation" || lost_die "a job that never published leaves no annotation of the lost write"
printf '%s' "$footer" | OUTCOME=lost ERROR_KIND=sync-conflict PATHS="tasks/$id.json" MODE=merge github_script "$work/lost.js" > "$work/lost.md" || lost_die "the report of a failed publish failed"
grep -qF 'could not be published' "$work/lost.md" && grep -qF "\`tasks/$id.json\`" "$work/lost.md" || lost_die "the comment on a failed publish does not say so, or does not name the conflicted path"
grep -q "^furrow tracker write lost::.*(sync-conflict).*tasks/$id.json" "$work/annotation" || lost_die "the annotation of a failed publish does not name its kind and path"
if printf '%s' "$footer" | REFUSE=1 OUTCOME= ERROR_KIND= PATHS= MODE=merge github_script "$work/lost.js" > "$work/lost.md" 2>&1; then
  lost_die "a refused comment did not fail its step"
fi
[ -s "$work/annotation" ] || lost_die "a refused comment also lost the annotation"
for body in "" "No footer here, only a mention of SetLane-task: in prose."; do
  printf '%s' "$body" | OUTCOME= ERROR_KIND= PATHS= MODE=merge github_script "$work/lost.js" > "$work/lost.md" || lost_die "the report failed on a PR without a footer"
  if [ -s "$work/lost.md" ] || [ -s "$work/annotation" ]; then
    lost_die "a failed job of a PR without a footer was reported as a lost write"
  fi
done

# The report-less fixture is a directory with no board; what apply itself
# exits with there is the code the step must fail with.
want=0
( cd "$work/empty" && "$BIN" apply --on open --json </dev/null >/dev/null 2>&1 ) || want=$?
[ "$want" -ne 0 ] || { echo "✖ furrow apply no longer fails in a directory with no board — this guard needs another report-less failure" >&2; exit 1; }
run_step "$work/empty" "SetLane-task: $id in-progress"
[ "$rc" -eq "$want" ] || die "furrow apply failed without a report (no board here, exit $want) and the Apply step exited $rc"

echo "  the pre-flight tells a newer, an older and an unreadable board apart"
echo "  the comment and the warning tell a task that waits on a dep from a footer to fix"
echo "  a lost write is reported whether the publish failed or never ran, and only on a PR with a footer"
echo "  the Apply step keeps a failed directive non-blocking, takes an empty and a long PR body, logs no text from it, reads no directive in a code block or a comment, and fails on a report-less apply"
