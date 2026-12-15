package core

import (
	"strings"
	"time"
	"unicode"
)

// Claim is one writer's word that it is working a task: who (By) and until
// when (Until). It is the whole of furrow's answer to "is someone on this?" —
// taken by `furrow claim`, given up by `furrow release`, and exclusive only
// against a second claim. Every other write to a claimed task goes through
// and is told who holds it: most of a board's closes are a CI job's, and a
// claim that refused them would stop the footer that closes the task.
//
// By is a name the caller chose (ClaimEnv) and furrow never interprets: a
// person, a session, a thread. Until is the instant the claim stops holding,
// ClaimTTL after it was taken; claiming again moves it, and nothing else does.
//
// The two are ONE value. They sit under one shard key so the field-grain
// merge (MergeShard) takes or leaves them together — a holder from one side
// with the other side's deadline would be a claim nobody made.
type Claim struct {
	By    string    `json:"by"`
	Until time.Time `json:"until"`
}

// ClaimTTL is how long a claim holds from the instant it is taken. Fixed, with
// no config key: on the board this was measured on, 95% of the tasks started
// and closed by hand took under 24 hours, and a longer task claims again. A
// key can be added the day a board needs another value; one added first could
// only be removed by breaking that board.
const ClaimTTL = 24 * time.Hour

// ClaimEnv names the environment variable a writer says who it is in. An
// environment variable and not a flag: the name belongs to the session that
// runs furrow, not to one command, and a flag would have to be repeated on
// every write for the board to say whose it was.
const ClaimEnv = "FURROW_AS"

// Holds reports whether the claim is in force at now, on a task that is open
// (in no terminal lane). A claim past its Until holds nothing, and neither
// does one on a closed task: closing is what ends the work, whoever closes
// it. Both are answered here, at read time, and never by rewriting the shard —
// a close that also cleared the field would conflict, in a sync, with the
// holder claiming again on another machine.
func (c *Claim) Holds(now time.Time, open bool) bool {
	return c != nil && open && c.By != "" && now.Before(c.Until)
}

// ValidClaimName reports whether name can hold a claim: one word, with no
// whitespace and no control character. furrow reads nothing into the name;
// the one rule keeps it one token wherever it is written — a field of the
// sync trailer, a line of a note.
func ValidClaimName(name string) bool {
	if name == "" {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

// SettleClaim makes t.Claim say who holds the task NOW: it stays (or comes
// back) when the stored claim holds at now on a task whose lane is open, and
// is set aside when it does not. A claim set aside is not dropped — MarshalTask
// writes it back as the shard's `claim`, so settling never changes what a
// shard says — it is only out of every reader's sight: whatever reads Claim
// (the CLI's JSON views embed the task) sees the holder of this moment, and
// none has to ask the clock.
//
// The app settles every index it loads, and again after a write that moved a
// lane (a close ends a claim, a reopen inside its Until brings it back).
func (t *Task) SettleClaim(now time.Time, open bool) {
	stored := t.Claim
	if stored == nil {
		stored = t.lapsed
	}
	if stored.Holds(now, open) {
		t.Claim, t.lapsed = stored, nil
		return
	}
	t.Claim, t.lapsed = nil, stored
}

// TakeClaim makes by the holder until until, replacing whatever claim the
// shard carried — one that holds (the caller has checked it is by's own, or
// none) or one set aside.
func (t *Task) TakeClaim(by string, until time.Time) {
	t.Claim, t.lapsed = &Claim{By: by, Until: until}, nil
}

// DropClaim ends the claim that holds, if any, and reports it. A claim that
// was set aside stays in the shard: nobody holds it, so there is nothing to
// release, and a release that rewrote it would be a write that changes no
// answer.
func (t *Task) DropClaim() *Claim {
	was := t.Claim
	t.Claim = nil
	return was
}

func cloneClaim(c *Claim) *Claim {
	if c == nil {
		return nil
	}
	v := *c
	return &v
}

func normClaim(c *Claim) *Claim {
	if c == nil {
		return nil
	}
	return &Claim{By: c.By, Until: normTime(c.Until)}
}
