package cli

import (
	"strings"
	"testing"
)

// Every text read of an epic says which lane it is in, by the board's own name:
// `epic ls`, `ls --tree` and `revisit --epics` after the title, `epic show` on a
// line of its own beside what the lane's roles make of it.
func TestEpicReadsPrintTheLane(t *testing.T) {
	for _, b := range laneBoards() {
		t.Run(b.name, func(t *testing.T) {
			initStore(t)
			writeBoardConfig(t, b.config)
			epics := map[string]string{} // lane -> epic
			for _, lane := range []string{b.active, b.noRole, b.def, b.standing, b.done} {
				id := addEpic(t, "an epic", "-r", "me/r1")
				addTask(t, "a task", "--lane", "backlog", "-e", id, "-r", "me/r1")
				mustRun(t, "epic", "move", id, lane)
				epics[lane] = id
			}

			ls := mustRun(t, "epic", "ls", "--all")
			tree := mustRun(t, "ls", "--tree")
			for lane, id := range epics {
				if row := rowOf(ls, id); !strings.Contains(row, "0/1  an epic  ["+lane+"]") {
					t.Errorf("epic ls: %q does not end its title with [%s]", row, lane)
				}
				if row := rowOf(tree, id); !strings.Contains(row, "an epic  (0/1)  ["+lane+"]") {
					t.Errorf("ls --tree: %q does not carry [%s]", row, lane)
				}
			}
			for lane, state := range map[string]string{
				b.active: "open, active", b.noRole: "open", b.def: "open", b.standing: "open, standing", b.done: "closed",
			} {
				if show := mustRun(t, "epic", "show", epics[lane]); !strings.Contains(show, "lane:     "+lane+"\nstate:    "+state+"\n") {
					t.Errorf("epic show of an epic in %s:\n%s", lane, show)
				}
			}
			// The active epic is stuck, and the only one with a signal.
			if row := rowOf(mustRun(t, "revisit", "--epics"), epics[b.active]); !strings.Contains(row, "an epic  ["+b.active+"]  ← epic-stuck: ") {
				t.Errorf("revisit --epics: %q does not carry [%s]", row, b.active)
			}
		})
	}
}

// --lane takes the board's epic lanes: the note about closed epics counts only
// what the open-only default hid, and a name the board does not have is exit 2
// with the names it has. While [epic.lanes] has a mistake the names in force are
// furrow's, so the refusal says that too.
func TestEpicLsLaneFlag(t *testing.T) {
	for _, b := range laneBoards() {
		t.Run(b.name, func(t *testing.T) {
			initStore(t)
			writeBoardConfig(t, b.config)
			waiting, finished := addEpic(t, "waiting"), addEpic(t, "finished")
			mustRun(t, "epic", "done", finished)

			for _, c := range []struct {
				args []string
				want []string
			}{
				{[]string{"--lane", b.def}, []string{waiting}},
				{[]string{"--lane", b.done}, []string{finished}},
				{[]string{"--lane", b.done, "--lane", b.def}, []string{waiting, finished}},
				{[]string{"--lane", b.done + "," + b.def, "--all"}, []string{waiting, finished}},
				{[]string{"--lane", b.active}, nil},
			} {
				so, se := mustSplit(t, append([]string{"epic", "ls"}, c.args...)...)
				var got []string
				for _, id := range []string{waiting, finished} {
					if strings.Contains(so, id) {
						got = append(got, id)
					}
				}
				if strings.Join(got, " ") != strings.Join(c.want, " ") || se != "" {
					t.Errorf("epic ls %v lists %v, want %v and no note:\n%s%s", c.args, got, c.want, so, se)
				}
			}

			fe, _ := runErr(t, "epic", "ls", "--lane", "nope")
			if fe == nil || exitOf(fe) != 2 || fe.Kind != "unknown-lane" || len(fe.Candidates) != 6 || fe.Candidates[0] != b.active || strings.Contains(fe.Msg, "mistake") {
				t.Errorf("--lane nope = %+v, want unknown-lane with the board's lanes", fe)
			}
			writeBoardConfig(t, b.with(t, `active = "`+b.active+`"`, `active = "nope"`))
			if msg := errMsg(t, "epic", "ls", "--lane", "nope"); !strings.Contains(msg, "[epic.lanes]") || !strings.Contains(msg, "epic.lanes.active") {
				t.Errorf("--lane on a broken table does not name the key: %s", msg)
			}
		})
	}
}
