package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/app"
	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/spf13/cobra"
)

// batchLine is one NDJSON object of `add --batch`. Pointers and nil slices
// tell "absent" from "present and empty": an absent scalar falls back to the
// shared flag, `"unfiled": true` means no epic on purpose (add's `--unfiled`;
// an empty `"epic": ""` is refused, as `-e ”` is), and a list field unions
// with the flag's values.
type batchLine struct {
	Key       *string      `json:"key"`
	Title     string       `json:"title"`
	Lane      *string      `json:"lane"`
	Priority  *int         `json:"priority"`
	Value     *int         `json:"value"`
	Effort    *int         `json:"effort"`
	Labels    []string     `json:"labels"`
	Repos     []string     `json:"repos"`
	Draft     *bool        `json:"draft"`
	Assignee  *string      `json:"assignee_repo"`
	Epic      *string      `json:"epic"`
	Unfiled   *bool        `json:"unfiled"`
	Deps      []string     `json:"deps"`
	Refs      []string     `json:"refs"`
	Body      *string      `json:"body"`
	Checklist []batchCheck `json:"checklist"`
	Start     *string      `json:"start"`
	Due       *string      `json:"due"`
	Repeat    *string      `json:"repeat"`
	Follows   *string      `json:"follows"`
}

// batchCheck is one checklist entry of a batch line: a JSON string is an
// unticked item (the `--check` spelling), and the shard's own item object
// {"text", "done"} seeds the tick too — a board exported with its ticks reads
// back with them. The object is decoded strictly: a key the shard's item does
// not have is exit 2, the batch's rule for an unknown field. Neither form is
// a shard read — the caller's input is decoded into its own struct, the same
// shape as the line itself (see scripts/check-marshal-singlepath.sh).
type batchCheck core.ChecklistItem

func (c *batchCheck) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		*c = batchCheck{Text: text}
		return nil
	}
	var obj struct {
		Text *string `json:"text"`
		Done *bool   `json:"done"`
	}
	// DisallowUnknownFields matches keys case-insensitively (encoding/json's
	// rule), which let {"TEXT": ...} through while a top-level "Title" was
	// refused; the keys are checked by their exact spelling first (t-xm83).
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return fmt.Errorf("checklist entry %s: want a string or {\"text\": ..., \"done\": true|false}", strings.TrimSpace(string(data)))
	}
	if k := repeatedKey(data); k != "" {
		return fmt.Errorf("checklist entry %s: the key %q is written twice; keep one", strings.TrimSpace(string(data)), k)
	}
	for k := range keys {
		if k != "text" && k != "done" {
			return fmt.Errorf("checklist entry %s: unknown key %q (want \"text\" and optionally \"done\")", strings.TrimSpace(string(data)), k)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&obj); err != nil {
		return fmt.Errorf("checklist entry %s: want a string or {\"text\": ..., \"done\": true|false}", strings.TrimSpace(string(data)))
	}
	if obj.Text == nil {
		return fmt.Errorf("checklist entry %s: the item object needs \"text\"", strings.TrimSpace(string(data)))
	}
	*c = batchCheck{Text: *obj.Text, Done: obj.Done != nil && *obj.Done}
	return nil
}

// batchFields is the closed field vocabulary — the JSON names of batchLine.
// An unknown field is exit 2 with this list in candidates (config set's
// rule: a typo must not silently create a task without the field).
var batchFields = []string{"key", "title", "lane", "priority", "value", "effort", "labels", "repos", "draft", "assignee_repo", "epic", "unfiled", "deps", "refs", "body", "checklist", "start", "due", "repeat", "follows"}

// batchWants is what the value of a batch field must be, in JSON's words.
func batchWants(field string) string {
	switch field {
	case "priority", "value", "effort":
		return "an integer"
	case "draft", "unfiled":
		return "true or false"
	case "labels", "repos", "deps", "refs":
		return "a list of strings"
	case "checklist":
		return "a list of strings and {\"text\": ..., \"done\": true|false} objects"
	}
	return "a string"
}

