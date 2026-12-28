// The JSON Schemas of what the commands print with --json, for `furrow schema
// <command>`. They are derived from the view types, so a key cannot be printed
// and be missing here; this file adds what a type cannot say.

package cli

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/schema"
)

// readSchema is one command's output that `furrow schema` describes.
type readSchema struct {
	// name is the command as it is typed after `furrow`. A flag is in it when it
	// prints another kind of row; a flag that adds or drops keys is not, and has a
	// view of its own below. A write's envelope is named for what it is written
	// to, as no one command prints it.
	name string
	// list says that --json prints an array of the views.
	list bool
	// views holds the zero value of every type the command prints.
	views []any
	// when says, for each key that is not always there, when it is. A key inside
	// another is written with a dot. readSchemaText panics when this list and the
	// keys that are not required differ.
	when map[string]string
	// envelope says that the views are the keys every write prints (envelope),
	// beside which a write prints the events it reports.
	envelope bool
}

// taskEnvelope and epicEnvelope are the keys that envelope (output_mutation.go)
// prints for every write to a task and to an epic. The `before` of a task is
// null where the hot board did not hold it (unarchive). TestEveryWriteFitsItsEnvelope
// holds the two to what the writes print.
type taskEnvelope struct {
	Before  *taskRow `json:"before"`
	After   taskRow  `json:"after"`
	Changed []string `json:"changed"`
}

type epicEnvelope struct {
	Before  epicRow  `json:"before"`
	After   epicRow  `json:"after"`
	Changed []string `json:"changed"`
}

var readSchemas = []readSchema{
	{name: "ls", list: true, views: []any{listItemView{}}},
	{name: "ls --tree", list: true, views: []any{groupView{}, unfiledGroupView{}}},
	{name: "next", list: true, views: []any{actionableView{}}},
	{name: "search", list: true, views: []any{searchHitView{}, searchHitMatchesView{}}, when: map[string]string{
		"matches": "there only with --all-matches",
	}},
	{name: "show", views: []any{showTaskView{}, backlinkView{}, metaView{}, metaBacklinkView{}, outlineView{}, outlineBacklinkView{}}, when: map[string]string{
		"body":         "left out by --no-body and --outline",
		"handed_on_to": "left out by --no-body and --outline",
		"mentioned_by": "there only with --backlinks",
		"outline":      "there only with --outline",
	}},
	{name: "revisit", list: true, views: []any{revisitView{}}},
	{name: "revisit --epics", list: true, views: []any{epicRevisitView{}}},
	{name: "brief", views: []any{briefView{}}, when: map[string]string{
		"successor_resolved": "there only when no epic is active and the successor that a closed epic declared can be opened",
		"due_now":            "there only when a task is due today or overdue",
		"next_hidden":        "there only when the limit (-n, or its default) left tasks out of next",
		"lint":               "there only when furrow lint has an error to report",
	}},
	{name: "stats", views: []any{statsView{}}, when: map[string]string{
		"window":       "there only with --since or --until",
		"window.since": "there only with --since",
		"window.until": "there only with --until",
	}},
	{name: "epic ls", list: true, views: []any{epicView{}}},
	{name: "epic search", list: true, views: []any{epicSearchHitView{}, epicSearchHitMatchesView{}}, when: map[string]string{
		"matches": "there only with --all-matches",
	}},
	{name: "epic show", views: []any{epicDetailView{}, epicMetaView{}, epicOutlineView{}}, when: map[string]string{
		"body":    "left out by --no-body and --outline",
		"outline": "there only with --outline",
	}},
	{name: "board", views: []any{app.BoardInfo{}}, when: map[string]string{
		"git.commit":      "there only when the board's repo has a commit",
		"git.commit_time": "there only when the board's repo has a commit",
		"git.subject":     "there only when the board's repo has a commit with a message",
	}},
	// A change to what sync prints changes this schema with it: write the
	// copy again, `go test ./internal/cli -run TestReadSchemasMatchTheCommittedCopies
	// -update-schemas`, and say in `when` when a new key that is left out is there.
	{name: "sync", views: []any{syncOutput{}}, when: map[string]string{
		"local_only":                 "there only when the board is standalone and its branch tracks no upstream, so nothing was pulled or pushed",
		"committed_bodies":           "there only when the sync committed a body",
		"pending_bodies":             "there only when the sync left a changed body uncommitted",
		"pending_stash":              "there only when the stash holds an entry that git made for a rebase (autostash)",
		"pending_stash.copy":         "there only when it is true: this checkout has every change in the entry, so drop it and do not pop it",
		"cleared_rebase":             "there only when the sync cleared a dead rebase",
		"cleared_rebase.autostash":   "there only when the dead rebase held an autostash",
		"foreign_files":              "there only when .furrow/ holds a changed file that furrow does not own",
		"switches":                   "there only when the sync publishes an epic's activation",
		"incoming":                   "there only when the pull brought in a change to a task",
		"incoming.title":             "left out only for a shard with no title, which furrow does not write",
		"incoming.from":              "there only for kind moved (the lane it left) and refiled (the epic it left, left out for none)",
		"incoming.to":                "there only for kind moved (the lane it entered) and refiled (the epic it entered, left out for none)",
		"merged_shards":              "there only when the pull merged a shard that both sides had written",
		"unpublished":                "there only with --pull-only, when this checkout holds what the remote lacks",
		"unpublished.pending_bodies": "there only when a plain sync would leave a changed body uncommitted",
		"revisit":                    "there only when the sync succeeded and a revisit signal fired",
		"revisit.stale":              "there only when it holds an id",
		"revisit.epic-all-done":      "there only when it holds an id",
		"revisit.epic-stuck":         "there only when it holds an id",
		"revisit.epic-stale":         "there only when it holds an id",
		"revisit.epic-dep-done":      "there only when it holds an id",
		"lint":                       "there only when the board has a lint error, after a sync that succeeded or whose push was refused",
	}},
	{name: "doctor", views: []any{app.DoctorReport{}}},
	{name: "lint", list: true, views: []any{core.Problem{}}},
	{name: "envelope", views: []any{taskEnvelope{}}, envelope: true},
	{name: "epic envelope", views: []any{epicEnvelope{}}, envelope: true},
}

