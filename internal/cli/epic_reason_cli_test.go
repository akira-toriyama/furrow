package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// `epic done --reason` without --activate closes the box and leaves the
// closed line in its body, and `epic deactivate --reason` leaves the
// deactivated line; the time is the UTC minute of the write, on a clock
// that answers in another zone.
func TestEpicDoneAndDeactivateTakeAReasonAlone(t *testing.T) {
	initStore(t)
	testClock = instantClock{time.Date(2026, 12, 1, 18, 0, 0, 0, time.FixedZone("UTC+9", 9*60*60))}
	t.Cleanup(func() { testClock = nil })
	finished := addEpic(t, "finished", "-r", "me/r1")
	mustRun(t, "epic", "activate", finished)

	var res struct {
		After struct {
			Closed *string `json:"closed"`
		} `json:"after"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "--json", "epic", "done", finished, "--reason", "user: finished is done")), &res); err != nil {
		t.Fatal(err)
	}
	if res.After.Closed == nil {
		t.Errorf("%s is not closed", finished)
	}
	if body := readBody(t, finished); !strings.HasSuffix(body, "\n2026-12-01 09:00 closed — user: finished is done\n") {
		t.Errorf("the body must end with the closed line:\n%s", body)
	}

	parked := addEpic(t, "parked", "-r", "me/r1")
	mustRun(t, "epic", "activate", parked)
	mustRun(t, "epic", "deactivate", parked, "--reason", "user: parked waits for the release")
	if body := readBody(t, parked); !strings.HasSuffix(body, "\n2026-12-01 09:00 deactivated — user: parked waits for the release\n") {
		t.Errorf("the body must end with the deactivated line:\n%s", body)
	}
}
