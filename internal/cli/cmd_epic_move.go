// `epic move` and `epic done`: the two commands that change an epic's lane,
// and what they print.

package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

func newEpicMoveCmd() *cobra.Command {
	var next, note string
	cmd := &cobra.Command{
		Use:   "move <epic>... <lane>",
		Short: "Move epics to a lane: open one, park it, close it, reopen it",
		Long: "Move epics to <lane>, the last argument.\n\n" +
			"  furrow epic move e-k3m9p active --note \"user: start k3m9p\"\n" +
			"  furrow epic move e-k3m9p someday                     # park or reopen it\n" +
			"  furrow epic move e-k3m9p someday --activate e-a1b2c  # and open another\n" +
			"  furrow epic move e-k3m9p dropped --note \"user: not doing this\"\n" +
			"  furrow epic move e-k3m9p e-x7y8z standing            # one write\n\n" +
			"`furrow epic --help` says what the role of a lane means. A lane that the board\n" +
			"does not have is exit 2 (unknown-lane), with its lanes in candidates.\n\n" +
			"The write is all-or-nothing. It is judged on the board as the whole command\n" +
			"leaves it, so one epic can take the slot that another frees. An epic that is in\n" +
			"<lane> already takes only the --note, and its line reads `noted <id>`, or\n" +
			"`unchanged <id>` without one. Two moves are refused (exit 2):\n" +
			"- into the active lane, when it takes a repo past the limit. The kind is\n" +
			"  epic-active-clash, and details has `held` {repo: [epic]} and `slot_tasks`\n" +
			"  {repo: {epic: [task]}}. In a repo that is past it already, a swap is allowed.\n" +
			"- into the standing lane, when the epic declares a successor.\n" +
			"An open dep does not stop a move, which then prints a note.\n\n" +
			"The move writes a line in the epic's body, `YYYY-MM-DD HH:MM <from> → <to>`, in\n" +
			"UTC, and no command reads it back. --note ends it: say who asked, and why.\n\n" +
			"--activate goes with one epic, and with any lane but the active one.\n\n" +
			"--json is an array of {before, after, changed}, one per epic, also for one. It\n" +
			"adds a key when its event happened: `open_deps` (opened past open deps),\n" +
			"`previous` (left the active lane, or closed), `successor_resolved` and\n" +
			"`open_members` (closed), and `opened` (--activate). `furrow epic done --help`\n" +
			"says what they hold.",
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
			envs := epicMoveEnvelopes(a, res, false, o.Note != "")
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
		Short: "Close an epic: move it to the done lane, and propose the next one",
		Long: "Close an epic: move it to the board's done lane.\n\n" +
			"  furrow epic done e-k3m9p\n" +
			"  furrow epic done e-k3m9p --note \"user: k3m9p is finished\"\n" +
			"  furrow epic done e-k3m9p --activate e-a1b2c   # and open that one\n\n" +
			"`furrow epic move --help` has --note and what refuses a move. An epic that will\n" +
			"not be done goes to another closed lane: `furrow epic move <epic> dropped`.\n\n" +
			"Open members do not stop the close. A note names them, and `furrow lint` warns\n" +
			"epic-closed until each is closed, parked or in another epic (`furrow set <id> -e\n" +
			"<epic>`). Do refile one that repeats, or every next occurrence is in the closed\n" +
			"epic too.\n\n" +
			"furrow opens no other epic, but the output proposes one, with the command that\n" +
			"opens it or the reason why it cannot open:\n\n" +
			"  successor  the epic this one declared (`furrow epic set --successor`). When\n" +
			"             that is closed too, the next one along its own chain.\n" +
			"  previous   for the repos of this epic that no successor can open in: the open\n" +
			"             epic there that was activated last, has work left and has room to\n" +
			"             open. It is left out when an epic that was not active declares one.\n\n" +
			"--activate opens the epic you name, in the same write: when it cannot open,\n" +
			"nothing closes. The slot that the close frees counts as free.\n\n" +
			"--json is one {before, after, changed} object. --activate adds `opened`, the\n" +
			"same for the other epic, and in it `open_deps` when it has any. These keys are\n" +
			"always there:\n\n" +
			"  open_members        [{id, title, lane, repeat}], null when the board could\n" +
			"                      not be read.\n" +
			"  previous            {id, title, at}, `at` the time it was activated, or null.\n" +
			"                      It is over every repo, whatever the successor covers.\n" +
			"  successor_resolved  {id, title, state, declared, declared_by, reason, skipped,\n" +
			"                      open_deps, held}, null when the epic declares none.\n\n" +
			"`declared` is the successor as written, `skipped` the closed epics passed on the\n" +
			"way from it to `id`, and `open_deps` what `id` still waits on. `reason` is null\n" +
			"when `id` can be opened. Otherwise it is one of these:\n\n" +
			"  active     it is active already.\n" +
			"  all-done   no work is left in it: close it.\n" +
			"  slot-held  a repo it needs is at the limit: `held` is {repo: [epic]}.\n" +
			"  closed     it is closed, and so is all of its own chain.\n" +
			"  missing    the id names no epic.",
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
			if env := epicMoveEnvelopes(a, res, true, o.Note != ""); jsonMode() {
				emitObject(env[0])
			}
			return nil
		},
	}
	addEpicMoveFlags(cmd, &next, &note)
	return cmd
}

func addEpicMoveFlags(cmd *cobra.Command, next, note *string) {
	cmd.Flags().StringVar(next, "activate", "", "open this epic in the same write")
	_ = cmd.Flags().SetAnnotation("activate", operandAnnotation, []string{"true"})
	addNoteFlag(cmd, note, "who asked, and why: ends the line the move writes in the body of each epic")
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
// and still answers what the failed run could not. noted is that the command had
// a --note, which every epic it named took.
func epicMoveEnvelopes(a *app.App, res *app.EpicMoveResult, done, noted bool) []any {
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
		printEpicWritten(m.Before, m.After, noted)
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
			if succ != nil && succ.ID == opened.After.ID {
				repos = board.UncoveredRepos(succ, repos) // the plan itself, opened: with no task yet it answers for all of them
			}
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
	slices.Sort(parts)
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
		fmt.Fprintln(out, "previous: unknown (no other inactive open epic in its repos was ever activated — pick one with `furrow epic ls`)")
	}
}
