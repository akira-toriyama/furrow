// `epic move` and `epic done`: the two commands that change an epic's lane,
// what they print, and the answer the verbs they replaced give.

package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

func newEpicMoveCmd() *cobra.Command {
	var next, note string
	cmd := &cobra.Command{
		Use:   "move <epic>... <lane>",
		Short: "Move epics to a lane: open one for work, park it, close it, reopen it",
		Long: "Move one or more epics to <lane> (the LAST argument), one of the board's\n" +
			"[epic.lanes] (`furrow board` prints them and the role of each; an unknown\n" +
			"one is exit 2, unknown-lane, with the configured lanes in candidates). The\n" +
			"examples use the recommended names; a board may have others.\n\n" +
			"Any epic moves from any lane, and what the move means is the lane's role:\n" +
			"  the active lane    opens the epic for work: `furrow next` scopes to it\n" +
			"  the standing lane  makes it permanent: exempt from epic-all-done,\n" +
			"                     epic-dep-done, epic-stuck and the `stuck` flag\n" +
			"  a closed lane      closes it, as `furrow epic done` does for the done lane\n" +
			"  any other lane     leaves it open: out of the active lane that parks it,\n" +
			"                     out of a closed one it reopens it\n\n" +
			"All or nothing: every rule is judged before anything is written, on the\n" +
			"epics as they stand after the whole command, and one refusal (exit 2)\n" +
			"leaves all of them as they were. An epic already in <lane> is left alone,\n" +
			"exit 0. The rules:\n" +
			"  - The active lane takes [epic].max_active_per_repo epics per repo (0 = no\n" +
			"    limit). An epic counts in each of its `repos`, the repos its unfinished\n" +
			"    tasks name (`furrow epic --help`); one with none enters freely. A\n" +
			"    command that takes a repo past the limit is refused (epic-active-clash),\n" +
			"    with the active epics there and the tasks that hold their slot (`limit`,\n" +
			"    `held`: {repo: [epic]}, `slot_tasks`: {repo: {epic: [task]}} in details). A\n" +
			"    repo already past it refuses only a command that ADDS an epic there:\n" +
			"    one that swaps an epic for another goes through, with a stderr note. A\n" +
			"    write to a TASK is never refused: one that takes a repo past the limit\n" +
			"    says so in a stderr note, and lint warns epic-multi-active while the\n" +
			"    repo is past it.\n" +
			"  - An epic that declares a successor cannot enter the standing lane: one\n" +
			"    there never closes. `epic set --clear-successor` first.\n" +
			"An open dep never refuses: the ordering is advice, so entering the active\n" +
			"lane past one is a stderr note and `open_deps` in --json (and lint's\n" +
			"epic-dep-open afterwards).\n\n" +
			"What is recorded: `closed` is when the epic entered a closed lane (kept\n" +
			"from one closed lane to another, cleared on the way out) and `activated`\n" +
			"when it last entered the active one. furrow does not police WHO moves an\n" +
			"epic — a CLI has no caller identity — so `furrow sync` names each\n" +
			"activation it publishes. The epic's body gets a line for whoever reads it,\n" +
			"which no command reads back: `YYYY-MM-DD HH:MM <from> → <to>`, the time in\n" +
			"UTC, and ` — <note>` with --note (who asked, and why). An epic that was\n" +
			"already in the lane gets `… <lane> — <note>`, and nothing without a note.\n" +
			"Each run of line breaks in the note becomes one space, `-` reads stdin and\n" +
			"an empty note is exit 2.\n\n" +
			"furrow never picks the next epic; it proposes. An epic that closes answers\n" +
			"as `furrow epic done` does (its declared successor, the previous epic, the\n" +
			"members left open), and one that leaves the active lane open answers with\n" +
			"the previous epic alone: its \"after\" has not come.\n\n" +
			"--activate <epic> moves that epic into the active lane in the same command,\n" +
			"when leaving one and opening the other are one decision. It goes with ONE\n" +
			"epic and any lane but the active one. The slot the first epic frees is\n" +
			"free, and a refusal of either half changes neither. Run again, the command\n" +
			"passes over the half that is done.\n\n" +
			"JSON: --json is ALWAYS an array of {before,after,changed} envelopes, one\n" +
			"per epic in argument order (--ndjson: one per line), and a key is there\n" +
			"when its event happened: `open_deps` (entered the active lane past open\n" +
			"deps), `previous` (left the active lane, or closed), `successor_resolved`\n" +
			"and `open_members` (closed), and `opened` with --activate, that epic's own\n" +
			"envelope. `furrow epic done --help` says what each holds.\n\n" +
			"To rename a lane: add the new name to epic.lanes.order (to\n" +
			"epic.lanes.closed too when the lane is closed: the epics would reopen and\n" +
			"lose their `closed` otherwise), move its epics, point the role at the new\n" +
			"name, then remove the old one (`furrow config set --help`).",
		Example: "  furrow epic move e-k3m9p active --note \"user: start k3m9p\"\n" +
			"  furrow epic move e-k3m9p someday                     # park it; reopens a closed one\n" +
			"  furrow epic move e-k3m9p someday --activate e-a1b2c  # park it and open another\n" +
			"  furrow epic move e-k3m9p dropped --note \"user: not doing this\"\n" +
			"  furrow epic move e-k3m9p e-x7y8z standing",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return core.Validationf("", "`epic move` takes the epics and then the lane: one or more epics before <lane> — usage: `%s`", cmd.UseLine())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			o, err := epicMoveOpts(cmd, next, note)
			if err != nil {
				return err
			}
			a, err := openApp()
			if err != nil {
				return err
			}
			res, err := a.EpicMove(args[:len(args)-1], args[len(args)-1], o)
			if err != nil {
				return err
			}
			envs := epicMoveEnvelopes(a, res, false)
			switch {
			case flagNDJSON:
				for _, e := range envs {
					printNDJSONValue(e)
				}
			case jsonMode():
				printJSON(envs)
			}
			return nil
		},
	}
	addEpicMoveFlags(cmd, &next, &note)
	return cmd
}

