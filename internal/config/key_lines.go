package config

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"
)

// keyLines maps every key and table header the document writes, by its dotted
// name, to the line it starts on (from 1). Positions come from go-toml's own
// parser, as exactKeys' do (its doc comment says why that package and what it
// costs). A document that is not TOML yields the keys above the mistake.
func keyLines(data []byte) map[string]int {
	lines := map[string]int{}
	lineOf := func(n *unstable.Node) int {
		return bytes.Count(data[:n.Raw.Offset], []byte("\n")) + 1
	}
	// record names the key that it walks below prefix, and returns its name.
	record := func(prefix []string, key unstable.Iterator) []string {
		name := append([]string(nil), prefix...)
		for key.Next() {
			name = append(name, string(key.Node().Data))
			if _, ok := lines[strings.Join(name, ".")]; !ok {
				lines[strings.Join(name, ".")] = lineOf(key.Node())
			}
		}
		return name
	}
	var visit func(prefix []string, n *unstable.Node)
	visit = func(prefix []string, n *unstable.Node) {
		if n.Kind != unstable.KeyValue {
			return
		}
		name := record(prefix, n.Key())
		if v := n.Value(); v.Kind == unstable.InlineTable {
			for c := v.Children(); c.Next(); {
				visit(name, c.Node())
			}
		}
	}
	var p unstable.Parser
	p.Reset(data)
	var table []string
	for p.NextExpression() {
		switch e := p.Expression(); e.Kind {
		case unstable.Table, unstable.ArrayTable:
			table = record(nil, e.Key())
		default:
			visit(table, e)
		}
	}
	return lines
}

// located puts "path:line: " before a warning that opens with a dotted key, as
// every warning about a value does: the line of that key, the form of the
// warnings about a type. A key the document does not write takes the line of
// the nearest table above it that it does — the one an unset key belongs in,
// or the inline table that holds the key. With neither, the warning goes as it
// is.
//
// The key is the longest name of the document that w opens with, not w up to its
// first space: a [meta."my key"] has one in its name.
func located(path string, lines map[string]int, w string) string {
	key := w
	if name, ok := undefinableMetaKey(w); ok {
		key = "meta." + name
	}
	found := ""
	for name := range lines {
		if rest, ok := strings.CutPrefix(key, name); ok && len(name) > len(found) && (rest == "" || rest[0] == ' ' || rest[0] == '.') {
			found = name
		}
	}
	if found == "" {
		return w
	}
	return fmt.Sprintf("%s:%d: %s", path, lines[found], w)
}

// undefinableMetaKey is the name in a warning of metaKeys that opens with no
// dotted key, `meta key "a.b" …`.
func undefinableMetaKey(w string) (string, bool) {
	rest, ok := strings.CutPrefix(w, "meta key ")
	if !ok {
		return "", false
	}
	quoted, err := strconv.QuotedPrefix(rest)
	if err != nil {
		return "", false
	}
	name, err := strconv.Unquote(quoted)
	return name, err == nil
}

// Located is w as Load words its own warnings, with the line in data, the file
// at path, of the key w opens with: for a warning the app layer makes about a
// value Load keeps as written (default_repo).
func Located(data []byte, path, w string) string {
	return located(path, keyLines(withoutBOM(data)), w)
}

// EmptyLine is what to write by hand for `config set <key> ""`, which writes no
// empty value: the line that leaves the key empty, and the header of the table it
// belongs in, "" for the top of the document. k and name are ResolveKey's.
func EmptyLine(k Key, name string) (line, header string) {
	var empty any = ""
	if k.Kind == KindStringSlice {
		empty = []string{}
	}
	if k.Section != "" {
		header = "[" + renderHeader(k.Section) + "]"
	}
	return renderKey(name) + " = " + RenderTOMLValue(empty), header
}