// batchTypeErr says which field of a line that did not decode holds a value of
// the wrong type, and what to write there. The decoder's own message names Go
// types. A checklist entry's message is batchCheck's and passes through.
func batchTypeErr(lineNo int, fields map[string]json.RawMessage, err error) error {
	for _, name := range batchFields {
		value, ok := fields[name]
		if !ok {
			continue
		}
		// Not json.Marshal, which writes `<` as \u003c: batchCheck quotes the
		// entry it refuses, and that must read as the caller typed it.
		var l batchLine
		ferr := json.Unmarshal([]byte(`{"`+name+`":`+string(value)+`}`), &l)
		if ferr == nil {
			continue
		}
		if name == "checklist" && value[0] == '[' {
			return core.Validationf("", "--batch line %d: %v", lineNo, ferr)
		}
		return core.Validationf("", "--batch line %d: %q must be %s, got %s", lineNo, name, batchWants(name), clipValue(string(value)))
	}
	return core.Validationf("", "--batch line %d: %v", lineNo, err)
}

// clipValue shortens a JSON value a refusal quotes: a line may carry a body.
func clipValue(s string) string {
	const most = 60
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}

// repeatedKey is the first key a JSON object writes twice, "" when it writes
// none. The decoder keeps the last of the two and says nothing, and which one
// was meant is not furrow's to guess.
func repeatedKey(object []byte) string {
	dec := json.NewDecoder(bytes.NewReader(object))
	if _, err := dec.Token(); err != nil { // the opening brace
		return ""
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return ""
		}
		if seen[key] {
			return key
		}
		seen[key] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return ""
		}
	}
	return ""
}

// addFromBatch reads NDJSON from src ("-" = stdin, else a path), merges each
// line over the shared flags, and creates every task in one write through
// app.AddBatch. stdout is the created tasks (each with its key in JSON);
// the stderr notes are the same ones every add path prints.
func addFromBatch(cmd *cobra.Command, a *app.App, lock func() error, src string, shared app.AddOpts) error {
	var data []byte
	var err error
	if src == "-" {
		if data, err = readStdin(cmd); err != nil {
			return err
		}
	} else if data, err = os.ReadFile(src); err != nil { // #nosec G304 -- the path is the caller's own --batch argument, read once and never written
		return core.Validationf("", "--batch: %v", err)
	}
	specs, err := parseBatch(bytes.NewReader(data), shared)
	if err != nil {
		return err
	}
	if len(specs) == 0 {
		return core.Validationf("", "--batch: no task objects in the input")
	}
	if err := lock(); err != nil { // the input is read: take the board lock for the write
		return err
	}
	created, keys, err := a.AddBatch(specs)
	if err != nil {
		return err
	}
	// A line's own estimate is noted under its line; the flags' — the same
	// pointer on every line that names none — once, as the flag form's is.
	flagNoted := map[string]bool{}
	for i := range created {
		for _, c := range []struct {
			field               string
			asked, flag, stored *int
		}{
			{"value", specs[i].Value, shared.Value, created[i].Value},
			{"effort", specs[i].Effort, shared.Effort, created[i].Effort},
		} {
			where := fmt.Sprintf("--batch line %d: ", specs[i].Line)
			if c.asked == c.flag {
				if flagNoted[c.field] {
					continue
				}
				flagNoted[c.field], where = true, ""
			}
			warnClampAt(where, c.field, c.asked, c.stored)
		}
	}
	// A line that asked for a draft itself (`"draft": true`) got what it asked
	// for, like the flag: only the others count.
	unasked := 0
	for i := range created {
		if len(created[i].Repos) == 0 && !specs[i].Draft {
			unasked++
		}
	}
	warnDrafted(a, false, unasked)
	// Only the lines that named no epic of their own inherited the active one;
	// a line with an explicit epic is exactly the `-e` case and must not be
	// disclosed as inherited (a batch of 100 filed lines used to print the
	// note, naming the last line's epic as "the active epic").
	var inherited []core.Task
	for i := range created {
		if specs[i].Epic == "" && !specs[i].NoEpic {
			inherited = append(inherited, created[i])
		}
	}
	noteInheritedEpic(cmd, inherited)
	// Likewise only the lines that named no assignee repo, on the line or by
	// the shared flag, had one derived.
	var derived []core.Task
	for i := range created {
		if specs[i].AssigneeRepo == "" {
			derived = append(derived, created[i])
		}
	}
	noteDelegatedHere(app.AddOpts{}, derived)
	warns := noteRepeatBinds(a, created)
	views := make([]addedTaskView, 0, len(created))
	for i := range created {
		views = append(views, newAddedTaskView(created[i], keys[i], warns[i]))
	}
	emitList(views, func() { printTaskTable(a, created) })
	return nil
}

