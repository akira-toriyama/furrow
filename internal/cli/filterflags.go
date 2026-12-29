package cli

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

// The shared filtering-read flags have ONE registrar, like -q (addQueryFlag)
// before them (t-jbph): -l/-r/-e/-n/--archived/--since/
// --until were hand-registered per command — six copies of -l's usage line,
// three spellings of -r's, four of -n's — and the wordings had already
// drifted apart in ways `--help` showed (--lane joined later: three byte-identical
// copies outside the registrar, t-m31c). A command asks for exactly the flags
// it carries; the canonical usage lines live here and nowhere else. The write
// selector (done/move/set) takes none of them: it selects with -q alone.

// filterFlags bundles the shared flag values for one command. Zero-valued
// defaults apply except where a command pre-sets one before addFilterFlags
// (brief sets limit=3 — the registrar takes the field's current value as the
// flag default).
type filterFlags struct {
	lane     []string
	label    []string
	repo     []string // at most one value — see singleFlag
	epic     []string // at most one value — see singleFlag
	epics    []string // every -e given, under want("epics")
	limit    int
	archived bool
	since    string
	until    string
}

// repoValue / epicValue are the one value -r / -e may carry ("" when absent).
func (f *filterFlags) repoValue() string { return firstOf(f.repo) }
func (f *filterFlags) epicValue() string { return firstOf(f.epic) }

func firstOf(vs []string) string {
	if len(vs) == 0 {
		return ""
	}
	return vs[0]
}

// singleFlag refuses a flag given twice. -r and -e were plain string flags, so
// a second occurrence silently replaced the first: `ls -r o/a -r o/b` listed
// o/b alone, and a write selector `-r a -r b` previewed — and with --yes
// applied — a narrower set than the operator had asked for. One repo and one
// epic is what a read scopes to (severalRemedy).
func singleFlag(cmd *cobra.Command, name, short string, vals []string) error {
	if len(vals) <= 1 {
		return nil
	}
	return core.Validationf("", "-%s given %d times — %s", short, len(vals), severalRemedy(cmd, name, vals))
}

// severalMiss words err, the miss of the one value -r or -e takes, when that
// value is a comma list: --lane, -l and `add -r` split on a comma, so
// `ls -r a,b` is a natural first try and "no known repo" did not say what to
// type instead. The value is resolved whole first, since an epic's title may
// hold a comma; the kind and the candidates stay the miss's own.
func severalMiss(cmd *cobra.Command, name, val string, err error) error {
	miss, vals := core.AsError(err), splitCSV([]string{val})
	if miss == nil || len(vals) < 2 {
		return err
	}
	worded := *miss
	switch miss.Kind {
	case core.KindRepoUnknown:
		// Not the miss's own words: they ask for the full owner/repo form,
		// which each half of the list may already have.
		worded.Msg = fmt.Sprintf("repo %q matches no known repo", val)
	case core.KindEpicNotFound:
	default:
		return err
	}
	worded.Msg += " — " + severalRemedy(cmd, name, vals)
	return &worded
}

// severalRemedy says what to type for several repos or epics on a read that
// takes one: -q's OR where the command has -q. Where it has none (brief, epic
// ls, epic search) a -q remedy is exit 2 again, so -r names --all-repos instead.
func severalRemedy(cmd *cobra.Command, name string, vals []string) string {
	says := "a read scopes to one " + name
	switch {
	case cmd.Flags().Lookup("query") != nil:
		// -q filters inside the scope that -r, and next's -e, read instead of,
		// so the line lifts that scope.
		lift, placeholder := "", "<id>"
		switch {
		case name == "repo":
			lift, placeholder = "--all-repos ", "<repo>"
		case cmd.Flags().Lookup("all-epics") != nil:
			lift = "--all-epics "
		}
		// A quoted -q value is an epic's whole title, not the part of one that
		// -e takes, so a value -q reads only in quotes is named by its id.
		if slices.ContainsFunc(vals, quotedInQuery) {
			vals = []string{placeholder, placeholder}
		}
		says += fmt.Sprintf("; for an OR over several use %s-q '%s:%s'", lift, name, strings.Join(vals, ","))
	case name == "repo":
		says += "; --all-repos reads the whole board"
	}
	return says
}

