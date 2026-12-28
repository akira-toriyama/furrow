package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/config"
	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// The board's own items on a task or an epic (core.MetaValues) are written
// here, and only here: every write that sets one — add, add --batch, set,
// epic add, epic set — turns what it was given into values through
// metaFromFlags or checkMetaValues, so a key the board does not define and a
// value of another type are refused the same way on every path, before
// anything is written. A removal (--rm-meta) is not checked: a key whose
// definition went away must still be removable, and a write of anything else
// to a record that still holds one goes through.

// metaFromFlags reads the `--meta key=value` flags of a write, as typed (key
// -> the text after the first "="), into values of the types the board
// defines: a string's text as it is (commas, spaces and an empty text
// included), any other type's text as JSON. nil for no flags.
func (a *App) metaFromFlags(id string, flags map[string]string) (core.MetaValues, error) {
	if len(flags) == 0 {
		return nil, nil
	}
	out := make(core.MetaValues, len(flags))
	for _, k := range slices.Sorted(maps.Keys(flags)) {
		def, err := a.metaKey(id, k)
		if err != nil {
			return nil, err
		}
		text := flags[k]
		if def.Type == config.MetaString {
			v, err := core.StringMetaValue(text)
			if err != nil {
				return nil, core.Internalf(id, "encode --meta %s: %v", k, err)
			}
			out[k] = v
			continue
		}
		v, err := core.CanonicalMetaValue([]byte(text))
		if err != nil || core.MetaType(v) != def.Type {
			return nil, metaTypeErr(id, k, def.Type, flagExample(k, def.Type, text))
		}
		out[k] = v
	}
	return out, nil
}

// checkMetaValues is metaFromFlags for values that arrived as JSON (a batch
// line's "meta" object): each key must be defined and each value of its type.
// It puts each value in its canonical form, in place.
func (a *App) checkMetaValues(id string, vals core.MetaValues) error {
	for _, k := range slices.Sorted(maps.Keys(vals)) {
		def, err := a.metaKey(id, k)
		if err != nil {
			return err
		}
		v, err := core.CanonicalMetaValue(vals[k])
		if err != nil || core.MetaType(v) != def.Type {
			return metaTypeErr(id, k, def.Type, jsonExample(k, def.Type))
		}
		vals[k] = v
	}
	return nil
}

// metaKey is the board's definition of key, or the refusal of a key it does
// not define. The candidates are the keys it does; with none, the message
// says how to define this one. With some, it does not: the key that missed is
// most often a typo, which a copied command would define.
func (a *App) metaKey(id, key string) (config.MetaKey, error) {
	if def, ok := a.Cfg.MetaKeys[key]; ok {
		return def, nil
	}
	if strings.TrimSpace(key) == "" {
		return config.MetaKey{}, core.Validationf(id, "--meta key must not be empty")
	}
	defined := slices.Sorted(maps.Keys(a.Cfg.MetaKeys))
	if !config.MetaKeyDefinable(key) {
		err := core.Validationf(id, `meta key %q cannot be defined: a key holds no "=" and no "." — use a name without them`, key)
		err.Candidates = defined
		return config.MetaKey{}, err
	}
	if len(defined) == 0 {
		return config.MetaKey{}, core.Validationf(id,
			"unknown meta key %q: this board defines none yet — define it first: `%s`", key, MetaDefineCommand(key, config.MetaString))
	}
	return config.MetaKey{}, &core.Error{
		Code: core.CodeValidation, Kind: core.KindValidation, Subject: id,
		Msg: fmt.Sprintf("unknown meta key %q (this board defines: %s) — `furrow config set meta.<key>.type <type>` defines a new one",
			key, strings.Join(defined, ", ")),
		Candidates: defined,
	}
}

// MetaDefineCommand is the command that defines key as typ (a type, or a
// <placeholder>): `furrow config set meta.<key>.type <typ>`, the key's
// setting one shell word, since a key may hold a space or a quote. It is for
// a key that can be defined (config.MetaKeyDefinable): `config set` refuses
// any other.
func MetaDefineCommand(key, typ string) string {
	return "furrow config set " + core.ShellQuote("meta."+key+".type") + " " + typ
}

// RmMetaFlag is `--rm-meta <key>`, the key one shell word.
func RmMetaFlag(key string) string { return "--rm-meta " + core.ShellQuote(key) }

// MetaWriteCommands is the commands that put flag (RmMetaFlag, or a --meta
// flag) on each of tasks and epics: one `furrow set` for the tasks, and a
// `furrow epic set` for each epic, which takes one id — a loop for several.
func MetaWriteCommands(flag string, tasks, epics []string) []string {
	words := func(ids []string) string {
		out := make([]string, len(ids))
		for i, id := range ids {
			out[i] = core.ShellQuote(id)
		}
		return strings.Join(out, " ")
	}
	var cmds []string
	if len(tasks) > 0 {
		cmds = append(cmds, "furrow set "+words(tasks)+" "+flag)
	}
	switch len(epics) {
	case 0:
	case 1:
		cmds = append(cmds, "furrow epic set "+words(epics)+" "+flag)
	default:
		cmds = append(cmds, "for e in "+words(epics)+`; do furrow epic set "$e" `+flag+"; done")
	}
	return cmds
}

// commandList joins MetaWriteCommands as a message names them: "`a` and `b`".
func commandList(cmds []string) string {
	return "`" + strings.Join(cmds, "` and `") + "`"
}