func newEpicDoneCmd() *cobra.Command {
	var next, note string
	cmd := &cobra.Command{
		Use:   "done <epic>",
		Short: "Close an epic: move it to the done lane (proposes the declared successor, else the previous active; --activate opens the epic you name)",
		Long: "Close the epic: `furrow epic move <epic> <the board's done lane>`, for one\n" +
			"epic. That command's help has what both share: the record in the body,\n" +
			"--note, the refusals. An epic already in the done lane is left alone, exit\n" +
			"0; one closed in another lane moves there and keeps its `closed`. For an\n" +
			"epic that will not be done, move it to the board's other closed lane\n" +
			"(`dropped` in the recommended ones).\n\n" +
			"The close frees the repos the epic was the active one of, and furrow does\n" +
			"NOT pick the next epic — whoever runs the command chooses — so without\n" +
			"--activate a repo with open work can be left with no active epic, and\n" +
			"`furrow lint` then warns epic-no-active until someone opens one. Those repos are the\n" +
			"epic's `member_repos`, every repo one of its tasks names (`furrow epic\n" +
			"--help`): its `repos` are empty by now, since its tasks are done. It\n" +
			"PROPOSES, in this order:\n\n" +
			"The DECLARED successor first (`epic set --successor`, the plan written\n" +
			"ahead): the output names it (`successor: <id> …` and the command that opens\n" +
			"it; `successor_resolved` in --json, null when the epic declared none,\n" +
			"else {id, title, state, declared, declared_by, reason, skipped, open_deps,\n" +
			"held} — the object `epic show` and `brief` carry under the same key, where\n" +
			"`successor` stays the declared id). A declared\n" +
			"epic that already closed is walked past along its own chain (`skipped`) to\n" +
			"the first open one; `reason` is null when the epic can simply be\n" +
			"activated and otherwise says why not: `active` (no switch to make),\n" +
			"`all-done` (nothing is left to do in it, so close it instead),\n" +
			"`slot-held` (a repo it needs is at its limit of active epics, named in\n" +
			"`held`: {repo: [epic]}, null for any other reason),\n" +
			"`closed` (the whole chain is closed) or `missing` (the id names no\n" +
			"epic). `open_deps` lists the deps it would still cross,\n" +
			"computed after this close — and `epic show` on an epic still open answers\n" +
			"as of its close, so the epic is never its own successor's holder or open\n" +
			"dep. Branch on the fields, never on the line.\n\n" +
			"The PREVIOUS active epic speaks for what the declaration does not cover:\n" +
			"every repo when nothing is declared; else only a freed repo that is none\n" +
			"of the proposed epic's `member_repos`, and never when the epic being\n" +
			"closed was not active (nothing was freed). The `previous` key in --json is\n" +
			"always computed over every repo.\n\n" +
			"Closing an epic ahead of its tail is untidy, not broken, so members still\n" +
			"open never REFUSE the close — they are DISCLOSED: a stderr note names them\n" +
			"and --json carries open_members (an array of {id, title, lane, repeat};\n" +
			"[] = none, null = the board could not be read). `furrow lint` then warns\n" +
			"epic-closed for each until it closes, moves to a terminal lane, is re-filed\n" +
			"(`furrow set <id> -e <epic>`), or the epic is reopened.\n\n" +
			"A REPEATING member is called out separately, because its warn does not\n" +
			"clear itself: closing an occurrence mints the next one, which inherits the\n" +
			"epic, so the same warn comes back under this closed epic every cycle. The\n" +
			"fix is one-shot — re-file the live occurrence (`furrow set <id> -e\n" +
			"<open-epic>`) and every later occurrence inherits the new epic.\n\n" +
			"The previous suggestion: among the open epics outside the active lane\n" +
			"sharing a repo of this one that has room for one more active epic (the\n" +
			"limit is in `furrow epic move --help`), the output names the one\n" +
			"activated last (`previous: <id> …` and the command that returns to\n" +
			"it, its time in local time with the offset; a `previous` key in --json,\n" +
			"{id, title, at} with at that epic's `activated` in RFC3339, null = no\n" +
			"suggestion). Sharing is by `member_repos` on both sides, and room by\n" +
			"`repos`. Another repo's epic is never suggested. An epic with no repo\n" +
			"gets unknown, and one whose repos are all still at the limit gets\n" +
			"none: that focus never left.\n" +
			"An epic that needs a second repo, one at the limit, cannot be\n" +
			"activated, so it is passed over for the next-newest one that can: a\n" +
			"non-null `previous` is always an epic the active lane accepts. When every\n" +
			"such epic is held that way, the line names the newest and its holders\n" +
			"(`previous: none can open yet (…)`), and `previous` is null.\n" +
			"The answer is COMPUTED fresh from each epic's `activated` field, the\n" +
			"instant it last entered the active lane — furrow stores no \"previous\"\n" +
			"pointer that could go stale, and when no epic there was ever activated,\n" +
			"it says `unknown` and leaves the judgement to you. No body is read, so\n" +
			"rewriting one changes nothing here. The suggestion is never executed:\n" +
			"opening an epic remains your call.\n\n" +
			"--activate <epic> is that call made in the same command, when the close\n" +
			"and the switch are one decision: the epic it names, the declared successor\n" +
			"or not, moves into the active lane right after the close. It is\n" +
			"judged before anything is written, by that lane's rules, on\n" +
			"the board as it stands after the close (the slot this epic frees is free;\n" +
			"a dep on this epic no longer waits), so a refused switch closes nothing.\n" +
			"--json adds `opened`: the opened epic's\n" +
			"before, after and changed, and open_deps when it crosses any. The human\n" +
			"output adds an `opened:` line, and its successor and previous lines\n" +
			"answer, by the rules above, only for the freed repos outside the opened\n" +
			"epic's `member_repos`: for the others, the next epic was named, and a plan\n" +
			"gets no successor line, whatever its state, when the epic that line would\n" +
			"name belongs to none of the rest.\n\n" +
			"JSON: --json is one {before,after,changed} object that always has\n" +
			"`previous`, `successor_resolved` and `open_members`, computed as the board\n" +
			"stands now, also when the epic was closed before.",
		Example: "  furrow epic done e-k3m9p\n" +
			"  furrow epic done e-k3m9p --note \"user: k3m9p is finished\"\n" +
			"  furrow epic done e-k3m9p --activate e-a1b2c --note \"user: k3m9p is finished; a1b2c next\"",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o, err := epicMoveOpts(cmd, next, note)
			if err != nil {
				return err
			}
			a, err := openApp()
			if err != nil {
				return err
			}
			res, err := a.EpicDone(args[0], o)
			if err != nil {
				return err
			}
			if env := epicMoveEnvelopes(a, res, true); jsonMode() {
				emitObject(env[0])
			}
			return nil
		},
	}
	addEpicMoveFlags(cmd, &next, &note)
	return cmd
}

