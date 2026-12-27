package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// EpicLanes is the board's epic lane roles as core's type: the seam where
// config's struct, which cannot import core, becomes the one the rest reads.
// Every question about an epic's state goes through it (core.Epic.IsOpen,
// IsActive, IsStanding) — no caller compares a lane with a name.
func (a *App) EpicLanes() core.EpicLanes { return core.EpicLanes(a.Cfg.EpicLanes) }

// EpicLanesMistake names the keys behind a [epic.lanes] that could not be read,
// as the opening clause of a message, and is "" while the table is fine. A read
// asks it before it says which epic is active, or that one is due to be opened
// or closed: the lanes in force are then not this board's, and `furrow epic
// move` is refused until the table is fixed.
//
// The keys named are the ones the mistake involves, which need not be in the
// file: a role left unset reads as its default, and that default can be the
// lane another key closed.
func (a *App) EpicLanesMistake() string {
	if len(a.Cfg.EpicLanesBroken) == 0 {
		return ""
	}
	return fmt.Sprintf("[epic.lanes] in the board's config.toml has a mistake (it involves %s)", strings.Join(a.Cfg.EpicLanesBroken, ", "))
}

// epicLanesWritable refuses a write of an epic's lane while the board's
// [epic.lanes] could not be read (config.Config.EpicLanesBroken). The roles in
// force are then the defaults and not the board's: reads keep answering from
// them, but a write would put a default lane's name into the shard, where it
// stays after the table is fixed — an epic in a lane the board does not have.
// Every command that sets core.Epic.Lane asks first, `furrow upgrade` included.
//
// The message carries the causes themselves, in lint's words, rather than
// sending the reader to lint: on a board that still needs `furrow upgrade` lint
// is refused too, and answers "run `furrow upgrade`".
func (a *App) epicLanesWritable(subject string) error {
	mistake := a.EpicLanesMistake()
	if mistake == "" {
		return nil
	}
	var causes strings.Builder
	for _, w := range a.Warnings {
		if config.IsEpicLanesWarning(w) {
			causes.WriteString("\n  " + w)
		}
	}
	return core.Validationf(subject,
		"%s, so the epic lanes in force are furrow's defaults and not this board's — writing one into an epic would leave it in a lane the board does not have. Nothing was written: fix the table first (`furrow config set <key> <value>`)%s",
		mistake, causes.String())
}

// unknownEpicLaneErr is unknownLaneErr's epic twin: a lane [epic.lanes].order
// does not name, with the lanes it does name in Candidates.
func (a *App) unknownEpicLaneErr(id, lane string) *core.Error {
	order := a.EpicLanes().Order
	return &core.Error{
		Code:       core.CodeValidation,
		Kind:       core.KindUnknownLane,
		Subject:    id,
		Msg:        fmt.Sprintf("unknown epic lane %q (configured: %s)", lane, strings.Join(order, ", ")),
		Candidates: slices.Clone(order),
	}
}

// validateEpicLaneFilter is validateLaneFilter for a --lane over epic lanes. While
// [epic.lanes] has a mistake the refusal says so: the lane asked for may well
// be the board's, and the candidates are then furrow's defaults.
func (a *App) validateEpicLaneFilter(filter string) error {
	order := a.EpicLanes().Order
	for _, tok := range strings.Split(filter, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" || slices.Contains(order, tok) {
			continue
		}
		err := a.unknownEpicLaneErr("", tok)
		if mistake := a.EpicLanesMistake(); mistake != "" {
			err.Msg += " — " + mistake + ", so these are furrow's defaults and not this board's (`furrow lint --code config-clamp`)"
		}
		return err
	}
	return nil
}

// newEpicLane is the lane a new epic starts in: asked, or the board's default
// lane for "". The active lane and the closed ones are refused, naming the move
// that puts the epic there once it exists: entering them is judged, recorded
// and answered with suggestions (EpicMove), and a second door would do none of
// it.
func (a *App) newEpicLane(asked string) (string, error) {
	lanes := a.EpicLanes()
	if asked == "" {
		return lanes.Default, nil
	}
	if !slices.Contains(lanes.Order, asked) {
		return "", a.unknownEpicLaneErr("", asked)
	}
	if asked != lanes.Active && !lanes.IsClosed(asked) {
		return asked, nil
	}
	role := "the active lane"
	if lanes.IsClosed(asked) {
		role = "a closed lane"
	}
	var allowed []string
	for _, l := range lanes.Order {
		if l != lanes.Active && !lanes.IsClosed(l) {
			allowed = append(allowed, l)
		}
	}
	err := core.Validationf("", "a new epic cannot start in %q, %s — add it without --lane, then `furrow epic move <epic> %s` (--lane takes: %s)", asked, role, core.ShellQuote(asked), strings.Join(allowed, ", "))
	err.Candidates = allowed
	return "", err
}
