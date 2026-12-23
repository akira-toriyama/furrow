package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/config"
)

// `furrow init` under each kind of TZ, in a process of its own: Go reads TZ once
// per process, and what it makes of a value it cannot load is the case under
// test. A zone with a name goes into config.toml as one line, and the board
// takes a repeating task with nothing for lint to say. Any other leaves the
// template as it is, and the board keeps the reading and the lint error of a
// board that declares no zone.
func TestInitWritesTheZoneOfThisMachine(t *testing.T) {
	const childArgs = "FURROW_TEST_INIT_ARGS"
	if args := os.Getenv(childArgs); args != "" {
		os.Args = append([]string{"furrow"}, strings.Fields(args)...)
		os.Exit(Execute())
	}
	const example = "# timezone = \"Asia/Tokyo\"\n"
	if strings.Count(config.Template, example) != 1 {
		t.Fatalf("the template must hold %q once", example)
	}

	for _, c := range []struct{ name, tz, zone string }{
		{"a zone", "Asia/Tokyo", "Asia/Tokyo"},
		{"a zone in the : form", ":America/New_York", "America/New_York"},
		{"UTC", "UTC", "UTC"},
		{"UTC in the : form", ":UTC", "UTC"},
		{"empty means UTC", "", "UTC"},
		{"a rule Go does not read", "JST-9", ""},
		{"a zone that does not exist", "Asia/Tokio", ""},
		{"the path of a zone's file", "/usr/share/zoneinfo/Asia/Tokyo", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestInitWritesTheZoneOfThisMachine$")
			cmd.Dir = t.TempDir() // not FURROW_DIR, which the child's TestMain drops
			cmd.Env = append(cmd.Environ(), "TZ="+c.tz, childArgs+"=--json init")
			store := filepath.Join(cmd.Dir, app.DirName)
			t.Setenv(app.EnvDir, store)
			var stdout, stderr strings.Builder
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("init: %v\n%s", err, stderr.String())
			}

			var got map[string]string
			if err := json.Unmarshal([]byte(stdout.String()), &got); err != nil || len(got) != 1 || got["dir"] != store {
				t.Errorf("--json stdout must stay the store's dir alone: %v\n%s", err, stdout.String())
			}
			want, says := config.Template, "is unset"
			if c.zone != "" {
				want = strings.Replace(want, example, example+"timezone = \""+c.zone+"\"\n", 1)
				says = "time zone, " + c.zone + " "
			}
			if got := readBoardConfig(t); got != want {
				t.Errorf("config.toml is not the template with the zone %q", c.zone)
			}
			note := stderr.String()
			if !strings.HasPrefix(note, "note: [due].timezone ") || strings.Count(note, "\n") != 1 ||
				!strings.Contains(note, says) || !strings.Contains(note, "`furrow config set due.timezone <IANA zone>`") {
				t.Errorf("stderr = %q, want one note with %q and the command", note, says)
			}

			mustRun(t, "config", "set", "default_repo", "me/r1")
			addTask(t, "by its due", "--due", dayOffset(t, 30), "--repeat", "weekly")
			addTask(t, "by its start", "--start", dayOffset(t, 30), "--repeat", "weekly")
			ps, code := lintProblems(t)
			if c.zone != "" {
				if len(ps) != 0 || code != 0 {
					t.Errorf("lint = %+v, exit %d; want nothing", ps, code)
				}
			} else if len(ps) != 1 || ps[0].Code != "repeat-no-timezone" || code != 1 {
				t.Errorf("lint = %+v, exit %d; want repeat-no-timezone alone", ps, code)
			}
		})
	}
}