func addEpicMoveFlags(cmd *cobra.Command, next, note *string) {
	cmd.Flags().StringVar(next, "activate", "", "the epic to open right after the move (an epic reference): both in one command")
	_ = cmd.Flags().SetAnnotation("activate", operandAnnotation, []string{"true"})
	addNoteFlag(cmd, note, "who asked and why: ends the line the move leaves in the body of every epic it names")
}

func epicMoveOpts(cmd *cobra.Command, next, note string) (app.EpicMoveOpts, error) {
	note, err := noteFlagText(cmd, note)
	if err != nil {
		return app.EpicMoveOpts{}, err
	}
	o := app.EpicMoveOpts{Note: note}
	if cmd.Flags().Changed("activate") {
		o.Activate = &next
	}
	return o, nil
}

// epicMoveEnvelopes reports a move: the stderr notes and, in human mode, the
// stdout lines; it returns the --json envelopes, one per moved epic, for the
// caller to print in its own cardinality. The suggestions are display data,
// computed AFTER every write, so they can never affect the move.
//
// A key is on an envelope when its event happened, and null then means
// "computed, no answer". done is `epic done`, whose object always has the three
// keys of a close: run again after a write failed half-way, it closes nothing
// and still answers what the failed run could not.
func epicMoveEnvelopes(a *app.App, res *app.EpicMoveResult, done bool) []any {
	printNotes(a)
	lanes := a.EpicLanes()
	// One read answers every suggestion below, for every epic moved. It is
	// taken when the first move asks for one: a move into the active lane
	// asks for none.
	var board *app.EpicsRead
	envs := make([]any, 0, len(res.Moved))
	for _, m := range res.Moved {
		if board == nil && (m.Closed(lanes) || m.LeftActive(lanes) || done) {
			board = a.ReadEpics(res.Moved...)
		}
		keys := map[string]any{}
		openDepsKey(m, keys)
		var succ *app.ResolvedSuccessor
		if m.Closed(lanes) || done {
			members := a.EpicOpenMembers(m.After.ID)
			if m.Closed(lanes) {
				for _, line := range openMembersNotes(m.After.ID, members) {
					stderrNote(line)
				}
			}
			succ = board.SuccessorSuggest(m.After.ID)
			keys["successor_resolved"], keys["open_members"] = rowOrNull(succ, newSuccessorRow), members
		}
		if m.Closed(lanes) || m.LeftActive(lanes) || done {
			prev, _ := board.PreviousActiveSuggest(m.After.ID)
			keys["previous"] = prev
		}
		if o := res.Opened; o != nil {
			opened := map[string]any{}
			openDepsKey(*o, opened)
			keys["opened"] = epicMutationEnvelope(o.Before, o.After, opened)
		}
		envs = append(envs, epicMutationEnvelope(m.Before, m.After, keys))
		if jsonMode() {
			continue
		}
		fmt.Fprintf(out, "%s  %s\n", m.After.ID, m.After.Title)
		if o := res.Opened; o != nil {
			tail := ""
			if o.Before.IsActive(lanes) {
				tail = " was already active — no switch to make"
			}
			fmt.Fprintf(out, "opened: %s %q%s\n", o.After.ID, o.After.Title, tail)
		}
		printEpicNext(board, lanes, m, res.Opened, succ)
	}
	return envs
}

