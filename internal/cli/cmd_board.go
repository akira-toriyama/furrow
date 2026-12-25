package cli

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/spf13/cobra"
)

// newBoardCmd prints the resolved board an agent is about to act on: the store
// path (where writes land), how it was discovered, the repo scope filtering
// reads, and the lane vocabulary. It is the introspection call that answers
// "what lanes exist and what scope is active" without having to provoke an
// error (the old only way to learn the lanes was to fail a `move` on purpose).
func newBoardCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "board",
		Short: "Print the active board: store path, mode/layout, scope, lane vocabulary, and schema state",
		Long: "Print the resolved board furrow is acting on: the store path (where writes\n" +
			"land), how it was discovered (env | local | pointer | user-config), the two\n" +
			"board axes — mode (shared | standalone, from the board's config.toml) and\n" +
			"layout (central | repo-local, derived from the source and never configured)\n" +
			"— the repo scope that filters reads, and the lane vocabulary (lanes /\n" +
			"next-lanes / default / done / terminal) plus the stale/archive windows. It is the\n" +
			"introspection call for \"what lanes exist and what scope is active\" — so a\n" +
			"typo'd `--lane`/`move` need not be provoked to learn the lanes. --json emits the\n" +
			"object; --ndjson emits it as one compact line.\n\n" +
			"start_ignore_lanes and due_ignore_lanes are the lanes where that date says\n" +
			"nothing: [start].ignore_lanes and [due].ignore_lanes, and always the done lane.\n\n" +
			"The lanes of EPICS are a second vocabulary, [epic.lanes] in config.toml. Each\n" +
			"board picks the names, so read an epic lane by its ROLE here, never by its name:\n" +
			"  epic_lanes          every epic lane, in listing order\n" +
			"  epic_default_lane   where a new epic goes\n" +
			"  epic_active_lane    the epics being worked\n" +
			"  epic_standing_lane  the permanent epics (\"\" = the board has no such lane)\n" +
			"  epic_done_lane      where a finished epic goes\n" +
			"  epic_closed_lanes   every closed lane, epic_done_lane included\n" +
			"A lane with none of these roles is open, and nothing more. When [epic.lanes]\n" +
			"has a mistake these are the defaults, and `furrow lint` names the key at fault.\n" +
			"epic_max_active_per_repo is how many epics of the active lane may use one repo\n" +
			"([epic].max_active_per_repo; 0 = no limit).\n\n" +
			"It also answers \"can I write here, and if not, which side is stale?\" without\n" +
			"provoking an error:\n" +
			"  schema_version         the layout the BOARD declares (0 = unstamped)\n" +
			"  binary_schema_version  the layout THIS furrow writes\n" +
			"  schema_state           current | outdated | too-new | unreadable\n" +
			"  writable               true only when the board is on this furrow's layout\n" +
			"                         and copy_of is empty\n" +
			"  copy_of                the board this store is a git worktree's copy of\n" +
			"                         (\"\" = not a copy). Writes here are refused (kind\n" +
			"                         worktree-copy); FURROW_DIR=<copy_of> reaches the board\n" +
			"A board that has archived anything is TWO stores (.furrow/ and\n" +
			".furrow/archive/), each with its own layout version. schema_version and\n" +
			"schema_state give the worse of the two; writable is about .furrow/ alone. So\n" +
			"writable true beside a schema_state that is not current means that archive/\n" +
			"alone is at fault: what opens it (`ls --archived`, `lint`, `archive`, `rm`)\n" +
			"is refused, and the rest works.\n\n" +
			"This command NEVER fails on a version mismatch — it reports it, so it is the\n" +
			"one thing that still answers when nothing else can. Read it as a pre-flight\n" +
			"(`writable != true` -> stop) instead of watching every task read fail with\n" +
			"\"task not found\".",
		Example: "  furrow board            # human summary\n" +
			"  furrow board --json     # {store, copy_of, source, mode, layout, scope_repo, lanes, writable, ...}\n" +
			"  furrow board --json | jq -e '.writable'   # CI pre-flight: is this board writable?",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			info := a.Board()
			if jsonMode() {
				emitObject(info)
				return nil
			}
			printBoardHuman(info)
			return nil
		},
	}
}

