package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/testutil"
)

// emptyLine is the line that the refusal of an empty value names, and the table
// it goes under.
var emptyLine = regexp.MustCompile("make its line `([^`]+)`, (?:at the top of|under \\[([^`]+)\\] in) (.*)$")

// leaveKeyEmpty does what `config set <key> ""` says to do instead of it: writes
// the line it names, where it says.
func leaveKeyEmpty(t *testing.T, key string) {
	t.Helper()
	fe, _ := runErr(t, "config", "set", key, "")
	if fe == nil || fe.Code != core.CodeValidation {
		t.Fatalf("config set %s \"\" = %+v, want exit 2", key, fe)
	}
	m := emptyLine.FindStringSubmatch(fe.Msg)
	if m == nil {
		t.Fatalf("config set %s \"\" names no line: %s", key, fe.Msg)
	}
	doc, err := os.ReadFile(m[3])
	if err != nil {
		t.Fatal(err)
	}
	name, empty, _ := strings.Cut(m[1], " = ")
	res, err := config.SetInSection(string(doc), m[2], name, empty)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m[3], []byte(res.Doc), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An unset variable (`config set due.timezone "$TZ_NAME"`) put the default back
// for some keys and was exit 2 for others (t-mw9e). It is exit 2 for every key,
// with nothing written, and where an empty value is one that a read honors, the
// refusal names the line to write by hand.
func TestConfigSetRefusesAnEmptyValueForEveryKey(t *testing.T) {
	initStore(t)
	before := readBoardConfig(t)
	lines := 0
	for _, key := range strings.Fields(mustRun(t, "vocab", "config-keys")) {
		key = strings.Replace(key, "severity.<name>", "severity.due-overdue", 1)
		key = strings.Replace(key, "<name>", "paths", 1)
		for _, value := range []string{"", "  "} {
			fe, _ := runErr(t, "config", "set", key, value)
			if fe == nil || fe.Code != core.CodeValidation || fe.Kind != core.KindValidation || !strings.Contains(fe.Msg, key[strings.LastIndex(key, ".")+1:]) {
				t.Errorf("config set %s %q = %+v, want exit 2 about the key", key, value, fe)
			}
		}
		if readBoardConfig(t) != before {
			t.Fatalf("config set %s \"\" wrote the file", key)
		}
		if fe, _ := runErr(t, "config", "set", key, ""); fe != nil && emptyLine.MatchString(fe.Msg) {
			lines++
			leaveKeyEmpty(t, key)
			if ps, _ := lintProblems(t); len(ps) != 0 {
				t.Errorf("%s left empty as told: lint %+v", key, ps)
			}
			writeBoardConfig(t, before)
		}
	}
	if lines < 10 {
		t.Errorf("only %d keys were told how to be empty", lines)
	}
	if fe, _ := runErr(t, "config", "set", "nope", ""); fe == nil || !strings.HasPrefix(fe.Msg, `unknown config key "nope"`) {
		t.Errorf("an unknown key = %+v, want that said first", fe)
	}
}

func TestConfigSetUserRefusesAnEmptyValue(t *testing.T) {
	initStore(t)
	testutil.UserConfig(t, testutil.BoardEntry("/b/.furrow", "auto", "/b"))
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "furrow", "config.toml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range config.KeyVocabulary(config.UserEntryKeys()) {
		if fe, _ := runErr(t, "config", "set", "--user", key, ""); fe == nil || fe.Code != core.CodeValidation {
			t.Errorf("config set --user %s \"\" = %+v, want exit 2", key, fe)
		}
	}
	if fe, _ := runErr(t, "config", "set", "--user", "repo", ""); fe == nil || !strings.HasSuffix(fe.Msg, "make its line `repo = \"\"`, under the [[board]] of its entry in "+path) {
		t.Errorf("config set --user repo \"\" = %+v, want the line and the file", fe)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("a refused set wrote the file:\n%s", after)
	}
}

// Dropping a lane that still has tasks or epics in it was silent until the next
// lint (t-mw9e). The write lands and its note counts them, with the command that
// moves them, and leaves out what was in no lane before.
func TestDroppingALaneCountsWhatIsStillInIt(t *testing.T) {
	pointerRepoLayout(t)
	const tasks, epics = "inbox,backlog,ready,in-progress,waiting,done,icebox,bin", "active,shortlist,someday,standing,achieved,dropped"
	order := func(key, value string) string {
		t.Helper()
		_, se := mustSplit(t, "config", "set", key, value)
		return se
	}
	if se := order("lanes.order", tasks+",a,b,c"); se != "" {
		t.Errorf("adding lanes printed\n%s", se)
	}
	if se := order("lanes.order", tasks+",a,b"); se != "" {
		t.Errorf("dropping an empty lane printed\n%s", se)
	}
	one, two, three := addTask(t, "one", "--lane", "a"), addTask(t, "two", "--lane", "a", "-r", "me/other"), addTask(t, "three", "--lane", "b")
	const move = "furrow move --all-repos -q is:unlaned <lane> --yes"
	if se, want := order("lanes.order", tasks+",b"), "note: 2 task(s) are still in \"a\", no lane of the board any more — `"+move+"` moves them\n"; se != want {
		t.Errorf("dropping a lane with tasks printed\n%s\nwant\n%s", se, want)
	}
	if se, want := order("lanes.order", tasks), "note: 1 task(s) are still in \"b\", no lane of the board any more — `"+move+"` moves them, and the 2 task(s) that were in no lane before\n"; se != want {
		t.Errorf("dropping a second one printed\n%s\nwant\n%s", se, want)
	}
	mustRun(t, shellWords(strings.Replace(strings.TrimPrefix(move, "furrow "), "<lane>", "ready", 1))...)
	for _, id := range []string{one, two, three} {
		if out := mustRun(t, "--json", "show", id); !strings.Contains(out, `"lane": "ready"`) {
			t.Errorf("the command left %s where it was:\n%s", id, out)
		}
	}
	if se := order("lanes.order", tasks); se != "" {
		t.Errorf("a set that changes nothing printed\n%s", se)
	}

	order("epic.lanes.order", epics+",x")
	e, f := addEpic(t, "e"), addEpic(t, "f")
	mustRun(t, "epic", "move", e, f, "x")
	se := order("epic.lanes.order", epics)
	line := regexp.MustCompile("^note: 2 epic\\(s\\) are still in \"x\", no epic lane of the board any more — `furrow (epic move .*) <lane>` moves them\n$").FindStringSubmatch(se)
	if line == nil {
		t.Fatalf("dropping an epic lane with epics printed\n%s", se)
	}
	mustRun(t, append(strings.Fields(line[1]), "someday")...)
	if ps, _ := lintProblems(t, "--code", "unknown-lane", "--code", "epic-unknown-lane"); len(ps) != 0 {
		t.Errorf("lint after both commands: %+v", ps)
	}
}

// The write stands on a board that cannot be read, and says what it could not
// count.
func TestDroppingALaneOnAnUnreadableBoardSaysSo(t *testing.T) {
	initStore(t)
	const order = "inbox,backlog,ready,in-progress,waiting,done,icebox,bin"
	mustRun(t, "config", "set", "lanes.order", order+",a")
	id := addTask(t, "one", "--lane", "a")
	if err := os.WriteFile(filepath.Join(os.Getenv(app.EnvDir), "tasks", id+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, se := mustSplit(t, "config", "set", "lanes.order", order); !strings.HasPrefix(se, "note: the board could not be read (") || !strings.HasSuffix(se, "so what is still in the dropped lane is not counted\n") {
		t.Errorf("stderr = %q", se)
	}
}
