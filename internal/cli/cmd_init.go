package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init [dir]",
		Short: "Create a .furrow store (at FURROW_DIR/FURROW_BOARD if set, else in dir or the current directory)",
		Long: "Create a furrow store (config.toml + empty tasks/ + meta.json + bodies/).\n" +
			"config.toml holds the settings furrow recommends, and the board works with\n" +
			"them unedited; its comments say what each key does.\n\n" +
			"init sets one key from the machine it runs on: [due].timezone, the calendar\n" +
			"the board's dates are read in, to this machine's time zone. A stderr note\n" +
			"names the zone, and `furrow config set due.timezone <IANA zone>` changes it.\n" +
			"Where init cannot tell the zone's IANA name (TZ holds a file's path or a rule\n" +
			"like JST-9; TZ is unset and /etc/localtime is no link, as on Windows), the\n" +
			"note says that the key is unset, and init still exits 0.\n\n" +
			"Where it lands follows the same precedence every other command reads by:\n" +
			"FURROW_DIR (the store directory itself, created verbatim) wins, then\n" +
			"FURROW_BOARD, then <dir>/.furrow for an explicit argument, then\n" +
			"./.furrow. An argument that contradicts a set override is exit 2 —\n" +
			"init never silently creates a board somewhere the next command will\n" +
			"not look. An existing target is filled only when it is empty or holds only\n" +
			"dot-entries such as .gitkeep; a git work tree's root (its store belongs in\n" +
			"its .furrow), a store, or anything else is exit 2.\n\n" +
			"[dir] is the directory that will hold the store, never the store: `furrow\n" +
			"init .furrow` is exit 2 with `furrow init` in candidates.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			argStore := ""
			if len(args) == 1 {
				abs, err := filepath.Abs(args[0])
				if err != nil {
					return core.Validationf("", "resolve %q: %v", args[0], err)
				}
				if filepath.Base(abs) == app.DirName {
					return storeAsInitDirErr(args[0], abs)
				}
				argStore = filepath.Join(abs, app.DirName)
			}
			// The env overrides name the store dir VERBATIM, in the same
			// precedence discovery reads them — creating anywhere else would
			// hand the next command a board it cannot see (measured: init used
			// to build ./.furrow under a set FURROW_DIR, exit 0, and the very
			// next add was exit 2 on the still-missing env path).
			store := argStore
			for _, env := range []string{app.EnvDir, app.EnvBoard} {
				v := os.Getenv(env)
				if v == "" {
					continue
				}
				abs, err := filepath.Abs(v)
				if err != nil {
					return core.Validationf("", "%s=%q is not a valid path: %v", env, v, err)
				}
				if argStore != "" && argStore != abs {
					return core.Validationf("", "%s=%q is set but the argument asks for %q — unset the override or drop the argument; init never creates a board the next command will not discover", env, abs, argStore)
				}
				store = abs
				break // FURROW_DIR outranks FURROW_BOARD, as in discovery
			}
			if store == "" {
				cwd, err := os.Getwd()
				if err != nil {
					return core.Internalf("", "getwd: %v", err)
				}
				store = filepath.Join(cwd, app.DirName)
			}
			zone := app.MachineZone()
			a, err := app.InitAt(store, zone)
			if err != nil {
				return err
			}
			// "on this board": `init <dir>` leaves the cwd elsewhere, where the
			// command would change another board.
			if zone != "" {
				stderrNote(fmt.Sprintf("[due].timezone is set to this machine's time zone, %s — `furrow config set due.timezone <IANA zone>`, run on this board, changes it", zone))
			} else {
				stderrNote("[due].timezone is unset, because init cannot tell the IANA name of this machine's time zone: until `furrow config set due.timezone <IANA zone>`, run on this board, sets it, a date is a day in the zone of whichever machine runs furrow, and a repeating task is a lint error")
			}
			if jsonMode() {
				emitObject(map[string]string{"dir": a.Dir})
				return nil
			}
			fmt.Fprintf(out, "initialized furrow store at %s\n", a.Dir)
			return nil
		},
	}
}

// storeAsInitDirErr refuses `furrow init <dir>` whose last element is
// .furrow: [dir] holds the store, so the argument read as the store itself
// made <dir>/.furrow/.furrow at exit 0, and the next command opened the outer
// .furrow as a board with no config.toml (t-n2sj). The candidate is the
// command that was meant, in the form that runs from the cwd.
func storeAsInitDirErr(arg, abs string) error {
	holder := filepath.Dir(abs)
	meant := "furrow init " + core.ShellQuote(holder)
	if cwd, err := os.Getwd(); err == nil && cwd == holder {
		meant = "furrow init"
	}
	return &core.Error{
		Code: core.CodeValidation,
		Kind: core.KindValidation,
		Msg: fmt.Sprintf("init takes the directory that will hold the store and creates its %s there, so %q would create %q — run `%s`",
			app.DirName, arg, filepath.Join(abs, app.DirName), meant),
		Candidates: []string{meant},
	}
}