// quotedInQuery reports whether v is a value -q reads only in quotes: one with
// a space of any kind, a quote, or what -q reads as a comparison or a range.
func quotedInQuery(v string) bool {
	return strings.ContainsAny(v, "\"'<>") || strings.Contains(v, "..") || strings.ContainsFunc(v, unicode.IsSpace)
}

// filterFlag selects one shared flag, optionally overriding the canonical
// usage line. An override is for a command where the flag's MEANING differs
// (next's -e reads one epic explicitly instead of filtering members; brief's
// -n caps body-attached picks, not rows) — a preferred spelling of the same
// meaning is not a reason, that is exactly the drift this registrar removes.
type filterFlag struct {
	name  string
	usage string
}

// want selects a flag with its canonical usage.
func want(name string) filterFlag { return filterFlag{name: name} }

// wantUsage selects a flag with a command-specific usage — leave a comment at
// the call site saying why the meaning differs.
func wantUsage(name, usage string) filterFlag { return filterFlag{name: name, usage: usage} }

// The canonical usage lines — the best wording of what were 2-4 divergent
// spellings each.
const (
	usageLane     = "only tasks in one of these lanes (comma-separated or repeated)"
	usageLabel    = "only what has one of these labels (comma-separated or repeated)"
	usageRepo     = "read this repo (owner/repo or a unique short name) instead of the board's repo scope"
	usageAllRepos = "lift the board's repo scope: the whole board"
	usageEpicLane = "filter by epic lane, a closed one too (OR; comma-separated or repeated --lane)"
	usageEpic     = "only the members of this epic (id, unique id prefix, title, or unique title substring)"
	usageOneEpic  = "only the members of this epic, active or not (id, unique id prefix, title, or unique title substring)"
	usageEpics    = "read only this epic (id, unique id prefix, title, or unique title substring); repeat -e to read several"
	usageLimit    = "max rows (0 = all)"
	usageArchived = "read the archive (.furrow/archive/) instead of the board"
	usageSince    = "only tasks updated on or after this date (YYYY-MM-DD or RFC3339)"
	usageUntil    = "only tasks updated on or before this date"
)

// addFilterFlags registers the selected shared flags on cmd, storing values in
// f. An unknown name is a programmer error (panic at wiring time, caught by
// any test that builds the command tree).
func addFilterFlags(cmd *cobra.Command, f *filterFlags, flags ...filterFlag) {
	for _, fl := range flags {
		usage := fl.usage
		use := func(canonical string) string {
			if usage != "" {
				return usage
			}
			return canonical
		}
		switch fl.name {
		case "lane":
			cmd.Flags().StringArrayVar(&f.lane, "lane", nil, use(usageLane))
		case "label":
			cmd.Flags().StringArrayVarP(&f.label, "label", "l", nil, use(usageLabel))
		case "repo":
			// -r narrows to one repo and --all-repos lifts the scope: the two
			// answers to "which repos", so one registration carries both.
			cmd.Flags().StringArrayVarP(&f.repo, "repo", "r", nil, use(usageRepo))
			addAllReposFlag(cmd, usageAllRepos)
			guardSingle(cmd, "repo", "r", &f.repo)
			guardRepoFlags(cmd)
		case "epic":
			cmd.Flags().StringArrayVarP(&f.epic, "epic", "e", nil, use(usageEpic))
			guardSingle(cmd, "epic", "e", &f.epic)
		case "epics":
			// -e on a read OF epics: it names the epics read, not an epic whose
			// members are read, and it repeats — such a read has no -q for
			// singleFlag's "an OR over several".
			cmd.Flags().StringArrayVarP(&f.epics, "epic", "e", nil, use(usageEpics))
		case "limit":
			cmd.Flags().IntVarP(&f.limit, "limit", "n", f.limit, use(usageLimit))
			// A negative cap read as "all" (every consumer treats <= 0 as
			// uncapped); say so instead of honouring a typo (t-jty7).
			prev := cmd.PreRunE
			cmd.PreRunE = func(c *cobra.Command, args []string) error {
				if prev != nil {
					if err := prev(c, args); err != nil {
						return err
					}
				}
				if f.limit < 0 {
					return core.Validationf("", "-n %d: a row cap cannot be negative (0 = all)", f.limit)
				}
				return nil
			}
		case "archived":
			cmd.Flags().BoolVar(&f.archived, "archived", false, use(usageArchived))
		case "since":
			cmd.Flags().StringVar(&f.since, "since", "", use(usageSince))
		case "until":
			cmd.Flags().StringVar(&f.until, "until", "", use(usageUntil))
		default:
			panic(fmt.Sprintf("addFilterFlags: unknown filter flag %q", fl.name))
		}
	}
}

