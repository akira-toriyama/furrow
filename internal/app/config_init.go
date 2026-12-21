package app

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// GlobalConfigPath returns the resolved path to the user-level furrow config
// (${XDG_CONFIG_HOME:-~/.config}/furrow/config.toml). It does not check that the
// file exists — `furrow config path` prints it so you can find or create it.
func GlobalConfigPath() (string, error) {
	return globalConfigPath()
}

// GlobalConfigWarnings loads the user-level config and returns its clamp
// warnings (dropped/ignored [[board]] entries, or a malformed-file note),
// regardless of cwd or scope. This is the explicit surface for the warnings that
// discovery DROPS on its inert path (all boards clamped away, or cwd out of every
// scope): `furrow lint` and `furrow config path` report them instead of silently
// ignoring a half-written home config. A missing file is quiet.
func GlobalConfigWarnings() []string {
	path, err := globalConfigPath()
	if err != nil {
		return nil
	}
	_, warn, err := config.LoadGlobal(path)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", path, err)}
	}
	return warn
}

// GlobalConfigInit is what `furrow config init` wrote: the file, and the one
// [[board]] entry's path and scopes as they stand in it. Store is "" and
// Scopes is empty where the file keeps the template's placeholder for the
// user to fill. The JSON names match `furrow boards`.
type GlobalConfigInit struct {
	Path    string   `json:"path"`
	Derived bool     `json:"derived"`
	Store   string   `json:"store"`
	Scopes  []string `json:"scopes"`
}

// InitGlobalConfig writes the user-level config template to GlobalConfigPath(),
// refusing to overwrite an existing file. It fills the central board's path and
// scopes from context when it can: flagPath/flagScopes win; otherwise the board
// path is the nearest .furrow enclosing startDir and the scope is that board
// repo's parent (…/<org>/<repo>/.furrow -> …/<org>). With nothing to derive and
// no flags it writes the placeholder template (Derived=false). Like `furrow init`
// it writes directly — the read-only-config rule's "just write a template"
// exception. It returns what it wrote, values included: run inside a
// repo-local board it makes that board the central board of every sibling
// checkout, and the caller has to be able to say so (t-nkeh).
func InitGlobalConfig(startDir, flagPath string, flagScopes []string) (*GlobalConfigInit, error) {
	cfgPath, err := globalConfigPath()
	if err != nil {
		return nil, err
	}
	// Lstat (not Stat) so a broken symlink at cfgPath still counts as "exists":
	// Stat follows the link and reports ENOENT, and os.WriteFile would then create
	// the link's target — silently writing through it instead of refusing.
	if _, err := os.Lstat(cfgPath); err == nil {
		return nil, core.Validationf("", "%s already exists; edit it directly (see `furrow config path`) or remove it first", cfgPath)
	}

	boardPath := flagPath
	if boardPath == "" {
		if p, ok := nearestFurrow(startDir); ok {
			boardPath = p
		}
	}
	scopes := flagScopes
	if len(scopes) == 0 && filepath.IsAbs(boardPath) {
		// …/<org>/<repo>/.furrow -> repo …/<org>/<repo> -> scope …/<org>. Only an
		// absolute board path derives a meaningful scope (the context path always
		// is); a relative or ~ --path would yield a useless "." or "~", so leave
		// the placeholder scope for the user to fill instead.
		scopes = []string{filepath.Dir(filepath.Dir(boardPath))}
	}

	content := config.RenderGlobalConfig(boardPath, scopes)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return nil, core.Internalf("", "create config dir: %v", err)
	}
	if err := fsstore.WriteFileAtomic(cfgPath, []byte(content)); err != nil {
		return nil, err
	}
	return &GlobalConfigInit{Path: cfgPath, Derived: boardPath != "", Store: boardPath, Scopes: append([]string{}, scopes...)}, nil
}

// nearestFurrow walks up from startDir and returns the path of the first
// enclosing .furrow directory (the same upward walk discover() does), or
// ok=false when none encloses startDir. `furrow config init` uses it to derive
// the central board path from context.
func nearestFurrow(startDir string) (string, bool) {
	dir, ok := walkUp(startDir, func(dir string) bool { return isDir(filepath.Join(dir, DirName)) })
	if !ok {
		return "", false
	}
	return filepath.Join(dir, DirName), true
}
