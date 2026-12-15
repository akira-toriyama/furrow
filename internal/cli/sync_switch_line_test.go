package cli

import (
	"testing"
	"time"

	"github.com/akira-toriyama/furrow/v10/internal/app"
)

// epicSwitchLine shows the activation instant in local time with its offset,
// as humanTime renders every stored instant: printed as the UTC wall clock, a
// JST operator read the switch nine hours early (t-8gmb).
func TestEpicSwitchLineShowsLocalTime(t *testing.T) {
	pinLocalTZ(t, 9*3600)

	got := epicSwitchLine(app.EpicSwitch{Epic: "e-k3m9p", Title: "epic", At: time.Date(2026, 10, 28, 8, 51, 30, 0, time.UTC)})
	if want := `epic: activated e-k3m9p "epic" 2026-10-28 17:51 +09:00`; got != want {
		t.Errorf("epicSwitchLine = %q, want %q", got, want)
	}
}