// guardSingle chains singleFlag into cmd's PreRunE (the -n guard's shape).
func guardSingle(cmd *cobra.Command, name, short string, vals *[]string) {
	prev := cmd.PreRunE
	cmd.PreRunE = func(c *cobra.Command, args []string) error {
		if prev != nil {
			if err := prev(c, args); err != nil {
				return err
			}
		}
		return singleFlag(c, name, short, *vals)
	}
}

// allReposFlag is the flag that lifts the board's repo scope. It belongs to
// the --all* family, the flags that widen a read (--all-epics, --all-bodies).
const allReposFlag = "all-repos"

// addAllReposFlag registers --all-repos: beside -r on a read, and alone on a
// write selector, which has no -r (t-d5pq) and words what the flag widens.
// (archive's sweep registers its own, with its own -r.)
func addAllReposFlag(cmd *cobra.Command, usage string) {
	cmd.Flags().Bool(allReposFlag, false, usage)
}

// allRepos reports whether cmd was run with --all-repos.
func allRepos(cmd *cobra.Command) bool {
	f := cmd.Flags().Lookup(allReposFlag)
	return f != nil && f.Changed && f.Value.String() == "true"
}

// repoFlagGiven reports whether the caller said which repos the command
// reads: -r or --all-repos.
func repoFlagGiven(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("repo") || allRepos(cmd)
}

// repoFlagsErr refuses -r beside --all-repos: they ask for one repo and for
// every repo.
func repoFlagsErr(cmd *cobra.Command) error {
	if cmd.Flags().Changed("repo") && allRepos(cmd) {
		return core.Validationf("", "-r and --all-repos cannot be combined — -r reads one repo, --all-repos the whole board")
	}
	return nil
}

// guardRepoFlags chains repoFlagsErr into cmd's PreRunE.
func guardRepoFlags(cmd *cobra.Command) {
	prev := cmd.PreRunE
	cmd.PreRunE = func(c *cobra.Command, args []string) error {
		if prev != nil {
			if err := prev(c, args); err != nil {
				return err
			}
		}
		return repoFlagsErr(c)
	}
}

// window applies --since/--until to o — the ONE parse of the pair (ls and
// stats used to carry 14-line copies of it). A bare --until includes the
// whole day; a parse error is exit 2, and so is a --since past the --until, whose
// empty window reads as "nothing happened then".
func (f *filterFlags) window(cmd *cobra.Command, o *app.QueryOpts) error {
	if cmd.Flags().Changed("since") {
		ts, err := parseDateBound(f.since, false)
		if err != nil {
			return err
		}
		o.Since = &ts
	}
	if cmd.Flags().Changed("until") {
		ts, err := parseDateBound(f.until, true)
		if err != nil {
			return err
		}
		o.Until = &ts
	}
	if o.Since != nil && o.Until != nil && o.Since.After(*o.Until) {
		return core.Validationf("", "the range is backwards, so it holds nothing; write --since %s --until %s", core.ShellQuote(f.until), core.ShellQuote(f.since))
	}
	return nil
}
