// Column widths: how a human table measures and pads a column. Go's len counts
// bytes and fmt's `%-*s` counts characters, but a terminal counts cells: a
// Japanese character is three bytes, one character and two cells. A padded
// column goes through maxWidth and pad, never through len and `%-*s`.

package cli

import (
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

// displayWidth is the number of terminal cells s takes: two for a character
// Unicode calls wide (kana, kanji, hangul, fullwidth forms, most emoji), none
// for a combining mark or a format character, one for anything else. The marks
// are tested first because Unicode also calls the kana voicing marks wide. A
// character of ambiguous width (`★`, `→`) counts one, as UAX #11 says to when
// the context is unknown.
func displayWidth(s string) int {
	w, last := 0, 0 // last: the cell the latest counted character starts at
	for _, r := range s {
		if r == '\uFE0F' && w > 0 { // asks for the emoji form, which is wide: `⏸` is one cell, `⏸️` two
			w = last + 2
		}
		if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
			continue
		}
		last = w
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth:
			w += 2
		default:
			w++
		}
	}
	return w
}

// maxWidth is the width that holds every one of a column's values: tables pad
// to their content, never to a guessed constant (lint's `%-16s` had nine of
// fifty-eight codes spilling over it, doctor's `%-22s` two).
func maxWidth(values []string) int {
	w := 0
	for _, v := range values {
		w = max(w, displayWidth(v))
	}
	return w
}

// pad fills s with trailing blanks up to w terminal cells; a wider s is
// returned whole.
func pad(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-displayWidth(s)))
}

// column projects one string column out of a slice of rows, for maxWidth.
func column[T any](rows []T, get func(T) string) []string {
	out := make([]string, len(rows))
	for i := range rows {
		out[i] = get(rows[i])
	}
	return out
}