// schemaNames is what `furrow schema` takes: the three stored files, then the
// commands.
func schemaNames() []string {
	names := []string{"task", "meta", "epic"}
	for _, r := range readSchemas {
		names = append(names, r.name)
	}
	return names
}

// laneValues is what a lane can be on the board a schema is printed for: the
// lanes in its config.toml, then those its tasks and epics are in that
// config.toml does not name (app.StrayLanes), which a read prints all the same.
type laneValues struct {
	tasks, strayTasks []string
	epics, strayEpics []string
	// epicsMistaken says that [epic.lanes] has a mistake: until it is fixed the
	// epic lanes are furrow's defaults, and lint reports the table, not an epic
	// in a lane the defaults leave out (App.Lint).
	epicsMistaken bool
}

// boardLanes is the laneValues of a, read off its tasks and epics where there is
// a board. A board whose tasks do not load gives its config's lanes: no read
// prints a row from it either.
func boardLanes(a *app.App, found bool) laneValues {
	v := laneValues{tasks: a.Cfg.Lanes, epics: a.EpicLanes().Order, epicsMistaken: a.EpicLanesMistake() != ""}
	if found {
		v.strayTasks, v.strayEpics, _ = a.StrayLanes()
	}
	return v
}

// refineLane gives n the values of a lane, and says why the stray ones are
// there: which row is in them, outside what, and what reports it.
func refineLane(n *schema.Node, lanes, stray []string, which, outside, why string) {
	n.Enum = append(slices.Clip(lanes), stray...)
	if len(stray) > 0 {
		n.Description = fmt.Sprintf("%s here is in a lane that %s (%s): %s", which, outside, strings.Join(stray, ", "), why)
	}
}

// holdsLane says that a lane is among the keys r prints. Its values are the
// board's, so only such a schema needs one: the others are the same on every
// board, or none.
func (r readSchema) holdsLane() bool {
	laned := false
	for _, v := range r.views {
		schema.Of(reflect.TypeOf(v), func(_ reflect.Type, key string, _ *schema.Node) {
			laned = laned || key == "lane"
		})
	}
	return laned
}

