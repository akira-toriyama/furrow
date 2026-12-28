package config

import (
	"reflect"
	"strings"
	"testing"
)

// [meta.<key>] load semantics: a table defines the key, with its JSON type
// (string when unset) and its description; a type that is not a JSON type,
// and a name --meta key=value cannot spell, are warned about and leave the
// key undefined. A key furrow does not know inside a table is an unknown key
// like any other, its case included.
func TestMetaKeysLoad(t *testing.T) {
	doc := `
[meta.paths]
type = "array"
description = "directories the task changes"

[meta.weather]

[meta."天気"]
type = "string"

[meta.estimate]
type = "float"

[meta.""]
[meta."a=b"]
[meta."a.b"]

[meta.urgent]
Type = "boolean"
`
	c, warn, err := LoadBytes([]byte(doc), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]MetaKey{
		"paths":   {Type: "array", Description: "directories the task changes"},
		"weather": {Type: "string"},
		"天気":      {Type: "string"},
		// Type is not type: the key is unknown, and the table is a string's.
		"urgent": {Type: "string"},
	}
	if !reflect.DeepEqual(c.MetaKeys, want) {
		t.Errorf("MetaKeys = %#v\nwant %#v", c.MetaKeys, want)
	}
	all := strings.Join(warn, "\n")
	for _, w := range []string{
		`meta.estimate.type "float" is not a JSON type (string|number|boolean|array|object)`,
		`meta key "" cannot be written as --meta key=value`,
		`meta key "a=b" cannot be written as --meta key=value`,
		`meta key "a.b" cannot be written as --meta key=value`,
		`unknown key "meta.urgent.Type"; ignored (keys are case-sensitive: write meta.urgent.type)`,
	} {
		if !strings.Contains(all, w) {
			t.Errorf("no warning %q in:\n%s", w, all)
		}
	}
}

// A board that defines no key reads as nil, as the defaults do: the two must
// not disagree on what "none" is.
func TestMetaKeysNoneIsNil(t *testing.T) {
	c, _, err := LoadBytes([]byte("[lanes]\n"), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	if c.MetaKeys != nil || Default().MetaKeys != nil {
		t.Errorf("MetaKeys: read %#v, default %#v; want nil for both", c.MetaKeys, Default().MetaKeys)
	}
}

// A value of the wrong type inside a table falls back like any other: the
// line goes, the key keeps its table, and the warning says what to write.
func TestMetaKeyWrongTypedValueFallsBack(t *testing.T) {
	c, warn, err := LoadBytes([]byte("[meta.paths]\ntype = 3\ndescription = \"dirs\"\n"), "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.MetaKeys["paths"]; got != (MetaKey{Type: "string", Description: "dirs"}) {
		t.Errorf("paths = %#v, want a string with its description", got)
	}
	if all := strings.Join(warn, "\n"); !strings.Contains(all, `config.toml:2: key "meta.paths.type" has the wrong type (type = 3); using the default`) {
		t.Errorf("warnings: %s", all)
	}
}

// `config set` reaches a key of a named table: meta.<name>.<key>, the name cut
// off at the last dot, and the table it names is the block the edit writes.
func TestResolveKeyFindsANamedTablesKey(t *testing.T) {
	for _, tc := range []struct{ dotted, section, name string }{
		{"meta.paths.type", "meta.paths", "type"},
		{"meta.paths.description", "meta.paths", "description"},
		{"meta.天気.type", "meta.天気", "type"},
	} {
		k, name, ok := ResolveKey(BoardKeys(), tc.dotted)
		if !ok || k.Section != tc.section || name != tc.name {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q)", tc.dotted, k.Section, name, ok, tc.section, tc.name)
		}
	}
	for _, miss := range []string{"meta.paths", "meta.type", "meta.paths.kind", "meta..type"} {
		if _, _, ok := ResolveKey(BoardKeys(), miss); ok {
			t.Errorf("%s resolved; want a miss", miss)
		}
	}
	if !strings.Contains(strings.Join(KeyVocabulary(BoardKeys()), " "), "meta.<name>.type meta.<name>.description") {
		t.Errorf("vocabulary: %v", KeyVocabulary(BoardKeys()))
	}
}

// A table the editor creates for a name TOML does not take bare is written
// quoted, and the next edit finds it again instead of writing a second one.
func TestSetInSectionQuotesANamedTable(t *testing.T) {
	res, err := SetInSection("[lanes]\n", "meta.天気", "type", `"string"`)
	if err != nil {
		t.Fatal(err)
	}
	if want := "[lanes]\n\n[meta.\"天気\"]\ntype = \"string\"\n"; res.Doc != want {
		t.Fatalf("doc = %q, want %q", res.Doc, want)
	}
	res, err = SetInSection(res.Doc, "meta.天気", "description", `"the weather"`)
	if err != nil {
		t.Fatal(err)
	}
	c, warn, err := LoadBytes([]byte(res.Doc), "config.toml")
	if err != nil || len(warn) > 0 {
		t.Fatalf("doc %q: %v %v", res.Doc, err, warn)
	}
	if got := c.MetaKeys["天気"]; got != (MetaKey{Type: "string", Description: "the weather"}) {
		t.Errorf("天気 = %#v", got)
	}
}
