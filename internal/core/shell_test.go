package core

import "testing"

// What a shell would take apart or expand is quoted, and a word that needs no
// quotes gets none.
func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"in-progress":    "in-progress",
		"o/r":            "o/r",
		"作業中":            "作業中",
		"In Progress":    "'In Progress'",
		"":               "''",
		"it's":           `'it'\''s'`,
		"~/a":            "'~/a'",
		"$HOME`id`":      "'$HOME`id`'",
		"a&b":            "'a&b'",
		"FREQ=DAILY;X=1": "'FREQ=DAILY;X=1'",
		"=later":         "'=later'",
		"=":              "'='",
		"--due=+1d":      "--due=+1d",
	} {
		if got := ShellQuote(in); got != want {
			t.Errorf("ShellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}