// refineRead adds to the derived keys what holds on the board of a, the lanes a
// lane can be, and the values of the other closed vocabularies, and tells an
// epic's two sets of repos apart. A new struct with a `lane` panics here until it
// is listed, so that no lane is printed without its values. read is the name of
// the schema: a problem's codes are doctor's or lint's, and the signals of
// `revisit --epics` are an epic's, which a task never has, nor an epic a task's.
func refineRead(a *app.App, lanes laneValues, read string) func(owner reflect.Type, key string, n *schema.Node) {
	return func(owner reflect.Type, key string, n *schema.Node) {
		switch key {
		case "lane":
			switch owner {
			case reflect.TypeFor[core.Task](), reflect.TypeFor[mentionRef](), reflect.TypeFor[hiddenLaneView](), reflect.TypeFor[laneCountView]():
				refineLane(n, lanes.tasks, lanes.strayTasks, "a task", "config.toml does not name", "furrow lint reports it as unknown-lane")
			case reflect.TypeFor[core.Epic](), reflect.TypeFor[unfiledGroupView]():
				outside, why := "config.toml does not name", "furrow lint reports it as epic-unknown-lane"
				if lanes.epicsMistaken {
					outside, why = "furrow's default epic lanes leave out", "[epic.lanes] in config.toml has a mistake, which furrow lint reports as config-clamp, and until it is fixed the defaults are in force"
				}
				refineLane(n, lanes.epics, lanes.strayEpics, "an epic", outside, why)
			default:
				panic(fmt.Sprintf("read schemas: is the lane of %s a task's or an epic's?", owner))
			}
		case "in_next_lane":
			n.Enum = a.Cfg.Lanes
		case "code":
			switch {
			case owner == reflect.TypeFor[core.Problem]() && read == "doctor":
				n.Enum = app.Vocabularies()["doctor-codes"]
			case owner == reflect.TypeFor[core.Problem]():
				n.Enum = core.LintCodeList()
			default:
				n.Enum = slices.DeleteFunc(core.RevisitCodeList(), func(code string) bool {
					return strings.HasPrefix(code, "epic-") != (read == "revisit --epics")
				})
			}
		case "severity":
			if owner == reflect.TypeFor[core.Problem]() {
				n.Enum = []string{core.SevError, core.SevWarn}
				if read == "doctor" {
					n.Enum = append(n.Enum, app.SevInfo)
				}
			}
		case "kind":
			if owner == reflect.TypeFor[app.IncomingChange]() {
				n.Enum = app.IncomingKindList()
			}
		case "mode":
			if owner == reflect.TypeFor[app.BoardInfo]() {
				n.Enum = config.Modes()
			}
		case "layout":
			if owner == reflect.TypeFor[app.BoardInfo]() {
				n.Enum = app.Layouts()
			}
		case "type":
			if owner == reflect.TypeFor[config.MetaKey]() {
				n.Enum = config.MetaTypes()
			}
		case "anchor":
			n.Format = "date"
		case "repos":
			if owner == reflect.TypeFor[epicReposView]() {
				n.Description = "the repos the epic belongs to: those of all its tasks, whatever their lane"
			}
		case "slot_repos":
			n.Description = "the repos the epic takes a slot in, which [epic].max_active_per_repo limits: those of its tasks that are not done, shelved or dropped. Only an epic in the active lane is counted; for any other, these are the slots it would take there"
		}
	}
}

// readSchemaText is the document `furrow schema <command>` prints.
func readSchemaText(a *app.App, lanes laneValues, r readSchema) string {
	shapes := make([]*schema.Node, 0, len(r.views))
	for _, v := range r.views {
		shapes = append(shapes, schema.Of(reflect.TypeOf(v), refineRead(a, lanes, r.name)))
	}
	laned := r.holdsLane()
	n := schema.Union(shapes...)
	noted := noteOptional(n, "", r.when)
	if noted != len(r.when) {
		panic(fmt.Sprintf("read schemas: %s: `when` names %d keys, and %d of them are there and not required", r.name, len(r.when), noted))
	}

	title := "furrow " + r.name + " --json"
	var about string
	switch {
	case r.envelope:
		title, about = envelopeAbout(r.name)
		n.Open = true
	case r.list:
		about = "What `" + title + "` prints; --ndjson prints each element of the array on a line of its own."
		n = &schema.Node{Types: []string{"array"}, Items: n}
	default:
		about = "What `" + title + "` prints; --ndjson prints it on one line."
	}
	if !r.envelope {
		about += " It describes this version of furrow"
		if laned {
			about += ", on the board it was printed for: the values of a lane are that board's lanes"
		}
		about += ". Every key is always there but those whose description says when, and null means no value. What the keys hold: `furrow " + strings.SplitN(r.name, " --", 2)[0] + " --help`"
		if laned {
			about += ", and `furrow schema task` and `furrow schema epic` for the stored ones"
		}
		about += "."
	}
	if r.name == "show" {
		about += " Given an epic, show prints what `furrow schema epic show` describes."
	}
	return schemaText(n, []member{
		{"$schema", jsonLine("https://json-schema.org/draft/2020-12/schema")},
		{"title", jsonLine(title)},
		{"description", jsonLine(about)},
	}, "") + "\n"
}

