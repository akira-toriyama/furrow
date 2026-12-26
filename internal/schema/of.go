package schema

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Node is the JSON Schema of one value, derived from the Go type that encodes
// it. It holds only the keywords that Of and Union can set, and no $ref: an
// object that occurs twice is written out twice, so that a reader finds the keys
// of a row under `properties` alone.
type Node struct {
	Types  []string // JSON type names; "null" last
	Format string
	// Enum is the closed list of a string's values, nil when any can occur. A
	// null is not in it: Types says whether one can.
	Enum []string
	// Description says when a key that is not required is there, or what a key
	// holds whose name does not tell.
	Description string
	Items       *Node      // an array's elements
	Values      *Node      // the values of an object whose keys are data
	Properties  []Property // an object's keys, in the order they are written
	// Open says that an object with Properties can hold other keys beside them:
	// a write's envelope, whose events are each command's own.
	Open bool
}

// Property is one key of an object. Required says that every such object has it.
type Property struct {
	Name     string
	Required bool
	*Node
}

// Nullable reports whether the value can be null.
func (n *Node) Nullable() bool { return slices.Contains(n.Types, "null") }

// Of derives the schema of the JSON that encoding/json writes for a t. A
// pointer can be null, and a key with `omitempty` is not required and never
// null. A slice and a map have no null: the reads promise [] and {}, and a nil
// one that slips through is the defect, not the schema.
//
// refine adds what a Go type cannot say, such as the values of a lane. It gets
// each key with the struct that declares it.
//
// Of panics on a type whose JSON it cannot tell, such as an interface or a type
// with a MarshalJSON of its own: a mistake in the source, which the first test to
// print the schema finds.
func Of(t reflect.Type, refine func(owner reflect.Type, key string, n *Node)) *Node {
	if t.Kind() == reflect.Pointer {
		n := Of(t.Elem(), refine)
		n.Types = append(n.Types, "null")
		return n
	}
	if t == reflect.TypeFor[time.Time]() {
		return &Node{Types: []string{"string"}, Format: "date-time"}
	}
	if t == reflect.TypeFor[json.RawMessage]() {
		// A value kept as the JSON it was written as: a meta value, whose type
		// is the board's config.toml's to say (core.MetaValues). Any type but
		// null, which no write puts there.
		return &Node{Types: []string{"string", "number", "boolean", "array", "object"}}
	}
	if p := reflect.PointerTo(t); p.Implements(reflect.TypeFor[jsonMarshaler]()) || p.Implements(reflect.TypeFor[encoding.TextMarshaler]()) {
		panic(fmt.Sprintf("schema: %s encodes itself, so its fields do not say what to", t))
	}
	switch t.Kind() {
	case reflect.String:
		return &Node{Types: []string{"string"}}
	case reflect.Bool:
		return &Node{Types: []string{"boolean"}}
	case reflect.Int:
		return &Node{Types: []string{"integer"}}
	case reflect.Slice:
		return &Node{Types: []string{"array"}, Items: Of(t.Elem(), refine)}
	case reflect.Map:
		if t.Key().Kind() == reflect.String {
			return &Node{Types: []string{"object"}, Values: Of(t.Elem(), refine)}
		}
	case reflect.Struct:
		return object(t, refine)
	}
	panic(fmt.Sprintf("schema: no JSON type for %s", t))
}

// jsonMarshaler is encoding/json's Marshaler.
type jsonMarshaler interface{ MarshalJSON() ([]byte, error) }

// jsonField is a struct field as encoding/json sees it.
type jsonField struct {
	key   string
	depth int // how many embedded structs it is inside
	omit  bool
	owner reflect.Type
	typ   reflect.Type
}

func object(t reflect.Type, refine func(reflect.Type, string, *Node)) *Node {
	all := jsonFields(t, 0)
	n := &Node{Types: []string{"object"}}
	for i, f := range all {
		// The shallowest field of a name is the one written, which is how a view
		// declares a key again over the record it embeds. Two at one depth do not
		// get here: go vet refuses them.
		written := true
		for j, o := range all {
			written = written && (i == j || o.key != f.key || f.depth < o.depth)
		}
		if !written {
			continue
		}
		typ := f.typ
		if f.omit && typ.Kind() == reflect.Pointer {
			typ = typ.Elem() // left out instead of null
		}
		p := Property{Name: f.key, Required: !f.omit, Node: Of(typ, refine)}
		refine(f.owner, f.key, p.Node)
		n.Properties = append(n.Properties, p)
	}
	return n
}

// jsonFields lists the keys of t in the order encoding/json writes them, those
// of an embedded struct in its place.
func jsonFields(t reflect.Type, depth int) []jsonField {
	var fields []jsonField
	for i := range t.NumField() {
		f := t.Field(i)
		tag, tagged := f.Tag.Lookup("json")
		// A pointer embedded is written as the struct it points to: no view
		// embeds one that is nil, which would leave its keys out.
		if embedded := f.Type; f.Anonymous && !tagged {
			if embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				fields = append(fields, jsonFields(embedded, depth+1)...)
				continue
			}
		}
		if !f.IsExported() || tag == "-" {
			continue
		}
		key, opts, _ := strings.Cut(tag, ",")
		if key == "" {
			key = f.Name
		}
		fields = append(fields, jsonField{key, depth, slices.Contains(strings.Split(opts, ","), "omitempty"), t, f.Type})
	}
	return fields
}

// Union is the schema of a value that is one of nodes: a command whose flags
// change the keys it prints has one shape per flag. A key is required when every
// shape has it and requires it. A key's schemas have to agree but for null, and
// Union panics when they do not.
func Union(nodes ...*Node) *Node {
	u := nodes[0]
	for _, n := range nodes[1:] {
		u = union(u, n, "")
	}
	return u
}

func union(a, b *Node, at string) *Node {
	if a == nil && b == nil {
		return nil
	}
	if a == nil || b == nil || a.Format != b.Format || !slices.Equal(a.Enum, b.Enum) || a.Description != b.Description || a.Types[0] != b.Types[0] {
		panic(fmt.Sprintf("schema: two shapes of one value differ at %q", at))
	}
	u := &Node{Types: a.Types, Format: a.Format, Enum: a.Enum, Description: a.Description, Items: union(a.Items, b.Items, at+"[]"), Values: union(a.Values, b.Values, at+".*"), Open: a.Open || b.Open}
	if b.Nullable() {
		u.Types = b.Types
	}
	find := func(ps []Property, name string) *Property {
		if i := slices.IndexFunc(ps, func(p Property) bool { return p.Name == name }); i >= 0 {
			return &ps[i]
		}
		return nil
	}
	for _, p := range a.Properties {
		if q := find(b.Properties, p.Name); q != nil {
			p.Node, p.Required = union(p.Node, q.Node, at+"."+p.Name), p.Required && q.Required
		} else {
			p.Required = false
		}
		u.Properties = append(u.Properties, p)
	}
	for _, q := range b.Properties {
		if find(a.Properties, q.Name) == nil {
			q.Required = false
			u.Properties = append(u.Properties, q)
		}
	}
	return u
}