// parseBatch decodes NDJSON into batch specs. Each line is checked against the
// field vocabulary BEFORE it is decoded, so a misspelled field is named with
// its line number rather than silently ignored.
func parseBatch(r io.Reader, shared app.AddOpts) ([]app.BatchSpec, error) {
	var specs []app.BatchSpec
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), batchLineMax) // a body rides the line
	lineNo := 0
	for sc.Scan() {
		lineNo++
		raw := strings.TrimSpace(sc.Text())
		if lineNo == 1 {
			raw = strings.TrimPrefix(raw, "\uFEFF") // an editor's byte-order mark is not line 1's first field
		}
		if raw == "" {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			if json.Valid([]byte(raw)) {
				return nil, core.Validationf("", "--batch line %d: not a JSON object, one task per line: got %s", lineNo, clipValue(raw))
			}
			return nil, core.Validationf("", "--batch line %d: not a JSON object: %v", lineNo, err)
		}
		var unknown []string
		for k := range fields {
			if !slices.Contains(batchFields, k) {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, &core.Error{
				Code:       core.CodeValidation,
				Kind:       core.KindValidation,
				Msg:        fmt.Sprintf("--batch line %d: unknown field(s) %s (valid: %s)", lineNo, strings.Join(unknown, ", "), strings.Join(batchFields, ", ")),
				Candidates: append([]string(nil), batchFields...),
			}
		}
		if k := repeatedKey([]byte(raw)); k != "" {
			return nil, core.Validationf("", "--batch line %d: the key %q is written twice; keep one", lineNo, k)
		}
		var l batchLine
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			return nil, batchTypeErr(lineNo, fields, err)
		}
		if strings.TrimSpace(l.Title) == "" {
			return nil, core.Validationf("", "--batch line %d: title is required", lineNo)
		}
		// The line's epic follows the flags' grammar: an empty epic is never
		// the spelling of "none", and a line names an epic or no epic, not both.
		switch {
		case l.Epic != nil && strings.TrimSpace(*l.Epic) == "":
			return nil, core.Validationf("", "--batch line %d: \"epic\" is empty; name the epic, or write \"unfiled\": true to create the task in none", lineNo)
		case l.Epic != nil && l.Unfiled != nil && *l.Unfiled:
			return nil, core.Validationf("", "--batch line %d: \"epic\" and \"unfiled\": true say two different things about the task's epic; write one", lineNo)
		}
		// A scalar the line names replaces the shared flag's, so an empty one
		// would be a clear by another spelling: the flags refuse it, and so
		// does the line. An empty `key`, which has no flag, names nothing.
		for _, f := range []struct {
			name  string
			value *string
		}{{"key", l.Key}, {"lane", l.Lane}, {"body", l.Body}, {"assignee_repo", l.Assignee}, {"start", l.Start}, {"due", l.Due}, {"repeat", l.Repeat}, {"follows", l.Follows}} {
			if f.value != nil && strings.TrimSpace(*f.value) == "" {
				return nil, core.Validationf("", "--batch line %d: %q is empty; give it a value or leave the key out", lineNo, f.name)
			}
		}
		key := ""
		if l.Key != nil {
			key = *l.Key
		}
		specs = append(specs, app.BatchSpec{Key: key, AddSpec: app.AddSpec{Title: l.Title, AddOpts: l.merge(shared), Line: lineNo}})
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return nil, core.Validationf("", "--batch line %d is longer than the %d MiB a line may carry; give that task its body with `furrow add --body-file` instead", lineNo+1, batchLineMax/(1024*1024))
		}
		return nil, core.Internalf("", "--batch: reading input: %v", err)
	}
	return specs, nil
}

