package config

import (
	"reflect"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"
)

// otherCase ends the name exactKeys gives a key. It is a private-use character,
// so no key the config has ends with it.
const otherCase = "\uE000"

// exactKeys returns data with every key renamed that matches a key of t only
// when case is ignored. go-toml ignores case and TOML does not, nor does the
// editor behind `config set`: with `Step = 20` below `step = 10`, every read
// used 20, and a write to priority.step changed the 10 and reported success.
// Under its new name such a key is to go-toml what it is to TOML, a key furrow
// does not know. It is renamed and not removed, because no line may move:
// warnings carry line numbers. A [board] table is renamed too, as a section,
// an inline table or a dotted key: go-toml reads it as an array of one
// [[board]], and to TOML it is another key.
//
// Where a key stands in the text comes from go-toml's own parser. Its package is
// named unstable: the API may change in any release, and the build of the pull
// request that brings that release then fails here. Nothing else says where a
// key stands. The decoder gives a line only for a key it refuses. A
// map[string]any tells the spellings apart, and on 37,811 generated documents
// it named the keys this function renames, but it has no line for the warning.
// The scanner behind `config set` reads no dotted key and no inline table. With
// go-toml v2.2.2, v2.2.4, v2.3.1, v2.4.2 and v2.4.3 this file builds and
// renames the same keys (measured 2026-12-24).
//
// A document that is not TOML is returned with the keys above the mistake
// renamed. go-toml then stops at the same mistake.
func exactKeys(data []byte, t reflect.Type) []byte {
	var out []byte
	done := 0 // data[:done] is in out
	rename := func(k *unstable.Node) {
		at := int(k.Raw.Offset)
		out = append(append(out, data[done:at]...), renderTOMLString(string(k.Data)+otherCase)...)
		done = at + int(k.Raw.Length)
	}
	// follow walks a dotted key down from t and returns the type of its value,
	// nil when the key is not one of t's.
	follow := func(t reflect.Type, key unstable.Iterator) reflect.Type {
		for key.Next() {
			f, exact, ok := fieldFor(t, string(key.Node().Data))
			if !ok {
				return nil
			}
			if !exact {
				rename(key.Node())
				return nil
			}
			t = f
		}
		return t
	}
	// oneOfMany renames the last part of a key that names an array of tables
	// (the user config's [[board]]) where the document gives it one table:
	// go-toml reads that table as an array of one, and TOML as another key.
	oneOfMany := func(key unstable.Iterator) {
		var last *unstable.Node
		for key.Next() {
			last = key.Node()
		}
		rename(last)
	}
	// throughMany finds the part of a dotted key that names an array of tables
	// and is not the key's last: `board.path = …` makes board one table, as
	// [board] does. Not so a header: [board.x] below [[board]] is a table in
	// its last element.
	throughMany := func(t reflect.Type, key unstable.Iterator) *unstable.Node {
		var many *unstable.Node
		for key.Next() {
			if many != nil {
				return many
			}
			f, exact, ok := fieldFor(t, string(key.Node().Data))
			if !ok || !exact {
				return nil
			}
			if arrayOfTables(f) {
				many = key.Node()
			}
			t = f
		}
		return nil
	}
	var visit func(t reflect.Type, n *unstable.Node)
	visit = func(t reflect.Type, n *unstable.Node) {
		switch n.Kind {
		case unstable.KeyValue:
			if many := throughMany(t, n.Key()); many != nil {
				rename(many)
				return
			}
			f := follow(t, n.Key())
			if n.Value().Kind == unstable.InlineTable && arrayOfTables(f) {
				oneOfMany(n.Key())
				return
			}
			visit(f, n.Value())
		case unstable.InlineTable, unstable.Array:
			for c := n.Children(); c.Next(); {
				visit(t, c.Node())
			}
		}
	}

	var p unstable.Parser
	p.Reset(data)
	table := t
	for p.NextExpression() {
		switch e := p.Expression(); e.Kind {
		case unstable.Table, unstable.ArrayTable:
			table = follow(t, e.Key())
			if e.Kind == unstable.Table && arrayOfTables(table) {
				oneOfMany(e.Key())
				table = nil
			}
		default:
			visit(table, e)
		}
	}
	return append(out, data[done:]...)
}

// arrayOfTables reports whether t is what an array of tables decodes into.
func arrayOfTables(t reflect.Type) bool {
	return t != nil && t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Struct
}

// fieldFor finds the field of t that go-toml decodes the key name into, and
// says whether name is its exact spelling. ok is false when t has none: name is
// unknown, or t is no table with fixed keys ([lint.severity] is a map). In a
// map, any name is exact: the operator chose it, and what is inside a table
// it names ([meta.<name>]) is looked up in the map's value.
func fieldFor(t reflect.Type, name string) (field reflect.Type, exact, ok bool) {
	for t != nil && (t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice) {
		t = t.Elem()
	}
	if t != nil && t.Kind() == reflect.Map && t.Elem().Kind() == reflect.Struct {
		return t.Elem(), true, true
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, false, false
	}
	for i := range t.NumField() {
		if tag, tagged := tomlName(t.Field(i)); tagged && tag == strings.ToLower(name) {
			return t.Field(i).Type, tag == name, true
		}
	}
	return nil, false, false
}

// asWritten joins a key that go-toml reports from an exactKeys document: as the
// operator wrote it, and in the spelling the config knows. The two differ only
// for a key exactKeys renamed.
func asWritten(key []string) (written, exact string) {
	w, e := make([]string, len(key)), make([]string, len(key))
	for i, k := range key {
		name, renamed := strings.CutSuffix(k, otherCase)
		w[i], e[i] = name, name
		if renamed {
			e[i] = strings.ToLower(name)
		}
	}
	return strings.Join(w, "."), strings.Join(e, ".")
}
