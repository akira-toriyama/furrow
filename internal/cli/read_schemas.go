// The JSON Schemas of what the reads print, for `furrow schema <read>`. They
// are derived from the view types, so a key cannot be printed and be missing
// here; this file adds what a type cannot say.

package cli

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/schema"
)

// readSchema is one read that `furrow schema` describes.
type readSchema struct {
	// name is the read as it is typed after `furrow`. A flag is in it when it
	// prints another kind of row; a flag that adds or drops keys is not, and has a
	// view of its own below.
	name string
	// list says that --json prints an array of the views.
	list bool
	// views holds the zero value of every type the read prints.
	views []any
	// when says, for each key that is not always there, when it is. A key inside
	// another is written with a dot. readSchemaText panics when this list and the
	// keys that are not required differ.
	when map[string]string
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
}

// schemaNames is what `furrow schema` takes: the three stored files, then the
// reads.
func schemaNames() []string {
	names := []string{"task", "meta", "epic"}
	for _, r := range readSchemas {
		names = append(names, r.name)
	}
	return names
}

// refineRead adds to the derived keys what holds on the board of a, the lanes a
// lane can be, and tells an epic's two sets of repos apart. A new struct with a
// `lane` panics here until it is listed, so that no lane is printed without its
// values. epics says that the read's signals are an epic's: a task never has one
// of those, nor an epic a task's.
func refineRead(a *app.App, epics bool) func(owner reflect.Type, key string, n *schema.Node) {
	return func(owner reflect.Type, key string, n *schema.Node) {
		switch key {
		case "lane":
			switch owner {
			case reflect.TypeFor[core.Task](), reflect.TypeFor[mentionRef](), reflect.TypeFor[hiddenLaneView](), reflect.TypeFor[laneCountView]():
				n.Enum = a.Cfg.Lanes
			case reflect.TypeFor[core.Epic](), reflect.TypeFor[unfiledGroupView]():
				n.Enum = a.EpicLanes().Order
			default:
				panic(fmt.Sprintf("read schemas: is the lane of %s a task's or an epic's?", owner))
			}
		case "in_next_lane":
			n.Enum = a.Cfg.Lanes
		case "code":
			n.Enum = slices.DeleteFunc(core.RevisitCodeList(), func(code string) bool {
				return strings.HasPrefix(code, "epic-") != epics
			})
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

// readSchemaText is the document `furrow schema <read>` prints.
func readSchemaText(a *app.App, r readSchema) string {
	shapes := make([]*schema.Node, 0, len(r.views))
	for _, v := range r.views {
		shapes = append(shapes, schema.Of(reflect.TypeOf(v), refineRead(a, r.name == "revisit --epics")))
	}
	n := schema.Union(shapes...)
	noted := noteOptional(n, "", r.when)
	if noted != len(r.when) {
		panic(fmt.Sprintf("read schemas: %s: `when` names %d keys, and %d of them are there and not required", r.name, len(r.when), noted))
	}

	command := "furrow " + r.name
	help := "furrow " + strings.SplitN(r.name, " --", 2)[0] + " --help"
	about := "What `" + command + " --json` prints; --ndjson prints it on one line."
	if r.list {
		about = "What `" + command + " --json` prints; --ndjson prints each element of the array on a line of its own."
		n = &schema.Node{Types: []string{"array"}, Items: n}
	}
	about += " It describes this version of furrow, on the board it was printed for: the values of a lane are the lanes in that board's config.toml. Every key is always there but those whose description says when, and null means no value. What the keys hold: `" + help + "`, and `furrow schema task` and `furrow schema epic` for the stored ones."
	if r.name == "show" {
		about += " Given an epic, show prints what `furrow schema epic show` describes."
	}
	return schemaText(n, []member{
		{"$schema", jsonLine("https://json-schema.org/draft/2020-12/schema")},
		{"title", jsonLine(command + " --json")},
		{"description", jsonLine(about)},
	}, "") + "\n"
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
		add("additionalProperties", "false")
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
