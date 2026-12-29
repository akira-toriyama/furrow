package cli

import (
	"fmt"

	"github.com/akira-toriyama/furrow/v12/internal/version"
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