// newBoardsCmd lists every CONFIGURED board — the machine-wide view `board`
// cannot give, because `board` answers for one cwd and exits 2 where no board
// is in scope. `boards` never resolves against cwd at all, so it answers
// everywhere; a GUI front-end running at cwd=/ reads it to locate the central
// board instead of re-parsing furrow's config format itself.
func newBoardsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "boards",
		Short: "List the configured boards (user-level config), independent of cwd",
		Long: "List every [[board]] in the user-level config\n" +
			"(${XDG_CONFIG_HOME:-~/.config}/furrow/config.toml), in file order, WITHOUT\n" +
			"resolving against cwd — this works (exit 0) exactly where other commands\n" +
			"exit 2 because no board is in scope, so it is the diagnosis call for \"which\n" +
			"boards does this machine know about?\" and the one-call bootstrap for a GUI\n" +
			"front-end. The JSON is {config, boards: []}: `config` names the file read\n" +
			"(whether or not it exists), and each entry carries the resolved store path\n" +
			"and scopes, the DECLARED repo (\"auto\" cannot resolve without a\n" +
			"checkout), `exists` (a store is there) beside `on_disk` (a directory is\n" +
			"there at all — unreadable and missing differ), and the same vocabulary + schema keys as\n" +
			"`furrow board` (one parser reads both). A missing board keeps an EMPTY\n" +
			"vocabulary — reported, never guessed. No config or no usable [[board]] is\n" +
			"boards: [] with exit 0 — that emptiness is the finding. The FURROW_BOARD env\n" +
			"override is a per-invocation redirect, not machine config, so it is not\n" +
			"listed; while it is set, a stderr note names it and its one scope (or the\n" +
			"FURROW_DIR that outranks it), because discovery then reads none of the\n" +
			"listed entries.",
		Example: "  furrow boards           # human summary of every configured board\n" +
			"  furrow boards --json    # {config, boards: [{store, scopes, repo, exists, on_disk, lanes, writable, ...}]}\n" +
			"  furrow boards --json | jq -r '.boards[].store'",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			list, warns, err := app.Boards()
			if err != nil {
				return err
			}
			for _, w := range warns {
				fmt.Fprintf(errOut, "note: %s\n", w)
			}
			if jsonMode() {
				emitObject(list)
				return nil
			}
			printBoardsHuman(list)
			return nil
		},
	}
}

// printBoardsHuman renders the configured-board listing: the config path, then
// one small block per board (details live in --json).
// boardStateLine is the one-line state a configured board gets in `boards` and
// `doctor` alike: the schema state, or what stands in for it when the store is
// not there at all. One definition, so the two listings cannot word the same
// board differently.
func boardStateLine(b app.BoardEntry) string {
	state := b.SchemaState
	switch {
	case b.ArchiveOnly:
		state += " (archive/ alone)"
	case !b.Exists && b.OnDisk:
		state = "not a furrow store"
	case !b.Exists:
		state = "missing (not on disk)"
	}
	repo := b.Repo
	if repo == "" {
		repo = "(none)"
	}
	return fmt.Sprintf("  repo: %s  state: %s  writable: %t", repo, state, b.Writable)
}

func printBoardsHuman(l *app.BoardsList) {
	fmt.Fprintf(out, "config: %s\n", l.Config)
	if len(l.Boards) == 0 {
		fmt.Fprintln(out, "no boards configured — `furrow config init` writes the template")
		return
	}
	for _, b := range l.Boards {
		fmt.Fprintf(out, "\n%s\n", b.Store)
		fmt.Fprintln(out, boardStateLine(b))
		fmt.Fprintf(out, "  scopes: %s\n", strings.Join(b.Scopes, ", "))
	}
}

