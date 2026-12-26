package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/config"
	"github.com/akira-toriyama/furrow/v11/internal/core"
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
	if len(defined) == 0 {
		return config.MetaKey{}, core.Validationf(id,
			"unknown meta key %q: this board defines none yet — define it first: `furrow config set meta.%s.type string`", key, key)
	}
	return config.MetaKey{}, &core.Error{
		Code: core.CodeValidation, Kind: core.KindValidation, Subject: id,
		Msg: fmt.Sprintf("unknown meta key %q (this board defines: %s) — `furrow config set meta.<key>.type <type>` defines a new one",
			key, strings.Join(defined, ", ")),
		Candidates: defined,
	}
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
	if typ == "number" || typ == "boolean" {
		return "--meta " + key + "=" + v
	}
	return "--meta '" + key + "=" + v + "'"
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
// Neither stops a read or a write. archive/ is not looked at: a record there
// cannot be written, so a finding about it could never go away.
func (a *App) lintMeta(idx *core.Index, epics []core.Epic) []core.Problem {
	undefined := map[string][]string{} // key -> the ids holding it
	mistyped := map[string][]string{}
	visit := func(id string, m core.MetaValues) {
		for k, v := range m {
			def, ok := a.Cfg.MetaKeys[k]
			switch {
			case !ok:
				undefined[k] = append(undefined[k], id)
			case core.MetaType(v) != def.Type:
				mistyped[k] = append(mistyped[k], id)
			}
		}
	}
	for i := range idx.Tasks {
		visit(idx.Tasks[i].ID, idx.Tasks[i].Meta)
	}
	for i := range epics {
		visit(epics[i].ID, epics[i].Meta)
	}
	var ps []core.Problem
	for _, k := range slices.Sorted(maps.Keys(undefined)) {
		ids := slices.Sorted(slices.Values(undefined[k]))
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "unknown-meta-key", ID: "board", Msg: fmt.Sprintf(
			"meta key %q is on %s, and config.toml does not define it, so it can no longer be written — define it (`furrow config set meta.%s.type <type>`) or remove it from each (`--rm-meta %s` on `furrow set` and `furrow epic set`)",
			k, nameSome(ids), k, k)})
	}
	for _, k := range slices.Sorted(maps.Keys(mistyped)) {
		ids := slices.Sorted(slices.Values(mistyped[k]))
		typ := a.Cfg.MetaKeys[k].Type
		ps = append(ps, core.Problem{Severity: core.SevWarn, Code: "meta-type", ID: "board", Msg: fmt.Sprintf(
			"meta key %q is %s %s in config.toml, and the value on %s is not — write it again as %s %s (`--meta`), or change the key's type",
			k, article(typ), typ, nameSome(ids), article(typ), typ)})
	}
	return ps
}