// openDepsKey discloses the open deps an activation crossed, which warn and
// never refuse: a stderr note, and the `open_deps` key.
func openDepsKey(m app.EpicMoved, keys map[string]any) {
	if len(m.OpenDeps) == 0 {
		return
	}
	keys["open_deps"] = m.OpenDeps
	fmt.Fprintf(errOut, "note: %s still waits on open epic(s) %s — activating anyway; `furrow epic show %s` shows the edges\n",
		m.After.ID, strings.Join(m.OpenDeps, ", "), m.After.ID)
}

// printEpicNext prints what may open after m, when m left the active lane or
// closed: the successor's lines (succ, nil without a declared one), then the
// previous line for the freed repos the proposal leaves uncovered. An epic
// opened by the same command answered for the repos it belongs to — the human
// named it — so both speak only for the rest, and the JSON keeps the plan's
// answer for a consumer that wants it.
//
// Every repo here is a MEMBER repo (app.EpicMoved.MemberRepos), on the left
// epic and on the opened one: a closed epic has every task done and would
// otherwise free nothing.
func printEpicNext(board *app.EpicsRead, lanes core.EpicLanes, m app.EpicMoved, opened *app.EpicMoved, succ *app.ResolvedSuccessor) {
	id, repos, left := m.After.ID, m.MemberRepos, m.LeftActive(lanes)
	switch {
	case !left && !m.Closed(lanes):
		return
	case opened != nil:
		if left {
			repos = app.ReposOutside(repos, opened.MemberRepos)
		}
		if !left || len(repos) == 0 {
			return // nothing was freed, or the opened epic took all of it
		}
		// A plan spanning none of the rest speaks for no slot still to fill, so
		// it gets no line.
		if board.SuccessorSpans(succ, repos) {
			printSuccessorLines(succ, lanes)
			if repos = board.UncoveredRepos(succ, repos); len(repos) == 0 {
				return
			}
		}
	case succ != nil:
		printSuccessorLines(succ, lanes)
		if !left {
			return
		}
		// A spent or unusable plan leaves every freed slot to the previous line —
		// printed even for a repo-less epic, whose answer is the "unknown" reason.
		repos = board.UncoveredRepos(succ, repos)
		if len(repos) == 0 && succ.Proposed() {
			return
		}
	default:
		prev, held := board.PreviousActiveSuggest(id)
		printPreviousLine(prev, held, board.PreviousPassedAmong(id, nil), repos, lanes)
		return
	}
	prev, held := board.PreviousActiveAmong(id, repos)
	printPreviousLine(prev, held, board.PreviousPassedAmong(id, repos), repos, lanes)
}

