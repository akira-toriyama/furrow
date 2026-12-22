package app

import (
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// EpicLanes is the board's epic lane roles as core's type: the seam where
// config's struct, which cannot import core, becomes the one the rest reads.
// Every question about an epic's state goes through it (core.Epic.IsOpen,
// IsActive, IsStanding) — no caller compares a lane with a name.
func (a *App) EpicLanes() core.EpicLanes { return core.EpicLanes(a.Cfg.EpicLanes) }

// epicLanesWritable refuses a write of an epic's lane while the board's
// [epic.lanes] could not be read (config.Config.EpicLanesBroken). The roles in
// force are then the defaults and not the board's: reads keep answering from
// them, but a write would put a default lane's name into the shard, where it
// stays after the table is fixed — an epic in a lane the board does not have.
// Every command that sets core.Epic.Lane asks first, `furrow upgrade` included.
//
// The keys named are the ones the mistake involves, which need not be in the
// file: a role left unset reads as its default, and that default can be the
// lane another key closed.
func (a *App) epicLanesWritable(subject string) error {
	if len(a.Cfg.EpicLanesBroken) == 0 {
		return nil
	}
	return core.Validationf(subject,
		"[epic.lanes] in the board's config.toml has a mistake (it involves %s), so the epic lanes in force are furrow's defaults and not this board's — writing one into an epic would leave it in a lane the board does not have. Nothing was written: fix the table first (`furrow lint --code config-clamp` says what is wrong, `furrow config set` writes it)",
		strings.Join(a.Cfg.EpicLanesBroken, ", "))
}
