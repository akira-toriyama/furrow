package core

import "testing"

// Two names of furrow that are two letters apart are two names, not a slip.
func TestOneEditIsNotTwo(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"lane", "lanes", true}, {"lable", "label", true}, {"allrepos", "all-repos", true}, {"nots", "note", true},
		{"due", "dep", false}, {"start", "sort", false}, {"add-ref", "add-dep", false}, {"stat", "tats", false},
		{"remove", "move", false},
	} {
		if OneEditApart(c.a, c.b) != c.want || OneEditApart(c.b, c.a) != c.want {
			t.Errorf("OneEditApart(%q, %q) != %v", c.a, c.b, c.want)
		}
	}
}