// printSuccessorLines renders the proposal, one line per fact a human acts on:
// the epic and the command, or the reason it cannot simply be activated.
func printSuccessorLines(s *app.ResolvedSuccessor, lanes core.EpicLanes) {
	switch s.Reason {
	case "":
		fmt.Fprintf(out, "successor: %s %q — open with `furrow epic move %s %s`\n", s.ID, s.Title, s.ID, core.ShellQuote(lanes.Active))
	case app.SuccessorActive:
		fmt.Fprintf(out, "successor: %s %q is already active — no switch to make\n", s.ID, s.Title)
	case app.SuccessorAllDone:
		fmt.Fprintf(out, "successor: %s %q is finished — %s\n", s.ID, s.Title, s.Finished)
	case app.SuccessorSlotHeld:
		fmt.Fprintf(out, "successor: %s %q cannot open yet — its slot is held (%s); the declaration stays\n", s.ID, s.Title, heldList(s.Held))
	case app.SuccessorClosed:
		fmt.Fprintf(out, "successor: %s %q is closed, and its own chain reaches no open epic — the plan is spent\n", s.ID, s.Title)
	case app.SuccessorMissing:
		fmt.Fprintf(out, "successor: %s does not exist — the declaration was dangling (lint: epic-successor-missing)\n", s.ID)
	}
	if len(s.Skipped) > 0 && s.Reason != app.SuccessorClosed {
		fmt.Fprintf(out, "           reached by walking past closed %s\n", strings.Join(s.Skipped, ", "))
	}
	if len(s.OpenDeps) > 0 && s.Reason == "" {
		fmt.Fprintf(out, "           it still waits on open epic(s) %s — the move warns and proceeds\n", strings.Join(s.OpenDeps, ", "))
	}
}

