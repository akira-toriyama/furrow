package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

func newAttachCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "attach <id> <file>",
		Short: "Copy a file into the board and link it from a task's body",
		Long: "Copy a file of any kind into the board and link it from the task's body.\n\n" +
			"  furrow attach t-k3m9p ./screenshot.png\n" +
			"  furrow attach t-k3m9p ./received/quote.pdf\n\n" +
			"An image (png, jpg, gif, webp, svg, bmp, avif) shows in the body, and any\n" +
			"other file is a link. For a file that should stay where it is, use `furrow set\n" +
			"<id> --add-ref <path>` instead.\n\n" +
			"The copy is .furrow/bodies/assets/<id>-<name>. The name is in lower case, with\n" +
			"each run of characters other than ASCII letters, digits, `.`, `_` and `-` as\n" +
			"one `-`: Shot 1.PNG becomes <id>-shot-1.png, and 画面.png <id>-file.png. A name\n" +
			"that is taken gets -2, -3, … before the extension. The link shows the name as\n" +
			"you gave it.\n\n" +
			"The file stays in the board's git history for good, so remove secrets from it\n" +
			"first. To keep a large kind of file in git-lfs, track its extension in\n" +
			".gitattributes before the first commit.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp()
			if err != nil {
				return err
			}
			id, src := args[0], args[1]
			// #nosec G304 -- src is the operator's own attach argument;
			// reading the file they named is the command's purpose.
			data, err := os.ReadFile(src)
			if err != nil {
				return core.Validationf("", "read %q: %v", src, err)
			}
			res, err := a.Attach(id, filepath.Base(src), data)
			if err != nil {
				return err
			}
			// The one-id mutation envelope ({before, after, changed} — the body
			// line stamps updated), plus the asset facts; it used to be its own
			// {id, asset, ref, line} object, the one task write outside the rule.
			printNotes(a)
			extra := map[string]any{"asset": res.Path, "ref": res.Ref, "line": res.Line}
			if jsonMode() {
				emitObject(mutationEnvelope(&res.Before, &res.After, extra))
				return nil
			}
			fmt.Fprintf(out, "attached %s  %s\n", res.ID, res.Path)
			return nil
		},
	}
}
