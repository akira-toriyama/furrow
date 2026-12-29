package core

import (
	"strings"
	"unicode"
)

// ShellQuote renders s as one POSIX shell word: as it is when the shell takes it
// so, in single quotes otherwise. Every value a printed command takes from the
// board or the machine goes through it (a lane's name, a path, a rule), because
// a command is printed to be pasted, and a lane may be named "In Progress". An
// id needs none, and neither does a <placeholder>, which the reader replaces.
//
// A word that begins with `=` is quoted for zsh, the shell of a Mac, which puts
// the path of the command `ls` in place of `=ls` and stops when it finds none.
// Inside a word a `=` is plain (`--due=+1d`).
func ShellQuote(s string) string {
	plain := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_@%+=:,./-", r)
	}
	if s != "" && s[0] != '=' && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
