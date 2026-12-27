package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// newVocabCmd is the hidden emitter behind scripts/check-docs-vocab.sh — the
// prose-vs-code vocabulary drift guard. `furrow vocab` lists the vocabulary
// names; `furrow vocab <name>` prints that vocabulary's members one per line,
// straight from the registry that owns it (app.Vocabularies, plus the cobra
// tree for `commands` and readSchemas for `schemas`), so a documented
// enumeration can be diffed against the code without a second hand-kept list. Sibling of `furrow commands` (the
// README table generator): both exist because every hand-kept copy of a closed
// vocabulary eventually loses members — the 2026-07 audit found five.
//
// Visible, unlike `commands`: README's "When a command fails" and the refusals'
// remedies send the reader to it, so it is CLI contract and sits in the command
// table (it was hidden while the docs pointed at it).
func newVocabCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "vocab [name]",
		Short: "Print a closed vocabulary (error kinds, lint codes, …), one member per line",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			vocabs := app.Vocabularies()
			names := make([]string, 0, len(vocabs)+1)
			for n := range vocabs {
				names = append(names, n)
			}
			names = append(names, "commands", "schemas")
			sort.Strings(names)

			if len(args) == 0 {
				emitLines(names)
				return nil
			}
			name := args[0]
			var members []string
			switch name {
			case "commands":
				members = topLevelCommandNames(cmd.Root())
			case "schemas":
				members = schemaNames()
			default:
				m, ok := vocabs[name]
				if !ok {
					return unknownVocabErr(name, names)
				}
				members = m
			}
			emitLines(members)
			return nil
		},
	}
}

// unknownVocabErr refuses a name that is none of known. The lanes get an answer
// of their own: they are the names asked for here that are not furrow's but the
// board's, so what to type is the command that reads the board.
func unknownVocabErr(name string, known []string) *core.Error {
	e := &core.Error{Code: core.CodeValidation, Kind: core.KindValidation}
	switch name {
	case "lane", "lanes", "status", "statuses", "epic-lanes":
		e.Msg = fmt.Sprintf("unknown vocabulary %q — each board names its own lanes, in its config.toml: `furrow board` prints them (with --json, `lanes`, and `epic_lanes` for the epics)", name)
		e.Candidates = []string{"furrow board"}
	default:
		e.Msg = fmt.Sprintf("unknown vocabulary %q (known: %s)", name, strings.Join(known, ", "))
		e.Candidates = known
	}
	return e
}

// emitLines prints one string per line: a JSON array under --json, one JSON
// string per line under --ndjson (one value per line, as every list read
// streams), plain text otherwise.
func emitLines(ss []string) {
	switch {
	case flagNDJSON:
		for _, s := range ss {
			fmt.Fprintln(out, string(mustJSON(s)))
		}
	case jsonMode():
		emitObject(ss)
	default:
		for _, s := range ss {
			fmt.Fprintln(out, s)
		}
	}
}

// topLevelCommandNames walks root's registered subcommands — the same set the
// generated README table and the docs claims call "the commands": visible only
// (the hidden `commands` is the README generator's own), without
// cobra's help/completion furniture, in registration order. A namespace parent
// like `config` counts once.
func topLevelCommandNames(root *cobra.Command) []string {
	var names []string
	for _, c := range root.Commands() {
		if c.Hidden || c.Name() == "help" || c.Name() == "completion" {
			continue
		}
		names = append(names, c.Name())
	}
	return names
}
