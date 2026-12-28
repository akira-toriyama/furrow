package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/akira-toriyama/furrow/v12/internal/app"
	"github.com/akira-toriyama/furrow/v12/internal/core"
	"github.com/spf13/cobra"
)

func newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init [dir]",
		Short: "Create a board: a .furrow store in [dir] or the current directory",
		Long: "Create a board: a .furrow store with config.toml, tasks/, bodies/ and meta.json.\n\n" +
			"  furrow init          # ./.furrow\n" +
			"  furrow init ~/notes  # ~/notes/.furrow\n\n" +
			"The board works with config.toml as it is, and the comments in it say what each\n" +
			"key does. init sets one key from this machine: [due].timezone, the calendar the\n" +
			"board's dates are read in. A stderr note names the zone, or says that init\n" +
			"could not tell it and left the key unset, which is still exit 0.\n" +
			"`furrow config set due.timezone <IANA zone>` changes it.\n\n" +
			"FURROW_DIR, or else FURROW_BOARD, names the store itself and decides where it\n" +
			"goes. Then a [dir] that says otherwise is exit 2, because the next command would\n" +
			"not find that board.\n\n" +
			"The store's directory may exist when it is empty or holds only dot-entries, such\n" +
			"as .gitkeep. Anything else in it is exit 2, and so is the root of a git work\n" +
			"tree. [dir] is the directory that will hold the store, so `furrow init .furrow`\n" +
			"is exit 2 too.",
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
