package core

import (
	"fmt"
	"time"
)

// SpokenDuration is d as a message says it: whole minutes as "1m", where
// time.Duration says "1m0s", and anything else as time.Duration says it.
func SpokenDuration(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}
