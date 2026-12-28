package core

import (
	"fmt"
	"strings"
)

// Replacement is one change to a body: the one place that reads Old, which is
// never empty, becomes New.
type Replacement struct{ Old, New string }

// ReplaceText is body, id's body, with reps made in order, each in the body
// the ones before it left. No byte outside the places they name changes; a
// body that ended its last line still does.
//
// Old has to be in that body in exactly one place, and overlapping places are
// several (`aa` is in `aaa` twice): a replacement that could land in two is
// refused rather than put in the first. One that is made already is refused
// too, or a command run again would insert its line a second time — Old is
// still there once when New is Old with something added. Some that are made
// already pass for new ones: a replacement whose result a later one changed, and
// one whose New reads Old again with the text beside it (`ab` to `b` in `aab`).
//
// rename is the command that changes the entity's title, for a body whose
// title line is that title's second home: a replacement that would change the
// line is refused with it. "" leaves the line to the replacements.
//
// The result is all of reps or none: a refusal says which one stopped it, and
// its Details carry {replacement, old_matches, new_matches}, the replacement
// counted from 1.
func ReplaceText(id, body, rename string, reps []Replacement) (string, error) {
	next := body
	for i, r := range reps {
		at, olds := places(next, r.Old)
		_, news := places(next, r.New)
		refuse := func(format string, a ...any) error {
			e := Validationf(id, "replacement %d of %d: %s", i+1, len(reps), fmt.Sprintf(format, a...))
			e.Details = map[string]any{"replacement": i + 1, "old_matches": olds, "new_matches": news}
			return e
		}
		where := "the body of " + id
		if i > 0 {
			where += ", as the replacements before it leave it"
		}
		switch {
		case olds == 0 && strings.Contains(next, strings.ReplaceAll(r.Old, "\n", "\r\n")):
			return "", refuse("`old` is nowhere in %s, which ends its lines with \\r\\n: nothing was written. Write the line breaks of `old` and `new` as \\r\\n", where)
		case olds == 0:
			made := "."
			switch {
			case r.New == "":
				made = ", which is how an earlier run that took it out would leave it."
			case news > 0:
				made = ", but `new` is there already, so an earlier run may have made this replacement."
			}
			return "", refuse("`old` is nowhere in %s%s Nothing was written. To make it now, copy `old` from the body as it stands, white space included (`furrow show %s`), and double each backslash in the JSON", where, made, id)
		case olds > 1:
			return "", refuse("`old` is in %d places in %s: nothing was written. Add the text around the place you mean to both `old` and `new`, until only that place reads so", olds, where)
		case r.New != r.Old && madeAt(next, at, r):
			return "", refuse("the one place that reads `old` in %s reads `new` already: nothing was written. An earlier run may have made this replacement. To have the text there twice, add what is around it to both `old` and `new`", where)
		}
		_, title := TitleLine(next)
		next = next[:at] + r.New + next[at+len(r.Old):]
		if _, now := TitleLine(next); rename != "" && title != "" && now != title {
			return "", refuse("it would change the title line, %q: nothing was written. The title is a field of %s too, and `%s \"<title>\"` changes both", title, id, rename)
		}
	}
	if strings.TrimSpace(next) == "" {
		return "", Validationf(id, "the replacements leave the body empty: nothing was written. A body is never cleared this way")
	}
	if strings.HasSuffix(body, "\n") && !strings.HasSuffix(next, "\n") {
		next += BodyEOL(body)
	}
	return next, nil
}

// places is where s first holds text, and in how many places it does, the
// ones that overlap included. No place holds an empty text.
func places(s, text string) (first, n int) {
	if text == "" {
		return 0, 0
	}
	for at := 0; ; at++ {
		i := strings.Index(s[at:], text)
		if i < 0 {
			return first, n
		}
		if at += i; n == 0 {
			first = at
		}
		n++
	}
}

// madeAt reports whether r is made in s already: the place at `at`, which
// reads r.Old, is the r.Old inside an r.New.
func madeAt(s string, at int, r Replacement) bool {
	for from := 0; ; from++ {
		i := strings.Index(r.New[from:], r.Old)
		if i < 0 {
			return false
		}
		if from += i; from <= at && strings.HasPrefix(s[at-from:], r.New) {
			return true
		}
	}
}