// printBoardHuman renders the board snapshot as an aligned key/value block on
// stdout (JSON/NDJSON are handled by the caller).
func printBoardHuman(b app.BoardInfo) {
	scope := b.ScopeRepo
	if scope == "" {
		scope = "(whole board)"
	}
	fmt.Fprintf(out, "store:    %s\n", b.Store)
	if b.CopyOf != "" {
		// Stdout says it too: the warning every command in a copy prints is
		// on stderr, and lost wherever only stdout is kept.
		fmt.Fprintf(out, "copy of:  %s (this store is a git worktree's copy of it: writes and sync are refused — set FURROW_DIR to that path)\n", b.CopyOf)
	}
	fmt.Fprintf(out, "source:   %s\n", b.Source)
	// One line per axis, each labelled with its own JSON key: the two are not the
	// same KIND of fact (mode is the board's, layout is this invocation's), so a
	// single combined line would invite reading both as board properties.
	fmt.Fprintf(out, "mode:     %s\n", b.Mode)
	fmt.Fprintf(out, "layout:   %s (from source)\n", b.Layout)
	fmt.Fprintf(out, "scope:    %s (auto_filter=%t)\n", scope, b.AutoFilter)
	if b.AutoCommit {
		fmt.Fprintf(out, "autocommit: on (commits .furrow/ after each mutating command)\n")
	}
	fmt.Fprintf(out, "lanes:    %s\n", strings.Join(b.Lanes, ", "))
	fmt.Fprintf(out, "next:     %s\n", strings.Join(b.NextLanes, ", "))
	fmt.Fprintf(out, "default:  %s\n", b.DefaultLane)
	fmt.Fprintf(out, "done:     %s\n", b.DoneLane)
	fmt.Fprintf(out, "terminal: %s\n", strings.Join(b.Terminal, ", "))
	fmt.Fprintf(out, "start ignored in: %s\n", strings.Join(b.StartIgnoreLanes, ", "))
	fmt.Fprintf(out, "due ignored in:   %s\n", strings.Join(b.DueIgnoreLanes, ", "))
	fmt.Fprintf(out, "epic id:  %s\n", b.EpicIDPrefix)
	standing := b.EpicStandingLane
	if standing == "" {
		standing = "(none)"
	}
	fmt.Fprintf(out, "epic lanes:    %s\n", strings.Join(b.EpicLanes, ", "))
	fmt.Fprintf(out, "epic default:  %s\n", b.EpicDefaultLane)
	fmt.Fprintf(out, "epic active:   %s\n", b.EpicActiveLane)
	fmt.Fprintf(out, "epic standing: %s\n", standing)
	fmt.Fprintf(out, "epic done:     %s\n", b.EpicDoneLane)
	fmt.Fprintf(out, "epic closed:   %s\n", strings.Join(b.EpicClosedLanes, ", "))
	limit := fmt.Sprintf("%d active per repo", b.EpicMaxActivePerRepo)
	if b.EpicMaxActivePerRepo == 0 {
		limit = "(none)"
	}
	fmt.Fprintf(out, "epic limit:    %s\n", limit)
	fmt.Fprintf(out, "schema:   %s\n", schemaLine(b))
	if line := boardGitLine(b.Git); line != "" {
		fmt.Fprintf(out, "git:      %s\n", line)
	}
	tz := b.Timezone
	if tz == "" {
		tz = "(process zone)"
	}
	fmt.Fprintf(out, "stale_days: %d, archive_older_than_days: %d, timezone: %s\n",
		b.StaleDays, b.ArchiveOlderThanDays, tz)
}

// boardGitLine renders the board's git state for humans (doctor's gitLine is the
// column form of a different struct), or "" for a board that is not in git at
// all (there is nothing to say, and a line saying so would be noise on every
// invocation — note this is the git-less arrangement, NOT a standalone board,
// which has git and reports no-upstream). The machine view always carries the
// state, so only the human line is conditional.
func boardGitLine(g app.BoardGit) string {
	if g.State == app.GitNotARepo {
		return ""
	}
	if g.State == app.GitUnavailable {
		return "unavailable (git could not be probed)"
	}
	var b strings.Builder
	if g.CommitTime != nil {
		fmt.Fprintf(&b, "last commit %s", humanTime(*g.CommitTime))
		if g.Subject != "" {
			fmt.Fprintf(&b, " — %s", g.Subject)
		}
	} else {
		b.WriteString("no commits yet")
	}
	if g.Dirty {
		b.WriteString("; .furrow dirty")
	}
	switch {
	case g.State == app.GitNoUpstream:
		b.WriteString("; no upstream")
	case g.Ahead > 0 && g.Behind > 0:
		fmt.Fprintf(&b, "; %d ahead, %d behind (furrow sync)", g.Ahead, g.Behind)
	case g.Ahead > 0:
		fmt.Fprintf(&b, "; %d ahead (furrow sync)", g.Ahead)
	case g.Behind > 0:
		fmt.Fprintf(&b, "; %d behind as of the last fetch (furrow sync)", g.Behind)
	}
	return b.String()
}

// schemaLine says which side is stale and what to do about it. `board` is the
// one command that still answers on a board no other command can open, so this
// line is the human's first diagnosis when furrow starts refusing writes. It
// prints the refusal itself (SchemaErr) and never a remedy of its own: the one
// it had told a board below the upgrade floor to run the `furrow upgrade` that
// refuses it (t-mh2d).
func schemaLine(b app.BoardInfo) string {
	store := "board"
	if b.ArchiveOnly {
		store = "archive/"
	}
	line := fmt.Sprintf("v%d (%s) / v%d (binary)", b.SchemaVersion, store, b.BinarySchemaVersion)
	if b.SchemaState == app.SchemaUnreadable {
		line = fmt.Sprintf("unknown (%s) / v%d (binary)", store, b.BinarySchemaVersion)
	}
	switch {
	case b.SchemaErr != nil:
		line += fmt.Sprintf(" — %s: %v", strings.ToUpper(b.SchemaState), b.SchemaErr)
		if b.ArchiveOnly && b.Writable {
			line += "; the board itself is writable"
		}
		return line
	case !b.Writable:
		// The layout is current and writes are refused all the same: the
		// store is a worktree copy, which the `copy of:` line explains.
		return line + " — current; not writable (worktree copy)"
	default:
		return line + " — writable"
	}
}
