package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

func newAttachCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "attach <id> <file>",
		Short: "Attach a file of any kind to a task (copies into bodies/assets/, links it from the body)",
		Long: "Copy a file into the task's asset area (.furrow/bodies/assets/<id>-*) and append a\n" +
			"relative markdown reference to the task body (a prose write: `updated` advances). Any kind of file: a screenshot, a\n" +
			"video, a received PDF or quote, an email, a log — furrow never inspects the type,\n" +
			"so whatever git can hold, attach can hold. Because the body is a committed .md,\n" +
			"the whole attach lands in git from the terminal alone — no web session, no\n" +
			"external upload. Images (png/jpg/gif/webp/svg/bmp/avif) embed inline (![...]);\n" +
			"every other file is a plain link ([...]). A file that should stay where it is\n" +
			"(outside the board) is a ref, not an asset: `furrow set <id> --add-ref <path>`.\n" +
			"LFS-independent: if .gitattributes tracks the extension, git-lfs handles the blob\n" +
			"transparently — track it before the first commit.\n" +
			"\n" +
			"The stored name is in lower case. Every run of characters other than ASCII\n" +
			"letters, digits, `.`, `_` and `-` becomes one `-`, and `file` stands in where that\n" +
			"leaves nothing before the extension: Shot 1.PNG is <id>-shot-1.png, 画面.png is\n" +
			"<id>-file.png. A name the board has gets -2, -3, … before the extension. The link\n" +
			"in the body shows the name as you gave it.\n" +
			"\n" +
			"The file stays in the board's git history for good, so remove secrets from it\n" +
			"first. `furrow lint` warns on an asset of 5 MiB or more (oversized-asset), one no\n" +
			"body shows (orphan-asset) and a body's reference to a file that is not there\n" +
			"(asset-missing).",
		Example: "  furrow attach t-k3m9p ./screenshot.png\n" +
			"  furrow attach t-k3m9p ./received/quote.pdf",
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
