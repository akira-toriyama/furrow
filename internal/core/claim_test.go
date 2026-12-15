package core

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

var claimNoon = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

// A claim holds from the instant it is taken up to, and not including, its
// Until — and only on an open task. The boundary is pinned so "ran out" is
// one instant on every machine that reads the shard.
func TestClaimHoldsUntilItsDeadlineOnAnOpenTask(t *testing.T) {
	c := &Claim{By: "thread-7", Until: claimNoon}
	for _, tc := range []struct {
		name string
		c    *Claim
		now  time.Time
		open bool
		want bool
	}{
		{"a second before the deadline", c, claimNoon.Add(-time.Second), true, true},
		{"at the deadline", c, claimNoon, true, false},
		{"after the deadline", c, claimNoon.Add(time.Hour), true, false},
		{"inside the deadline on a closed task", c, claimNoon.Add(-time.Hour), false, false},
		{"no claim", nil, claimNoon.Add(-time.Hour), true, false},
		{"a claim nobody signed", &Claim{Until: claimNoon}, claimNoon.Add(-time.Hour), true, false},
	} {
		if got := tc.c.Holds(tc.now, tc.open); got != tc.want {
			t.Errorf("%s: Holds = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A name is one word: it is a field of the sync trailer and a `-q` term, and
// whitespace or a control character in it would split either.
func TestValidClaimNameIsOneWord(t *testing.T) {
	for name, want := range map[string]bool{
		"tommy":                                true,
		"thread-7":                             true,
		"0f3c9a1e-5b2d-4c7e-9a41-2f6d8e0b1c3a": true,
		"畝":                                    true,
		"a@b:c/d":                              true,
		"":                                     false,
		"a b":                                  false,
		" a":                                   false,
		"a\tb":                                 false,
		"a\nb":                                 false,
		"a b":                                  false, // no-break space
		"a\x07":                                false,
	} {
		if got := ValidClaimName(name); got != want {
			t.Errorf("ValidClaimName(%q) = %v, want %v", name, got, want)
		}
	}
}

func claimedShard(t *testing.T, lane string, c Claim) []byte {
	t.Helper()
	data, err := MarshalTask(&Task{ID: "t-0001", Title: "x", Lane: lane, Claim: &c})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Settling a claim that no longer holds takes it out of the task every reader
// sees and leaves the shard's bytes exactly as they were: the field is not
// rewritten by a read, by a write to another field, or by a close.
func TestSettleClaimSetsAsideWithoutChangingTheShard(t *testing.T) {
	on := claimedShard(t, "in-progress", Claim{By: "thread-7", Until: claimNoon})
	task, err := UnmarshalTask(on)
	if err != nil {
		t.Fatal(err)
	}

	task.SettleClaim(claimNoon.Add(-time.Minute), true)
	if task.Claim == nil || task.Claim.By != "thread-7" {
		t.Fatalf("a claim inside its deadline must stay: %+v", task.Claim)
	}

	task.SettleClaim(claimNoon.Add(time.Minute), true)
	if task.Claim != nil {
		t.Fatalf("a claim past its deadline must leave the task: %+v", task.Claim)
	}
	got, err := MarshalTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, on) {
		t.Errorf("settling must not change the shard:\n got %s\nwant %s", got, on)
	}
	if task.Claim != nil {
		t.Errorf("marshalling must not put the lapsed claim back on the task: %+v", task.Claim)
	}

	// Another field moves; the lapsed claim rides along untouched.
	task.Title = "y"
	got, err = MarshalTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"by": "thread-7"`) || !strings.Contains(string(got), `"until": "2026-12-15T12:00:00Z"`) {
		t.Errorf("a write to another field must keep the lapsed claim:\n%s", got)
	}
}

// Closing ends a claim and reopening inside its deadline brings it back: both
// are the same stored claim, read against the lane of the moment.
func TestSettleClaimFollowsTheLane(t *testing.T) {
	task, err := UnmarshalTask(claimedShard(t, "in-progress", Claim{By: "thread-7", Until: claimNoon}))
	if err != nil {
		t.Fatal(err)
	}
	now := claimNoon.Add(-time.Hour)
	task.SettleClaim(now, false) // closed
	if task.Claim != nil {
		t.Fatalf("a closed task is held by nobody: %+v", task.Claim)
	}
	task.SettleClaim(now, true) // reopened
	if task.Claim == nil || task.Claim.By != "thread-7" || !task.Claim.Until.Equal(claimNoon) {
		t.Errorf("a task reopened inside the deadline is held again: %+v", task.Claim)
	}
}

// A new claim replaces a lapsed one, and a release leaves a lapsed one alone:
// nobody holds it, so there is nothing to give up and nothing to write.
func TestTakeAndDropClaimAgainstALapsedOne(t *testing.T) {
	on := claimedShard(t, "in-progress", Claim{By: "thread-7", Until: claimNoon})
	task, err := UnmarshalTask(on)
	if err != nil {
		t.Fatal(err)
	}
	task.SettleClaim(claimNoon.Add(time.Hour), true)

	if was := task.DropClaim(); was != nil {
		t.Errorf("releasing a task nobody holds must report no holder: %+v", was)
	}
	if got, _ := MarshalTask(task); !bytes.Equal(got, on) {
		t.Errorf("releasing a task nobody holds must not change the shard:\n%s", got)
	}

	until := claimNoon.Add(25 * time.Hour)
	task.TakeClaim("thread-9", until)
	got, err := MarshalTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "thread-7") || !strings.Contains(string(got), `"by": "thread-9"`) {
		t.Errorf("a new claim must replace the lapsed one:\n%s", got)
	}

	if was := task.DropClaim(); was == nil || was.By != "thread-9" {
		t.Errorf("releasing must report the holder it ended: %+v", was)
	}
	if got, _ := MarshalTask(task); strings.Contains(string(got), `"claim"`) {
		t.Errorf("a released claim must leave the shard:\n%s", got)
	}
}

// A clone owns its claim, held or lapsed: editing the copy must not move the
// store's own entry under it.
func TestCloneTaskCopiesTheClaim(t *testing.T) {
	held := Task{ID: "t-0001", Claim: &Claim{By: "thread-7", Until: claimNoon}}
	c := CloneTask(held)
	c.Claim.By = "other"
	if held.Claim.By != "thread-7" {
		t.Errorf("the clone shares the held claim")
	}

	lapsed := CloneTask(held)
	lapsed.SettleClaim(claimNoon.Add(time.Hour), true)
	c = CloneTask(lapsed)
	c.lapsed.By = "other"
	got, err := MarshalTask(&lapsed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"by": "thread-7"`) {
		t.Errorf("the clone shares the lapsed claim:\n%s", got)
	}
}

// A claim is written in the shards' one spelling of an instant — whole
// seconds, UTC — whether or not it holds when the shard is written: a claim's
// bytes must not depend on the clock of whoever saved the task.
func TestMarshalTaskNormalizesAClaimHeldOrLapsed(t *testing.T) {
	jst := time.FixedZone("JST", 9*60*60)
	until := time.Date(2026, 6, 25, 21, 0, 0, 123456789, jst)
	want := `"until": "2026-06-25T12:00:00Z"`
	for name, now := range map[string]time.Time{"held": until.Add(-time.Hour), "lapsed": until.Add(time.Hour)} {
		task := Task{ID: "t-0001", Title: "x", Lane: "ready", Claim: &Claim{By: "thread-7", Until: until}}
		task.SettleClaim(now, true)
		data, err := MarshalTask(&task)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("%s: shard does not carry %s:\n%s", name, want, data)
		}
	}
}