// openMembersNotes renders a close's stderr disclosure: one line naming the
// members the close left open, and — only when some of them recur — a second
// line calling those out, since a repeating member's epic-closed comes back
// every cycle instead of clearing when the task closes. Nothing open, nothing
// printed; nil members (the board could not be read) says so rather than
// printing a false all-clear.
func openMembersNotes(epicID string, members []app.EpicOpenMember) []string {
	if members == nil {
		return []string{"note: " + epicID + " closed, but the board could not be read to report the members it leaves open — check with `furrow epic show " + epicID + "`"}
	}
	if len(members) == 0 {
		return nil
	}
	lines := []string{fmt.Sprintf(
		"note: %s closed with %d open member(s): %s — `furrow lint` warns epic-closed for each until it closes, moves to a terminal lane, is re-filed (`furrow set <id> -e <epic>`), or the epic is reopened",
		epicID, len(members), namedMemberIDs(members))}
	if rep := app.RepeatingMembers(members); len(rep) > 0 {
		verb := "repeats"
		if len(rep) > 1 {
			verb = "repeat"
		}
		lines = append(lines, fmt.Sprintf(
			"note: %d of them %s: %s — closing an occurrence mints the next one under this CLOSED epic, so the warn returns every cycle; re-file the live occurrence once (`furrow set %s -e <open-epic>`) and the whole series follows",
			len(rep), verb, namedMemberIDs(rep), rep[0].ID))
	}
	return lines
}

// namedMemberIDs names at most three ids, "+N more" for the rest — incomingLine's
// cap, for its reason: the count is exact, the line stays legible, and the full
// list is the JSON open_members key.
func namedMemberIDs(members []app.EpicOpenMember) string {
	n, more := app.CapNames(len(members))
	ids := make([]string, n)
	for i, m := range members[:n] {
		ids[i] = m.ID
	}
	return strings.Join(ids, ", ") + more
}

