package schema

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type stored struct {
	ID     string     `json:"id"`
	Due    *time.Time `json:"due,omitempty"`
	Tags   []string   `json:"tags"`
	Hidden int        `json:"-"`
	secret int
}

type viewOfStored struct {
	stored
	Due   *time.Time     `json:"due"`
	Note  *string        `json:"note,omitempty"`
	Count map[string]int `json:"count"`
}

func noRefine(reflect.Type, string, *Node) {}

func names(n *Node, only func(Property) bool) (out []string) {
	for _, p := range n.Properties {
		if only(p) {
			out = append(out, p.Name)
		}
	}
	return out
}

// Of lists the keys encoding/json writes, in its order: the embedded struct's in
// its place, and of two fields with one name the outer one.
func TestOfListsTheKeysJSONWrites(t *testing.T) {
	now, note := time.Now(), "n"
	v := viewOfStored{stored: stored{secret: 1}, Due: &now, Note: &note}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	dec, wrote := json.NewDecoder(strings.NewReader(string(raw))), []string{}
	for depth := 0; ; {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if d, ok := tok.(json.Delim); ok {
			depth += map[json.Delim]int{'{': 1, '[': 1, '}': -1, ']': -1}[d]
			continue
		}
		if k, ok := tok.(string); ok && depth == 1 && slices.Contains([]string{"id", "due", "tags", "note", "count"}, k) {
			wrote = append(wrote, k)
		}
	}
	n := Of(reflect.TypeOf(v), noRefine)
	if got := names(n, func(Property) bool { return true }); !slices.Equal(got, wrote) {
		t.Errorf("keys = %v, want encoding/json's %v", got, wrote)
	}
	if got := names(n, func(p Property) bool { return !p.Required }); !slices.Equal(got, []string{"note"}) {
		t.Errorf("not required: %v, want the omitempty key alone", got)
	}
	if got := names(n, func(p Property) bool { return p.Nullable() }); !slices.Equal(got, []string{"due"}) {
		t.Errorf("nullable: %v, want the pointer that is not left out", got)
	}
}

// A struct embedded through a pointer is written as encoding/json writes one
// that is not nil: its keys in its place (`sync --json` embeds its progress so).
func TestOfWritesAStructEmbeddedThroughAPointer(t *testing.T) {
	type report struct {
		*stored
		Note string `json:"note"`
	}
	raw, err := json.Marshal(report{stored: &stored{}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"id":"","tags":null,"note":""}`; string(raw) != want {
		t.Fatalf("encoding/json wrote %s, want %s", raw, want)
	}
	n := Of(reflect.TypeFor[report](), noRefine)
	if got := names(n, func(Property) bool { return true }); !slices.Equal(got, []string{"id", "due", "tags", "note"}) {
		t.Errorf("keys = %v, want the pointed-to struct's in its place", got)
	}
}

func TestUnionRequiresWhatEveryShapeHas(t *testing.T) {
	type nullable struct {
		ID   *string  `json:"id"`
		Tags []string `json:"tags"`
	}
	type more struct {
		ID   string `json:"id"`
		Body string `json:"body"`
	}
	u := Union(Of(reflect.TypeFor[nullable](), noRefine), Of(reflect.TypeFor[more](), noRefine))
	if got := names(u, func(p Property) bool { return p.Required }); !slices.Equal(got, []string{"id"}) {
		t.Errorf("required = %v, want the key both have", got)
	}
	if got := names(u, func(Property) bool { return true }); !slices.Equal(got, []string{"id", "tags", "body"}) {
		t.Errorf("keys = %v, want both shapes'", got)
	}
	if !u.Properties[0].Nullable() {
		t.Error("id is null in one shape, so it can be null")
	}
}

// A type whose JSON the generator cannot tell stops it: a guess would be a
// schema that refuses good output.
func TestOfRefusesWhatItCannotTell(t *testing.T) {
	type one struct {
		Key string `json:"key"`
	}
	for name, make := range map[string]func(){
		"an interface":          func() { Of(reflect.TypeFor[struct{ V any }](), noRefine) },
		"a type's own encoding": func() { Of(reflect.TypeFor[selfEncoding](), noRefine) },
		"shapes that contradict": func() {
			Union(Of(reflect.TypeFor[one](), noRefine), Of(reflect.TypeFor[struct {
				Key int `json:"key"`
			}](), noRefine))
		},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			make()
		}()
	}
}

// selfEncoding is a type with a MarshalJSON of its own, whose fields do not
// say what it writes.
type selfEncoding struct{ V int }

func (selfEncoding) MarshalJSON() ([]byte, error) { return []byte(`"x"`), nil }