// envelopeAbout is the title and the description of the envelope that a write
// to a task (`envelope`) or to an epic (`epic envelope`) prints.
func envelopeAbout(name string) (title, about string) {
	entity, row, events := "a task", "task", "`appended`, `unblocked`"
	others := "a -q selection without --yes prints {dry_run, tasks}, add prints the task it made, and rm, archive, tidy and apply a report of their own"
	if strings.HasPrefix(name, "epic ") {
		entity, row, events = "an epic", "epic", "`appended`, `opened`"
		others = "`epic set --anchor` that re-dates a follower prints {dry_run, anchor_move} until --yes, epic add prints the epic it made, and epic rm a report of its own"
	}
	return "the envelope that a write to " + entity + " prints with --json",
		"What a write to " + entity + " prints with --json: {before, after, changed}, the " + row + " before and after the write and the keys of the fields it changed. " +
			"A command whose Use says <id>... prints an array of them, and --ndjson one on each line; one that takes one id prints one. Instead of it, " + others + ". " +
			"It describes this version of furrow, on the board it was printed for: the values of a lane are that board's lanes. " +
			"The keys named here are always there, and null means no value; what a row's keys hold: `furrow schema " + row + "`. " +
			"Beside them a write prints the keys of the events it reports (" + events + "), each there only when its event happened, as the write's --help says."
}

// noteOptional writes when's text on each key that is not required, and
// returns how many it wrote.
func noteOptional(n *schema.Node, at string, when map[string]string) (noted int) {
	if n == nil {
		return 0
	}
	noted = noteOptional(n.Items, at, when) + noteOptional(n.Values, at, when)
	for _, p := range n.Properties {
		if !p.Required {
			text, ok := when[at+p.Name]
			if !ok {
				panic(fmt.Sprintf("read schemas: %q is not always there; say in `when` when it is", at+p.Name))
			}
			p.Description = text
			noted++
		}
		noted += noteOptional(p.Node, at+p.Name+".", when)
	}
	return noted
}

// member is one key of a JSON object that schemaText writes: value is JSON.
type member struct{ key, value string }

// schemaText writes n as the documents in internal/schema are written: an
// object with properties takes a line for each, and anything else one line.
func schemaText(n *schema.Node, head []member, indent string) string {
	members := head
	add := func(key, value string) { members = append(members, member{key, value}) }

	if len(n.Types) == 1 {
		add("type", jsonLine(n.Types[0]))
	} else {
		add("type", jsonLine(n.Types))
	}
	if n.Format != "" {
		add("format", jsonLine(n.Format))
	}
	if n.Enum != nil {
		values := make([]any, 0, len(n.Enum)+1)
		for _, v := range n.Enum {
			values = append(values, v)
		}
		if n.Nullable() {
			values = append(values, nil)
		}
		add("enum", jsonLine(values))
	}
	if n.Description != "" {
		add("description", jsonLine(n.Description))
	}
	inner := indent + "  "
	if n.Items != nil {
		add("items", schemaText(n.Items, nil, inner))
	}
	if n.Values != nil {
		add("additionalProperties", schemaText(n.Values, nil, inner))
	}
	if n.Properties != nil {
		add("additionalProperties", map[bool]string{false: "false", true: "true"}[n.Open])
		required := []string{}
		properties := make([]member, 0, len(n.Properties))
		for _, p := range n.Properties {
			if p.Required {
				required = append(required, p.Name)
			}
			properties = append(properties, member{p.Name, schemaText(p.Node, nil, inner+"  ")})
		}
		add("required", jsonLine(required))
		add("properties", objectText(properties, inner, true))
	}
	return objectText(members, indent, len(head) > 0 || hasProperties(n))
}

func hasProperties(n *schema.Node) bool {
	return n != nil && (n.Properties != nil || hasProperties(n.Items) || hasProperties(n.Values))
}

func objectText(members []member, indent string, tall bool) string {
	texts := make([]string, 0, len(members))
	for _, m := range members {
		texts = append(texts, jsonLine(m.key)+": "+m.value)
	}
	if !tall {
		return "{ " + strings.Join(texts, ", ") + " }"
	}
	return "{\n" + indent + "  " + strings.Join(texts, ",\n"+indent+"  ") + "\n" + indent + "}"
}