// heldList renders a held map (repo -> the active epics that fill it) the one
// way the successor and previous lines print it: `<repo> by <id> + <id>`,
// sorted by repo.
func heldList(held map[string][]string) string {
	parts := make([]string, 0, len(held))
	for repo, ids := range held {
		parts = append(parts, repo+" by "+strings.Join(ids, " + "))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// printPreviousLine is the one human line of the previous-active suggestion,
// which alone says WHY there is none: the repos' focus never left, every epic
// activated before is finished or waits on a held slot (passed is the newest),
// no repo, or no epic there was ever activated. repos are the ones the answer
// was computed over.
func printPreviousLine(prev *app.PreviousActive, held map[string][]string, passed *app.PreviousPassed, repos []string, lanes core.EpicLanes) {
	switch {
	case prev != nil:
		fmt.Fprintf(out, "previous: %s %q (activated %s) — return with `furrow epic move %s %s`\n", prev.ID, prev.Title, humanTime(prev.At), prev.ID, core.ShellQuote(lanes.Active))
	case len(held) > 0:
		fmt.Fprintf(out, "previous: none (still held: %s — nothing to return to)\n", heldList(held))
	case passed != nil && passed.Finished != "":
		fmt.Fprintf(out, "previous: none (the one activated last is finished: %s %q, %s) — pick one with `furrow epic ls`\n", passed.ID, passed.Title, passed.Finished)
	case passed != nil:
		fmt.Fprintf(out, "previous: none can open yet (the one activated last is %s %q, which waits on a held slot: %s) — pick one with `furrow epic ls`\n", passed.ID, passed.Title, heldList(passed.Held))
	case len(repos) == 0:
		fmt.Fprintln(out, "previous: unknown (no task of this epic names a repo, so no epic shares one — pick one with `furrow epic ls`)")
	default:
		fmt.Fprintln(out, "previous: unknown (no inactive open epic in its repos was ever activated — pick one with `furrow epic ls`)")
	}
}

// newRetiredEpicCmd answers one of the three verbs `epic move` replaced (v12):
// always exit 2, naming the move. It is a command of its own because the parent
// cannot answer: `epic activate <id> --note …` fails there on the flag, before
// the unknown name is looked at. So it parses no flag, and it is hidden, like
// everything that is not part of the contract.
func newRetiredEpicCmd(name string, lane func(core.EpicLanes) string) *cobra.Command {
	return &cobra.Command{
		Use:                name,
		Short:              "Removed: `furrow epic move <epic> <lane>` replaced it",
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(_ *cobra.Command, args []string) error {
			epic, to := "<epic>", "<lane>"
			if a, _, err := openAppLockLater(); err == nil {
				to = core.ShellQuote(lane(a.EpicLanes()))
				if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
					if id, err := a.ResolveEpic(args[0]); err == nil {
						epic = id
					}
				}
			}
			call := "furrow epic move " + epic + " " + to
			return &core.Error{
				Code: core.CodeValidation, Kind: core.KindUnknownSubcommand,
				Msg:        fmt.Sprintf("`epic %s` was removed: `%s` does it now, and takes --note", name, call),
				Candidates: []string{"move"},
			}
		},
	}
}

// retiredEpicRepoErr is the answer of `epic add` and `epic set` to the flags
// that kept a repo list on the epic (v12 removed them), nil for any other flag
// error.
func retiredEpicRepoErr(err error) error {
	switch err.Error() {
	case "unknown flag: --repo", "unknown shorthand flag: 'r' in -r", "unknown flag: --add-repo", "unknown flag: --rm-repo":
		return core.Validationf("", "%s — it was removed: an epic's repos are the repos of its tasks (`furrow add \"<title>\" -e <epic> -r <repo>` files one; `furrow set <task> --add-repo <repo>`, or --rm-repo, edits one)", err)
	}
	return nil
}

// retiredStandingErr is `epic set`'s answer to the two flags that kept an epic
// outside the rotation, both removed in v12: --standing, which a move to the
// standing lane replaced, and --pinned, whose nearest thing is the active lane.
// Any other flag error passes through.
func retiredStandingErr(_ *cobra.Command, err error) error {
	flag := err.Error()
	if flag != "unknown flag: --standing" && flag != "unknown flag: --pinned" {
		return err
	}
	standing, active := "<standing lane>", "<active lane>"
	if a, _, oerr := openAppLockLater(); oerr == nil {
		active = core.ShellQuote(a.EpicLanes().Active)
		if s := a.EpicLanes().Standing; s != "" {
			standing = core.ShellQuote(s)
		}
	}
	if flag == "unknown flag: --pinned" {
		return core.Validationf("", "%s — it was removed: `furrow next` leads with the tasks of the active epics alone, and `furrow epic move <epic> %s` makes an epic active", err, active)
	}
	return core.Validationf("", "%s — it was removed: `furrow epic move <epic> %s` puts an epic in the standing lane, and a move to another lane takes it out", err, standing)
}