// merge lays the line's fields over the shared flags: a present scalar
// replaces, a list unions (flag values first). The epic is one choice with two
// spellings, so either on the line replaces whichever the flags gave: a
// line's `epic` files it there under a shared --unfiled, and a line's
// `"unfiled": true` leaves it in none under a shared -e.
func (l batchLine) merge(shared app.AddOpts) app.AddOpts {
	o := shared
	if l.Lane != nil {
		o.Lane = *l.Lane
	}
	if l.Priority != nil {
		p := *l.Priority
		o.Priority = &p
	}
	if l.Value != nil {
		v := *l.Value
		o.Value = &v
	}
	if l.Effort != nil {
		e := *l.Effort
		o.Effort = &e
	}
	if l.Draft != nil {
		o.Draft = *l.Draft
	}
	if l.Assignee != nil {
		o.AssigneeRepo = *l.Assignee
	}
	if l.Epic != nil {
		o.Epic, o.NoEpic = *l.Epic, false
	}
	if l.Unfiled != nil {
		o.NoEpic = *l.Unfiled
		if *l.Unfiled {
			o.Epic = ""
		}
	}
	if l.Body != nil {
		o.Body = *l.Body
	}
	if l.Start != nil {
		o.Start = *l.Start
	}
	if l.Due != nil {
		o.Due = *l.Due
	}
	if l.Repeat != nil {
		o.Repeat = *l.Repeat
	}
	if l.Follows != nil {
		o.Follows = *l.Follows
	}
	o.Labels = unionStrings(shared.Labels, l.Labels)
	o.Repos = unionStrings(shared.Repos, l.Repos)
	o.Deps = unionStrings(shared.Deps, l.Deps)
	o.Refs = unionStrings(shared.Refs, l.Refs)
	o.Checklist = unionChecks(shared.Checklist, l.Checklist)
	return o
}

// unionChecks is unionStrings for checklist items, keyed by text: the flag's
// items first, then the line's entries whose text the FLAG did not already
// give — an entry repeating a flag's text adds nothing, tick included, exactly
// as a repeated label adds nothing. The line's own entries are kept as
// written, duplicates and ticks included: a checklist exported with `show
// --json` reads back with every row (t-xm83; `add --check a --check a` keeps
// both too). nil in, nil out, for the same reason as unionStrings.
// batchLineMax is the longest NDJSON line add --batch reads; a body past it
// belongs in --body-file.
const batchLineMax = 4 * 1024 * 1024

func unionChecks(a []core.ChecklistItem, b []batchCheck) []core.ChecklistItem {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := append([]core.ChecklistItem(nil), a...)
	for _, c := range b {
		if !slices.ContainsFunc(a, func(it core.ChecklistItem) bool { return it.Text == c.Text }) {
			out = append(out, core.ChecklistItem(c))
		}
	}
	return out
}

// unionStrings appends b's entries not already in a, order preserved; nil in,
// nil out, so an absent list stays "unset" for the app's blank-value checks.
func unionStrings(a, b []string) []string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := append([]string(nil), a...)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
