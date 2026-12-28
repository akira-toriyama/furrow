package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// `furrow doctor` is where the user-level config's path is read: its first
// line and --json's `config` name the file whether it is missing, half-written
// or unparseable, and what is wrong with it is a finding beside it.
func TestDoctorNamesTheUserConfigPath(t *testing.T) {
	for _, c := range []struct{ name, text, finding string }{
		{"missing", "", "does not exist"},
		{"half-written", "[[board]]\npath = \"/x/.furrow\"\n", "no scopes"},
		{"unparseable", "[[board\n", "global-config-unreadable"},
	} {
		want := filepath.Join(testutil.ConfigHome(t), "furrow", "config.toml")
		if c.text != "" {
			want = testutil.UserConfig(t, c.text)
		}
		human, _ := run(t, "doctor")
		if first, _, _ := strings.Cut(human, "\n"); first != "config: "+want {
			t.Errorf("%s: doctor's first line = %q, want %q", c.name, first, "config: "+want)
		}
		if !strings.Contains(human, c.finding) {
			t.Errorf("%s: doctor must say %q:\n%s", c.name, c.finding, human)
		}
		js, _ := run(t, "--json", "doctor")
		var rep struct {
			Config string `json:"config"`
		}
		if err := json.Unmarshal([]byte(js), &rep); err != nil || rep.Config != want {
			t.Errorf("%s: doctor --json config = %q (%v), want %q", c.name, rep.Config, err, want)
		}
	}
}

func TestConfigInit_WritesPlaceholderTemplate(t *testing.T) {
	cfgHome := testutil.ConfigHome(t)

	start := t.TempDir() // no enclosing .furrow -> placeholder
	t.Chdir(start)

	so := mustRun(t, "config", "init")
	if !strings.Contains(so, "wrote") {
		t.Errorf("init should confirm it wrote the file; got %q", so)
	}
	got, err := os.ReadFile(filepath.Join(cfgHome, "furrow", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != config.GlobalTemplate {
		t.Errorf("placeholder init must write GlobalTemplate verbatim; got:\n%s", got)
	}
}

func TestConfig_BareListsSubcommands(t *testing.T) {
	so, se, _ := runSplit(t, "config")
	combined := so + se
	if !strings.Contains(combined, "init") || !strings.Contains(combined, "set") {
		t.Errorf("`furrow config` should list its subcommands; got stdout=%q stderr=%q", so, se)
	}
}