// metaTypeErr refuses a value that is not of its key's type, with a write
// that is.
func metaTypeErr(id, key, typ, example string) error {
	how := "as JSON"
	if typ == config.MetaString {
		how = "as a JSON string"
	}
	return core.Validationf(id, "meta key %q is %s %s: write it %s — %s", key, article(typ), typ, how, example)
}

func article(typ string) string {
	if strings.ContainsRune("aeiou", rune(typ[0])) {
		return "an"
	}
	return "a"
}

// flagExample is a --meta flag that writes a value of typ, quoted for a
// shell. An array's carries what was typed, when that was one value: `--meta
// paths=docs` is answered with `--meta 'paths=["docs"]'`.
func flagExample(key, typ, text string) string {
	v := map[string]string{
		"number":  "1.5",
		"boolean": "true",
		"array":   `["docs"]`,
		"object":  `{"a":1}`,
	}[typ]
	if typ == "array" && text != "" && !strings.HasPrefix(strings.TrimSpace(text), "[") {
		one, err := core.CanonicalMetaValue([]byte(text))
		if err != nil {
			one, _ = core.StringMetaValue(text)
		}
		v = "[" + string(one) + "]"
	}
	return "--meta " + core.ShellQuote(key+"="+v)
}

// jsonExample is flagExample for a batch line's "meta" object.
func jsonExample(key, typ string) string {
	v := map[string]string{
		config.MetaString: `"rain"`,
		"number":          "1.5",
		"boolean":         "true",
		"array":           `["docs"]`,
		"object":          `{"a":1}`,
	}[typ]
	k, _ := core.StringMetaValue(key)
	return `"meta": {` + string(k) + ": " + v + "}"
}

// applyMeta is the meta a record ends with after a write: the removals first,
// then what was set, so a key in both ends with the value it was given (the
// order labelDelta keeps for a pair). cur is not changed; the result is nil
// when it holds nothing.
func applyMeta(cur core.MetaValues, set core.MetaValues, rm []string) core.MetaValues {
	out := cur.Clone()
	for _, k := range rm {
		delete(out, k)
	}
	if len(set) > 0 && out == nil {
		out = core.MetaValues{}
	}
	maps.Copy(out, set)
	return out
}

// lintMeta is the two findings about the meta values a board holds, both
// warns and ONE per key (epic-unknown-lane's count: the fix is one edit to the
// config, or one --rm-meta per record), with id "board":
//   - unknown-meta-key: a key the board does not define (its table was
//     deleted, or the value came in by hand or from a clone with another
//     config.toml). It reads as it is and can no longer be written; define it,
//     or remove it from each record.
//   - meta-type: a value whose type is not the one its key defines (the
//     type changed after it was written). It reads as it is too.
//
// Each names the commands that do it, keys quoted for a shell and every id in
// them (MetaWriteCommands): a fix named by flag alone left the commands to be
// spelled from the ids (t-2jx4). Neither stops a read or a write. archive/ is
// not looked at: a record there cannot be written, so a finding about it could
// never go away.
func (a *App) lintMeta(idx *core.Index, epics []core.Epic) []core.Problem {
	type holders struct{ tasks, epics []string }
	undefined := map[string]*holders{} // key -> the records holding it
	mistyped := map[string]*holders{}
	visit := func(id string, epic bool, m core.MetaValues) {
		for k, v := range m {
			def, ok := a.Cfg.MetaKeys[k]
			by := undefined
			switch {
			case !ok:
			case core.MetaType(v) != def.Type:
				by = mistyped
			default:
				continue
			}
			h := by[k]
			if h == nil {
				h = &holders{}
				by[k] = h
			}
			if epic {
				h.epics = append(h.epics, id)
			} else {
				h.tasks = append(h.tasks, id)
			}
		}
	}
	for i := range idx.Tasks {
		visit(idx.Tasks[i].ID, false, idx.Tasks[i].Meta)
	}
	for i := range epics {
		visit(epics[i].ID, true, epics[i].Meta)
	}
	// The ids in order, and the commands that write flag on each of them.
	named := func(h *holders, flag string) (string, string) {
		slices.Sort(h.tasks)
		slices.Sort(h.epics)
		return nameSome(slices.Sorted(slices.Values(slices.Concat(h.tasks, h.epics)))),
			commandList(MetaWriteCommands(flag, h.tasks, h.epics))
	}
	var ps []core.Problem
	for _, k := range slices.Sorted(maps.Keys(undefined)) {
		ids, rm := named(undefined[k], RmMetaFlag(k))
		if !config.MetaKeyDefinable(k) {
			ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "unknown-meta-key", ID: "board", Msg: fmt.Sprintf(
				`meta key %q is on %s, and config.toml cannot define it (a key holds no "=" and no "."), so it can no longer be written — remove it from each (%s)`,
				k, ids, rm)})
			continue
		}
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "unknown-meta-key", ID: "board", Msg: fmt.Sprintf(
			"meta key %q is on %s, and config.toml does not define it, so it can no longer be written — define it (`%s`) or remove it from each (%s)",
			k, ids, MetaDefineCommand(k, "<type>"), rm)})
	}
	for _, k := range slices.Sorted(maps.Keys(mistyped)) {
		typ := a.Cfg.MetaKeys[k].Type
		ids, write := named(mistyped[k], "--meta "+core.ShellQuote(k+"=<"+typ+">"))
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "meta-type", ID: "board", Msg: fmt.Sprintf(
			"meta key %q is %s %s in config.toml, and the value on %s is not — write it again as %s %s (%s), or change the key's type (`%s`)",
			k, article(typ), typ, ids, article(typ), typ, write, MetaDefineCommand(k, "<type>"))})
	}
	return ps
}
