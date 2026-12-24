package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/schema"
	"github.com/akira-toriyama/furrow/v11/internal/version"
	"github.com/spf13/cobra"
)

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the furrow version (with build commit/date when stamped)",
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
		Use:   "schema [task|meta|epic|<read>]",
		Short: "Print the JSON Schema of a stored file, or of what a read prints with --json",
		Long: "Print a JSON Schema (draft 2020-12): the keys, their types and, for a read,\n" +
			"the lanes and the `revisit` codes that a value can be.\n\n" +
			"A stored file: `task` (the default) is one .furrow/tasks/<id>.json shard,\n" +
			"`epic` one .furrow/epics/<id>.json, `meta` .furrow/meta.json.\n\n" +
			"What a read prints with --json: write the read as you run it, without its\n" +
			"filters (`furrow vocab schemas` lists every name, one per line):\n\n" +
			"  " + strings.Join(schemaNames()[3:8], ", ") + ",\n" +
			"  " + strings.Join(schemaNames()[8:], ", ") + "\n\n" +
			"The schema names every key the read can print. Use it to check a filter\n" +
			"before you trust its answer: jq reads a key that does not exist as null and\n" +
			"exits 0. A key in `required` is always there, null where it has no value;\n" +
			"the `description` of any other says when it is there (`body` in `show` is\n" +
			"left out by --no-body and --outline).\n\n" +
			"The `enum` of a `lane` holds the lanes of THIS board, the ones `furrow board\n" +
			"--json` lists as `lanes` and `epic_lanes`, so print the schema where you run\n" +
			"the read. Where no board is found it holds the lanes `furrow init` writes,\n" +
			"and a stderr note says so.\n\n" +
			"--json prints the same bytes, --ndjson compacts them to one line. The copies\n" +
			"in furrow's repository, under docs/schema/, hold the lanes `furrow init`\n" +
			"writes; take the schema from this command, which knows your version of\n" +
			"furrow and your board.",
		Example: "  furrow schema ls | jq '.items.properties | keys'        # the keys of a row\n" +
			"  furrow schema ls | jq '.items.properties.lane.enum'     # the lanes it can hold\n" +
			"  furrow schema epic show\n" +
			"  furrow schema ls --tree\n" +
			"  furrow schema task                                      # the stored shard",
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
				a, err := openForLanes()
				if err != nil {
					return err
				}
				i := slices.IndexFunc(readSchemas, func(r readSchema) bool { return r.name == name })
				doc = readSchemaText(a, readSchemas[i])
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
// where there is no board, and says on stderr when the lanes are not the
// board's.
func openForLanes() (*app.App, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, core.Internalf("", "getwd: %v", err)
	}
	a, found, err := app.OpenOrDefault(cwd)
	if err != nil {
		return nil, err
	}
	if !found {
		stderrNote("no board here, so each `lane` lists the lanes that `furrow init` writes — run this where `furrow board` prints the board you read")
	} else if mistake := a.EpicLanesMistake(); mistake != "" {
		stderrNote(mistake + ", so an epic's `lane` lists furrow's default lanes and not this board's — " + fixEpicLanes)
	}
	return a, nil
}
