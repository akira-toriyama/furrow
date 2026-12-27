package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/schema"
	"github.com/akira-toriyama/furrow/v11/internal/version"
	"github.com/spf13/cobra"
)

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the furrow version, with the commit and date of its build",
		Example: "  furrow version\n" +
			"  furrow version --json   # {version, commit, date, modified} as JSON",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			info := version.Resolve()
			if jsonMode() {
				// Info carries json tags; the full commit sha stays here (the
				// human string shortens it) so an agent can match exactly.
				emitObject(info)
				return nil
			}
			fmt.Fprintln(out, info.String())
			return nil
		},
	}
}

func newSchemaCmd() *cobra.Command {
	var tree, epics bool
	cmd := &cobra.Command{
		Use:   "schema [task|meta|epic|<command>|envelope|epic envelope]",
		Short: "Print the JSON Schema of a command's --json, or of a stored file",
		Long: "Print the JSON Schema of what a command prints with --json, or of a stored file.\n" +
			"\n" +
			"  furrow schema ls | jq '.items.properties | keys'      # the keys of a row\n" +
			"  furrow schema ls | jq '.items.properties.lane.enum'   # this board's lanes\n" +
			"  furrow schema board | jq '.properties | keys'         # the keys of an object\n" +
			"  furrow schema epic show\n" +
			"  furrow schema envelope                                # what a write prints\n" +
			"  furrow schema task                                    # tasks/<id>.json\n" +
			"\n" +
			"Check a jq filter against it before you trust the answer: jq reads a key that\n" +
			"does not exist as null and exits 0.\n" +
			"\n" +
			"A read is named as you run it, without its filters:\n" +
			wrapNames(commandSchemaNames(), "  ", 78) + "\n" +
			"\n" +
			"A write to a task is `envelope`, {before, after, changed}, and one to an epic is\n" +
			"`epic envelope`. The --help of a write has the events it reports beside those\n" +
			"keys. add, epic add and the writes that print a report have no schema here.\n" +
			"\n" +
			"A stored file is `task` (the default), `epic` or `meta`. `furrow vocab schemas`\n" +
			"prints every name.\n" +
			"\n" +
			"A key in `required` is always there, null where it has no value. The\n" +
			"`description` of any other says when it is there.\n" +
			"\n" +
			"The `enum` of a `lane` holds the lanes of THIS board, so run it where you run\n" +
			"the command. Where no board is found it holds the lanes `furrow init` writes,\n" +
			"and a stderr note says so. The copies under docs/schema/ in furrow's repository\n" +
			"hold those too.",
		Args: func(cmd *cobra.Command, args []string) error {
			_, err := schemaName(args, tree, epics)
			return err
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			var next []string
			for _, name := range schemaNames() {
				words := strings.Fields(name)
				if len(words) > len(args) && slices.Equal(words[:len(args)], args) && !slices.Contains(next, words[len(args)]) {
					next = append(next, words[len(args)])
				}
			}
			return next, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := schemaName(args, tree, epics)
			if err != nil {
				return err
			}
			// Printed as it is, not through the JSON encoder, so the bytes match the
			// committed copy — under --ndjson, compacted to the one line that mode
			// promises.
			var doc string
			switch name {
			case "task":
				doc = schema.TaskV2
			case "meta":
				doc = schema.MetaV2
			case "epic":
				doc = schema.EpicV2
			default:
				r := readSchemas[slices.IndexFunc(readSchemas, func(r readSchema) bool { return r.name == name })]
				// A schema with no lane is the same on every board: it is printed
				// where none is found or the one named is broken, which is where
				// `doctor --json` is read.
				a, found := app.NewWithStore(nil, config.Default(), core.SystemClock()), false
				if r.holdsLane() {
					if a, found, err = openForLanes(); err != nil {
						return err
					}
				}
				doc = readSchemaText(a, boardLanes(a, found), r)
			}
			if flagNDJSON {
				var b bytes.Buffer
				if err := json.Compact(&b, []byte(doc)); err != nil {
					return core.Internalf("", "schema is not valid JSON: %v", err)
				}
				fmt.Fprintln(out, b.String())
				return nil
			}
			fmt.Fprint(out, doc)
			return nil
		},
	}
	cmd.Flags().BoolVar(&tree, "tree", false, "with ls: the schema of the groups it prints with --tree")
	cmd.Flags().BoolVar(&epics, "epics", false, "with revisit: the schema of the epics it prints with --epics")
	return cmd
}

// schemaName is the schema that a command line of `furrow schema` asks for.
func schemaName(args []string, tree, epics bool) (string, error) {
	name := strings.Join(args, " ")
	if name == "" {
		name = "task"
	}
	if tree {
		name += " --tree"
	}
	if epics {
		name += " --epics"
	}
	names := schemaNames()
	if !slices.Contains(names, name) {
		return "", &core.Error{
			Code: core.CodeValidation, Kind: core.KindValidation,
			Msg:        fmt.Sprintf("no schema %q (known: %s)", name, strings.Join(names, ", ")),
			Candidates: names,
		}
	}
	return name, nil
}

// openForLanes opens the board for the names of its lanes, or the default config
// where there is no board (found is false), and says on stderr when the lanes
// are not the board's.
func openForLanes() (a *app.App, found bool, err error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, false, core.Internalf("", "getwd: %v", err)
	}
	a, found, err = app.OpenOrDefault(cwd)
	if err != nil {
		return nil, false, err
	}
	if !found {
		stderrNote("no board here, so each `lane` lists the lanes that `furrow init` writes — run this where `furrow board` prints the board you read")
	} else if mistake := a.EpicLanesMistake(); mistake != "" {
		stderrNote(mistake + ", so an epic's `lane` lists furrow's default lanes and not this board's — " + fixEpicLanes)
	}
	return a, found, nil
}

// commandSchemaNames lists the commands whose --json `furrow schema` describes:
// every schema but the stored files and the writes' envelopes.
func commandSchemaNames() []string {
	var names []string
	for _, r := range readSchemas {
		if !r.envelope {
			names = append(names, r.name)
		}
	}
	return names
}

// wrapNames joins names with ", " into lines that start with indent and are no
// wider than width.
func wrapNames(names []string, indent string, width int) string {
	var lines []string
	line := indent
	for i, name := range names {
		if i < len(names)-1 {
			name += ","
		}
		if line != indent && len(line)+1+len(name) > width {
			lines, line = append(lines, line), indent
		}
		if line != indent {
			line += " "
		}
		line += name
	}
	return strings.Join(append(lines, line), "\n")
}
