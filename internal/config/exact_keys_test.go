package config

import (
	"reflect"
	"strings"
	"testing"
)

// A key is its exact spelling, in every file. go-toml ignores case and `config
// set` does not: with `Step = 20` below `step = 10` the reader used 20, and a
// write to priority.step reported success and changed nothing (t-v66x).
func TestAKeyIsItsExactSpelling(t *testing.T) {
	for name, c := range map[string]struct {
		doc  string
		step int
		warn []string
	}{
		"below the key": {
			"[priority]\nstep = 30\nStep = 20\n", 30,
			[]string{`config.toml:3: unknown key "priority.Step"; ignored (keys are case-sensitive: write priority.step)`},
		},
		"alone, quoted": {
			"[priority]\n\"STEP\" = 20\n", defaultPriorityStep,
			[]string{`config.toml:2: unknown key "priority.STEP"; ignored (keys are case-sensitive: write priority.step)`},
		},
		"of the wrong type": {
			"[priority]\nStep = \"x\"\nstep = 30\n", 30,
			[]string{`config.toml:2: unknown key "priority.Step"; ignored (keys are case-sensitive: write priority.step)`},
		},
		"in a table's name": {
			"[Priority]\nstep = 20\n\n[priority]\nstep = 30\n", 30,
			[]string{`config.toml:1: unknown key "Priority"; ignored (keys are case-sensitive: write priority)`},
		},
		"in a dotted key": {
			"priority.Step = 20\npriority.step = 30\n", 30,
			[]string{`config.toml:1: unknown key "priority.Step"; ignored (keys are case-sensitive: write priority.step)`},
		},
		"in an inline table, beside a wrong type": {
			"priority = { Step = 20, step = 30 }\nids = { Width = 9, width = \"x\" }\n", 30,
			[]string{
				`config.toml:2: key "ids" has the wrong type (ids = { Width = 9, width = "x" }); using the default`,
				// go-toml names a key in an inline table without the path to it.
				`config.toml:1: unknown key "Step"; ignored (keys are case-sensitive: write step)`,
			},
		},
		"of no key, which is any other unknown key": {
			"[priority]\nstep = 30\nStride = 1\n", 30,
			[]string{`config.toml:3: unknown key "priority.Stride"; ignored`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, warn, err := LoadBytes([]byte(c.doc), "config.toml")
			if err != nil {
				t.Fatal(err)
			}
			if got.PriorityStep != c.step {
				t.Errorf("priority.step = %d, want %d", got.PriorityStep, c.step)
			}
			if !reflect.DeepEqual(warn, c.warn) {
				t.Errorf("warnings = %q\nwant       %q", warn, c.warn)
			}
		})
	}

	// The keys of [lint.severity] are the board's own words, not furrow's.
	got, warn, err := LoadBytes([]byte("[lint.severity]\nBody-Missing = \"warn\"\n"), "config.toml")
	if err != nil || len(warn) != 0 || got.LintSeverity["Body-Missing"] != "warn" {
		t.Errorf("severity = %v, %q, %v; want the code as written", got.LintSeverity, warn, err)
	}
}

func TestAUserConfigKeyIsItsExactSpelling(t *testing.T) {
	global, warn, err := LoadGlobalBytes([]byte("[[board]]\npath = \"/a\"\nPath = \"/b\"\nscopes = [\"/a\"]\n\n[[Board]]\npath = \"/c\"\n"), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(global.Boards) != 1 || global.Boards[0].Path != "/a" {
		t.Errorf("boards = %+v, want /a alone", global.Boards)
	}
	if len(warn) != 2 || !strings.HasPrefix(warn[0], `config.toml:3: unknown key "board.Path"`) || !strings.HasPrefix(warn[1], `config.toml:6: unknown key "Board"`) {
		t.Errorf("warnings = %q, want board.Path on line 3 and Board on line 6", warn)
	}
}
