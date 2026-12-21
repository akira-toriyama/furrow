// The claim: one writer's word that it is working a task (core.Claim). This
// file is the whole write side — the name a process runs under, `claim`,
// `release`, the settling of every loaded index, and the note a write to
// someone else's task leaves.

package app

import (
	"bytes"
	"fmt"
	"time"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// EnvAs names the writer: the environment variable `claim` and `release`
// read their holder from, and `sync` its trailer's `as=` (core.ClaimEnv).
const EnvAs = core.ClaimEnv

// settleClaims makes every task's Claim the claim that holds now (see
// core.Task.SettleClaim): one past its Until, or on a task in a terminal
// lane, goes out of sight and stays in the shard. Every index a command reads
// passes through here, so no reader asks the clock a second time.
func (a *App) settleClaims(idx *core.Index) {
	now := a.Clock.Now()
	for i := range idx.Tasks {
		t := &idx.Tasks[i]
		t.SettleClaim(now, !a.Cfg.IsTerminal(t.Lane))
	}
}

// claimName is the name this process runs under, for the two commands that
// cannot run without one. The refusal names the variable: a claim nobody
// signed would hold a task for no one, and a release nobody signed could not
// be traced to whoever ended another writer's claim.
func (a *App) claimName(verb, id string) (string, error) {
	refuse := func(msg string) (string, error) {
		return "", &core.Error{
			Code:    core.CodeValidation,
			Kind:    core.KindClaimUnnamed,
			Subject: id,
			Msg:     msg,
			Details: map[string]any{"env": EnvAs},
		}
	}
	switch {
	case a.As == "":
		return refuse(fmt.Sprintf("`furrow %s` needs to know who is asking: set %s to one word that names this session or person (`%s=<name> furrow %s %s`)", verb, EnvAs, EnvAs, verb, id))
	case !core.ValidClaimName(a.As):
		return refuse(fmt.Sprintf("%s=%q cannot name a writer: it must be one word, with no whitespace or control character", EnvAs, a.As))
	}
	return a.As, nil
}

// claimStamp is a claim's deadline as every message and JSON value spells an
// instant: RFC 3339, UTC.
func claimStamp(c *core.Claim) string { return c.Until.UTC().Format(time.RFC3339) }

// Claim makes the caller (EnvAs) the holder of task id for core.ClaimTTL from
// now. It is the one exclusive write: while another name's claim holds, it is
// refused with claim-held and that claim in details. The holder claiming
// again moves the deadline; a claim that ran out, or was released, is simply
// replaced. A closed task takes no claim — nothing on it would hold.
func (a *App) Claim(id string) (*core.Task, error) {
	name, err := a.claimName("claim", id)
	if err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	now := a.Clock.Now()
	return a.mutateInPostAt(idx, id, now, func(t *core.Task) error {
		if a.Cfg.IsTerminal(t.Lane) {
			return core.Validationf(t.ID, "%s is closed (lane %q): a claim holds only on an open task — move it to an open lane first", t.ID, t.Lane)
		}
		if c := t.Claim; c != nil && c.By != name {
			return &core.Error{
				Code:    core.CodeValidation,
				Kind:    core.KindClaimHeld,
				Subject: t.ID,
				Msg:     fmt.Sprintf("%s is claimed by %s until %s — work another task, or `furrow release %s` if that claim was left behind", t.ID, c.By, claimStamp(c), t.ID),
				Details: map[string]any{"claim": *c},
			}
		}
		t.TakeClaim(name, now.Add(core.ClaimTTL))
		return nil
	}, nil)
}

// Release ends the claim that holds on task id, whoever holds it, and
// returns that claim (nil when nobody held the task — then nothing is
// written). Any named caller may release any claim: a session whose name
// changed could not otherwise end its own, and the alternative is a force
// flag. The name is still required, so the commit that carries the release
// says who made it (sync's `as=`).
func (a *App) Release(id string) (task *core.Task, was *core.Claim, err error) {
	if _, err := a.claimName("release", id); err != nil {
		return nil, nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, nil, err
	}
	task, err = a.mutateIn(idx, id, func(t *core.Task) { was = t.DropClaim() })
	if err != nil {
		return nil, nil, err
	}
	return task, was, nil
}

// noteForeignClaims queues the note a write owes to a task someone else
// holds: every task that carried another name's claim when this process
// first read the board, and that the index just saved changed or dropped,
// gets one line naming the holder. The write itself is never refused — most
// closes are a CI job's, which holds nothing — so the line is how a writer
// learns it worked beside someone. A write that ended the claim itself (a
// release) says so in its own result and is passed over here.
//
// saved is nil for a write that touched bodies only, after the index was
// saved (rm --force de-linking the bodies that named its target): then the
// body is all there is to compare.
func (a *App) noteForeignClaims(saved *core.Index) {
	if a.preWrite == nil {
		return
	}
	for i := range a.preWrite.Tasks {
		was := &a.preWrite.Tasks[i]
		c := was.Claim
		if c == nil || c.By == a.As || a.claimNoted[was.ID] {
			continue
		}
		if saved == nil {
			if !a.bodiesTouched[was.ID] {
				continue
			}
		} else if now, j := saved.Find(was.ID); j >= 0 {
			if now.Claim == nil || now.Claim.By != c.By || !now.Claim.Until.Equal(c.Until) {
				continue
			}
			before, err := core.MarshalTask(was)
			if err != nil {
				continue
			}
			after, err := core.MarshalTask(now)
			if err != nil {
				continue
			}
			// The body counts on its own: a note written in the second the
			// shard was last stamped leaves the shard's bytes as they were.
			if bytes.Equal(before, after) && !a.bodiesTouched[was.ID] {
				continue
			}
		}
		if a.claimNoted == nil {
			a.claimNoted = map[string]bool{}
		}
		a.claimNoted[was.ID] = true
		a.note("%s is claimed by %s until %s — the write went through", was.ID, c.By, claimStamp(c))
	}
}

// noteRevivedClaims queues the note a reopen owes: a task nobody held when
// this process first read the board (its claim was set aside, the task being
// closed) and that the index just saved shows held by another name. Reopening
// inside a claim's deadline brings the claim back, so the writer that
// reopened it is told whose task it now is. saved has been settled.
func (a *App) noteRevivedClaims(saved *core.Index) {
	if a.preWrite == nil {
		return
	}
	for i := range saved.Tasks {
		t := &saved.Tasks[i]
		c := t.Claim
		if c == nil || c.By == a.As || a.claimNoted[t.ID] {
			continue
		}
		if was, j := a.preWrite.Find(t.ID); j < 0 || was.Claim != nil {
			continue
		}
		if a.claimNoted == nil {
			a.claimNoted = map[string]bool{}
		}
		a.claimNoted[t.ID] = true
		a.note("%s is claimed by %s until %s again — the claim was still running when the task reopened", t.ID, c.By, claimStamp(c))
	}
}
