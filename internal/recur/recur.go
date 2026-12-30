// Package recur compiles furrow's short recurrence spellings into the RFC 5545
// RRULE line a task shard stores, and expands a stored rule to its next
// occurrence.
//
// It is a leaf: stdlib plus the RRULE library, no furrow layer below or above
// it. It deliberately does NOT know furrow's date vocabulary — a trailing
// `until <date>` is resolved by the caller (internal/cli, through the same
// parser `--due` uses), so the two can never drift into two date grammars.
//
// Validation is furrow's, not the library's: every spelling is checked here and
// refused with furrow's own wording, because the library's parse errors are not
// product-quality text.
//
// Every expansion runs in a frame that has no midnight gap rather than in the
// board's calendar directly, and the calendar is an explicit parameter — see
// naked for the day-grid defect that forces both.
package recur

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/teambition/rrule-go"
)

// Spellings is the closed vocabulary of short forms, in the order the help
// lists them. A raw RRULE line is accepted too, minus a DTSTART (see Compile).
var Spellings = []string{
	"daily",
	"every <n> days",
	"weekly",
	"weekly on <days>",
	"every <n> weeks on <days>",
	"monthly",
	"monthly on <day-of-month>",
	"monthly on last",
	"monthly on <nth> <weekday>",
	"monthly on last <weekday>",
	"every <n> months on <day-of-month>",
	"yearly",
	"every <n> years",
}

var weekdays = map[string]rrule.Weekday{
	"mon": rrule.MO, "tue": rrule.TU, "wed": rrule.WE, "thu": rrule.TH,
	"fri": rrule.FR, "sat": rrule.SA, "sun": rrule.SU,
}

var ordinals = map[string]int{"1st": 1, "2nd": 2, "3rd": 3, "4th": 4, "5th": 5, "last": -1}

// The sign is read so that `every -1 days` is refused as the interval it
// names, as `INTERVAL=-1` is, not as an unknown spelling.
var everyRe = regexp.MustCompile(`^every (-?[0-9]+) (day|days|week|weeks|month|months|year|years)$`)

// rulePart is one NAME=value of a raw RRULE line.
type rulePart struct{ name, value string }

// ruleParts splits a raw line, typed or stored, the way the library does. Six
// things a line says are gone from the option the library parses it into: that
// a part was written twice (the last one wins), a COUNT=0, an INTERVAL=0, the 0
// of a BYDAY=0FR and an UNTIL at Go's zero time (each is the option's "none"),
// and that an UNTIL was a bare DATE. Both doors, Compile and build, read them
// here, so they cannot disagree about a line.
func ruleParts(line string) []rulePart {
	line = strings.ToUpper(strings.TrimSpace(line))
	var out []rulePart
	if i := strings.LastIndex(line, "\n"); i >= 0 { // a DTSTART may stand on a line of its own
		if at := strings.IndexAny(line, ";:"); at >= 0 && line[:at] == "DTSTART" {
			out = append(out, rulePart{"DTSTART", line[at+1 : i]})
		}
		line = line[i+1:]
	}
	for p := range strings.SplitSeq(strings.TrimPrefix(line, "RRULE:"), ";") {
		name, value, _ := strings.Cut(p, "=")
		out = append(out, rulePart{name, value})
	}
	return out
}

// repeatedPart names a part the line writes twice, which RFC 5545 §3.3.10
// forbids.
func repeatedPart(parts []rulePart) (string, bool) {
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		if seen[p.name] {
			return p.name, true
		}
		seen[p.name] = true
	}
	return "", false
}

// partInt is the number a line gives COUNT or INTERVAL, and whether it gives
// one at all.
func partInt(parts []rulePart, name string) (int, bool) {
	for _, p := range parts {
		if p.name == name {
			n, err := strconv.Atoi(p.value)
			return n, err == nil
		}
	}
	return 0, false
}

// numberFault says what is wrong with the number a COUNT or INTERVAL gives,
// "" when nothing is. It is read before the library parses a line, which
// refused a number past an int in Go's own words (`strconv.Atoi: parsing …:
// value out of range`), and the same way whether the line was typed — in a raw
// line or a short spelling — or stored, so one mistake reads as one sentence.
func numberFault(name, value string) string {
	most := math.MaxInt
	if name == "INTERVAL" {
		most = maxInterval
	}
	n, err := strconv.Atoi(value)
	switch {
	case errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(value, "-"), err == nil && n > most:
		return fmt.Sprintf("must be at most %d", most)
	case err != nil || n < 1:
		return "must be a positive whole number"
	}
	return ""
}

// numberLists are the parts a line gives a list of numbers, with what each
// number may be: lo to hi and, where the part also counts from the end, -lo to
// -hi. The bounds are the library's (rrule-go v1.8.2 rrule.go:263).
var numberLists = map[string]struct {
	lo, hi  int
	fromEnd bool
}{
	"BYMONTH":    {1, 12, false},
	"BYMONTHDAY": {1, 31, true},
	"BYYEARDAY":  {1, 366, true},
	"BYWEEKNO":   {1, 53, true},
	"BYSETPOS":   {1, 366, true},
	"BYEASTER":   {minEaster, maxEaster, false},
}

// listFault is numberFault for a part of numberLists: one sentence for a value
// that is no list of numbers and for a number out of the part's bounds. A
// BYEASTER out of them passes here, because refuseOutOfReach says why it is.
func listFault(name, value string) string {
	of := numberLists[name]
	for s := range strings.SplitSeq(value, ",") {
		n, err := strconv.Atoi(s)
		if err == nil && (n >= of.lo && n <= of.hi || of.fromEnd && -n >= of.lo && -n <= of.hi || name == "BYEASTER") {
			continue
		}
		bounds := fmt.Sprintf("from %d to %d", of.lo, of.hi)
		if of.fromEnd {
			bounds += fmt.Sprintf(" or from -%d to -%d", of.lo, of.hi)
		}
		return "must be a whole number " + bounds + ", or several with commas between them"
	}
	return ""
}

// weekdayCodes are the weekdays as a raw line spells them.
var weekdayCodes = []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

// weekdayFault is numberFault for a BYDAY, whose entries are weekdays that may
// have a number before them. Which numbers have a day to count to depends on
// the rest of the rule, so a number that can be read is refuseZeroWeekday's
// and refuseOutOfReach's to judge.
func weekdayFault(value string) string {
	for s := range strings.SplitSeq(value, ",") {
		if !readsAsWeekday(s) {
			return fmt.Sprintf("must be a weekday (%s), alone or after a whole number from 1 to 53 or from -1 to -53 (2TU, -1FR), or several with commas between them", strings.Join(weekdayCodes, ", "))
		}
	}
	return ""
}

// readsAsWeekday reports whether the library reads s as a weekday, with a number
// before it or without.
func readsAsWeekday(s string) bool {
	number, day := "", s
	if len(s) > 2 {
		number, day = s[:len(s)-2], s[len(s)-2:]
	}
	_, err := strconv.Atoi(number)
	return slices.Contains(weekdayCodes, day) && (number == "" || err == nil)
}

// weekStartFault is numberFault for a WKST, which is one weekday. A number
// before it has no meaning there (RFC 5545 §3.3.10), and the library drops it:
// such a line is taken, as it was, so a shard that holds one still expands.
func weekStartFault(value string) string {
	if readsAsWeekday(value) {
		return ""
	}
	return fmt.Sprintf("must be a weekday (%s)", strings.Join(weekdayCodes, ", "))
}

// freqFault is numberFault for a FREQ. One finer than DAILY passes here, because
// refuseSubDaily says why it is refused.
func freqFault(value string) string {
	if _, err := rrule.StrToFreq(value); err != nil {
		return "must be one of DAILY, WEEKLY, MONTHLY, YEARLY"
	}
	return ""
}

// ruleNames are the parts a rule may have (RFC 5545 §3.3.10, and the library's
// BYEASTER), but for the three furrow refuses (subDailyParts).
var ruleNames = []string{
	"FREQ", "INTERVAL", "COUNT", "UNTIL", "WKST", "BYDAY", "BYMONTH",
	"BYMONTHDAY", "BYYEARDAY", "BYWEEKNO", "BYSETPOS", "BYEASTER",
}

// dtstartFault is why a DTSTART is refused, whatever it says and in either raw
// spelling (a `DTSTART=` term of the `;`-list, or a leading `DTSTART:` or
// `DTSTART;TZID=…` line: ruleParts reads both).
//
// A series counts from repeat_anchor, the first occurrence's own date, and from
// nothing else: the stored line is rendered without a DTSTART and the expander
// assigns the anchor over whatever one was parsed. So a DTSTART can only ever be
// a value furrow took and then ignored, which is the one outcome worse than a
// refusal, and the shard schema publishes the promise that no line has one.
const dtstartFault = "is not accepted — the series counts from the task's own date (its due, or its start when it has no due), which furrow stores as its repeat_anchor; drop the DTSTART"

// untilFault is numberFault for an UNTIL. The layouts are the library's, which
// picks one by the length of the value (rrule-go v1.8.2 str.go:27); the one
// with a clock and no Z is taken and not offered, because it reads as UTC and
// does not say so.
//
// The first second of the year 1 is refused, because it is Go's zero time: the
// library reads that as no UNTIL, and a rule typed with an end was stored
// without one. A bare DATE names its day's end, which is not zero.
func untilFault(value string) string {
	layout := rrule.DateTimeFormat
	switch len(value) {
	case len(rrule.DateFormat):
		layout = rrule.DateFormat
	case len(rrule.LocalDateTimeFormat):
		layout = rrule.LocalDateTimeFormat
	}
	const write = "as YYYYMMDD (the whole day), or an instant in UTC, as YYYYMMDDTHHMMSSZ"
	switch t, err := time.Parse(layout, value); {
	case err != nil:
		return "must be a date that exists, " + write
	case layout != rrule.DateFormat && t.Truncate(time.Second).IsZero():
		return "is before every date a series can have, so it ends nothing — write the last date, " + write
	}
	return ""
}

// refuseValues rejects the first part of a line whose value furrow cannot take,
// before the library parses the line: it refuses a number or a date it cannot
// read in Go's words. typed is the line as typed, which the refusal names; ""
// for a stored line, whose refusal names it already.
//
// A BYHOUR, BYMINUTE or BYSECOND is refused whatever it says (subDailyParts), so
// its value is not read: a refusal of the number would ask for another one.
func refuseValues(parts []rulePart, typed string) error {
	for _, p := range parts {
		if subDailyParts[p.name] {
			return fmt.Errorf("%s makes a rule fire more than once a day, which furrow does not support — it promises a date, not a time of day", p.name)
		}
		word, why := p.name, ""
		switch _, list := numberLists[p.name]; {
		case p.name == "DTSTART":
			why = dtstartFault
		case p.name == "FREQ":
			why = freqFault(p.value)
		case p.name == "COUNT" || p.name == "INTERVAL":
			word, why = strings.ToLower(p.name), numberFault(p.name, p.value)
		case p.name == "BYDAY":
			why = weekdayFault(p.value)
		case p.name == "WKST":
			why = weekStartFault(p.value)
		case p.name == "UNTIL":
			why = untilFault(p.value)
		case list:
			why = listFault(p.name, p.value)
		case p.name != "": // an empty one is a stray `;`, which the library refuses
			// Quoted, or the space in `FREQ=DAILY; COUNT=3` is not seen.
			word, why = strconv.Quote(p.name), "names no part of a rule; write one of "+strings.Join(ruleNames, ", ")+", or drop it"
		}
		if why == "" {
			continue
		}
		if typed == "" {
			return fmt.Errorf("the %s %s", word, why)
		}
		return fmt.Errorf("the %s in %q %s", word, typed, why)
	}
	return nil
}

var zeroWeekdayRe = regexp.MustCompile(`(?:^|,)([+-]?0+[A-Z]{2})`)

// refuseZeroWeekday rejects a weekday numbered 0, which RFC 5545 §3.3.10 has no
// place for and the library reads as the weekday with no number.
func refuseZeroWeekday(parts []rulePart) error {
	for _, p := range parts {
		if p.name != "BYDAY" {
			continue
		}
		if m := zeroWeekdayRe.FindStringSubmatch(p.value); m != nil {
			return fmt.Errorf("BYDAY=%s has the number 0, which no weekday has (RFC 5545 counts from +1, or back from -1) — drop the number (BYDAY=%s), or write the one you mean", m[1], m[1][len(m[1])-2:])
		}
	}
	return nil
}

// untilIsDay reports an UNTIL that is a bare DATE. It names a DAY of the
// board's calendar, as the short spelling's `until <date>` does; the library
// reads it as that day's UTC midnight, which ends the series a day short, and
// two days short west of UTC. An UNTIL with a clock is an instant, and is left
// as the library reads it.
func untilIsDay(parts []rulePart) bool {
	for _, p := range parts {
		if p.name == "UNTIL" {
			return len(p.value) == len(rrule.DateFormat)
		}
	}
	return false
}

// The two terminator introducers, matched case-insensitively on the ORIGINAL
// spelling so every index is a valid byte offset into it.
var (
	untilRe = regexp.MustCompile(`(?i)\s+until\s+`)
	forRe   = regexp.MustCompile(`(?i)\s+for\s+`)
)

// Compile turns one operator spelling into the RRULE line furrow stores.
//
// Two forms are accepted, deliberately: a short spelling (Spellings) and a raw
// RRULE line for anything the short grammar cannot say — except a DTSTART,
// which is refused: a series counts from the task's repeat_anchor. Either way the
// result is re-rendered by the library, so what lands on disk is always a rule
// the expander can read back.
//
// resolveDate resolves the `until <date>` suffix, and a raw line's bare-DATE
// UNTIL, with furrow's own date rules; it is only called when one is present.
func Compile(spec string, resolveDate func(string) (time.Time, error)) (string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", fmt.Errorf("empty recurrence rule")
	}

	head, until, count, err := splitTerminator(spec, resolveDate)
	if err != nil {
		return "", err
	}

	opt, err := parseHead(head, resolveDate)
	if err != nil {
		return "", err
	}
	// Assign ONLY what the spelling supplied. A raw RRULE line can carry its own
	// COUNT/UNTIL, and overwriting them with the zero value turned a bounded
	// series into an endless one — silently, since a zero Count and a zero Until
	// are exactly how "no terminator" is spelled.
	if count != 0 {
		if opt.Count != 0 || !opt.Until.IsZero() {
			return "", fmt.Errorf("the rule already ends itself (COUNT/UNTIL); drop `for <n> times` or the terminator in the rule")
		}
		opt.Count = count
	}
	if !until.IsZero() {
		if opt.Count != 0 || !opt.Until.IsZero() {
			return "", fmt.Errorf("the rule already ends itself (COUNT/UNTIL); drop `until <date>` or the terminator in the rule")
		}
		opt.Until = until
	}
	if opt.Count != 0 && !opt.Until.IsZero() {
		return "", fmt.Errorf("a rule may end with `until <date>` or `for <n> times`, never both (RFC 5545 forbids UNTIL with COUNT)")
	}
	// furrow promises DATES. A sub-daily rule is not just useless here — it is a
	// denial of service: one close would expand millions of occurrences. FREQ is
	// only half of it, since BYHOUR/BYMINUTE/BYSECOND multiply a DAILY rule into
	// the same thing: refuseValues has turned those away.
	if err := refuseSubDaily(opt); err != nil {
		return "", err
	}
	if err := refuseOutOfReach(opt); err != nil {
		return "", err
	}
	// Round-trip through the library: it both validates the combination and
	// gives the canonical spelling that goes on disk.
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return "", fmt.Errorf("not a usable recurrence rule: %v", err)
	}
	line := r.OrigOptions.RRuleString()
	if _, err := rrule.StrToRRule(line); err != nil {
		return "", fmt.Errorf("not a usable recurrence rule: %v", err)
	}
	return line, nil
}

// subDailyParts are the parts that make a DAILY rule fire more than once a day.
var subDailyParts = map[string]bool{"BYHOUR": true, "BYMINUTE": true, "BYSECOND": true}

// refuseSubDaily rejects a FREQ that makes a rule fire more than once a day.
func refuseSubDaily(opt *rrule.ROption) error {
	if opt.Freq > rrule.DAILY {
		return fmt.Errorf("a recurrence finer than daily is not supported — furrow promises a date, not a time of day")
	}
	return nil
}

// Easter falls on March 22 to April 25, so these are the offsets that stay
// inside Easter's own year whichever day it is: January 1 at the earliest,
// December 31 at the latest.
const (
	minEaster = -80
	maxEaster = 250
)

// refuseOutOfReach rejects a number with no day to count to: one that counts past
// its period (a weekday past the 5th of a month or the 53rd of a year, a day
// from Easter that leaves Easter's year), and a numbered weekday in a rule with
// no period to count it in.
//
// The library holds every BYDAY number to the year's 53, in words that name no
// part, and bounds neither the month's nor a BYEASTER: it indexes its day tables
// with the result unchecked (rrule-go v1.8.2 rrule.go:469, :472 and :485), so
// expanding `FREQ=MONTHLY;BYDAY=+20FR` or `FREQ=YEARLY;BYEASTER=300` was a panic.
//
// A BYDAY number counts within a month under MONTHLY, and under YEARLY when a
// BYMONTH narrows it (RFC 5545 §3.3.10); under YEARLY alone it counts within the
// year, where a 20th Friday is a date like any other. The RFC allows it nowhere
// else, and the library gives those rules another meaning in silence. Under
// WEEKLY and DAILY it drops the number (rrule.go:212), so
// `FREQ=WEEKLY;BYDAY=+20FR` was every Friday. Beside a BYWEEKNO it still counts
// within the year or the month and keeps what falls in those weeks, so
// `FREQ=YEARLY;BYWEEKNO=20;BYDAY=+20FR` skipped each year whose 20th Friday is in
// week 19.
func refuseOutOfReach(opt *rrule.ROption) error {
	inMonth := countsInMonth(opt)
	for _, w := range opt.Byweekday {
		n, plain := w.N(), w.Nth(0)
		switch {
		case n == 0:
		case opt.Freq > rrule.MONTHLY:
			return fmt.Errorf("BYDAY=%s numbers a weekday, which has no effect under FREQ=%s (RFC 5545 counts one only within a month or a year) — drop the number (BYDAY=%s), or use FREQ=MONTHLY to count within the month", w, opt.Freq, plain)
		case len(opt.Byweekno) > 0:
			return fmt.Errorf("BYDAY=%s numbers a weekday beside a BYWEEKNO, and a week has only one of each weekday (RFC 5545 forbids the pair) — drop the number (BYDAY=%s), or drop the BYWEEKNO", w, plain)
		case inMonth && (n > 5 || n < -5):
			return fmt.Errorf("BYDAY=%s counts within a month, and no month has more than 5 of one weekday, so it has no occurrence — use +1 to +5, or -1 to -5", w)
		case n > 53 || n < -53:
			return fmt.Errorf("BYDAY=%s counts within a year, and no year has more than 53 of one weekday, so it has no occurrence — use +1 to +53, or -1 to -53", w)
		}
	}
	for _, n := range opt.Byeaster {
		if n < minEaster || n > maxEaster {
			return fmt.Errorf("BYEASTER=%d can fall outside Easter's own year, where it has no occurrence — use %d to %d", n, minEaster, maxEaster)
		}
	}
	return nil
}

// countsInMonth reports whether a BYDAY number counts within a month rather than
// the year, under the two frequencies that count one at all.
func countsInMonth(opt *rrule.ROption) bool {
	return opt.Freq == rrule.MONTHLY || opt.Freq == rrule.YEARLY && len(opt.Bymonth) > 0
}

// everyWeekday is a BYDAY list as the library must be given it to land on ANY of
// its entries, which is what RFC 5545 §3.3.10 means by one. The library files
// the numbered and the un-numbered entries as two filters and lands only on a
// day that passes both (rrule-go v1.8.2 rrule.go:596), so `MO,+1FR` never landed
// and `FR,+1FR` was the first Friday alone. In a list that mixes them, each
// un-numbered entry becomes every number its period has, and one filter is left:
// `MO` is `+1MO` to `+5MO` in a month. A number the period lacks lands nowhere.
//
// It is for an expansion alone. The line on disk keeps the list as typed.
func everyWeekday(opt *rrule.ROption) []rrule.Weekday {
	numbered := func(w rrule.Weekday) bool { return w.N() != 0 }
	if !slices.ContainsFunc(opt.Byweekday, numbered) {
		return opt.Byweekday
	}
	most := 53
	if countsInMonth(opt) {
		most = 5
	}
	var out []rrule.Weekday
	for _, w := range opt.Byweekday {
		if numbered(w) {
			out = append(out, w)
			continue
		}
		for n := 1; n <= most; n++ {
			out = append(out, w.Nth(n))
		}
	}
	return out
}

// splitTerminator peels a trailing `until <date>` or `for <n> times` off the
// spelling. RFC 5545 forbids UNTIL and COUNT together, so asking for both is a
// usage error rather than a silently dropped half.
func splitTerminator(spec string, resolveDate func(string) (time.Time, error)) (head string, until time.Time, count int, err error) {
	head = spec
	// Case-insensitive, but matched against the ORIGINAL: lowercasing can change
	// a string's LENGTH (İ -> i̇ is one rune to two), so an index taken from the
	// lowercased copy and used to slice the original can land mid-rune and panic.
	ui, fi := -1, -1
	if m := untilRe.FindStringIndex(spec); m != nil {
		ui = m[0]
	}
	if m := forRe.FindStringIndex(spec); m != nil {
		fi = m[0]
	}
	if ui >= 0 && fi >= 0 {
		return "", time.Time{}, 0, fmt.Errorf("a rule may end with `until <date>` or `for <n> times`, never both (RFC 5545 forbids UNTIL with COUNT)")
	}

	switch {
	case ui >= 0:
		if resolveDate == nil {
			return "", time.Time{}, 0, fmt.Errorf("`until <date>` is not accepted here")
		}
		text := strings.TrimSpace(untilRe.ReplaceAllString(spec[ui:], ""))
		if text == "" {
			return "", time.Time{}, 0, fmt.Errorf("`until` needs a date")
		}
		t, derr := resolveDate(text)
		if derr != nil {
			return "", time.Time{}, 0, fmt.Errorf("`until %s`: %v", text, derr)
		}
		until = t.UTC()
		head = strings.TrimSpace(spec[:ui])
	case fi >= 0:
		tail := strings.Fields(strings.ToLower(forRe.ReplaceAllString(spec[fi:], "")))
		if len(tail) != 2 || (tail[1] != "times" && tail[1] != "time") {
			return "", time.Time{}, 0, fmt.Errorf("the count spelling is `for <n> times`")
		}
		if why := numberFault("COUNT", tail[0]); why != "" {
			return "", time.Time{}, 0, fmt.Errorf("the count in %q %s", spec, why)
		}
		count, _ = strconv.Atoi(tail[0])
		head = strings.TrimSpace(spec[:fi])
	}
	return head, until, count, nil
}

func parseHead(head string, resolveDate func(string) (time.Time, error)) (*rrule.ROption, error) {
	typed := strings.TrimSpace(head)
	h := strings.ToLower(typed)
	if h == "" {
		return nil, fmt.Errorf("empty recurrence rule")
	}

	// A raw RRULE line, for anything the short grammar cannot say.
	if strings.Contains(h, "=") {
		return parseRaw(typed, resolveDate)
	}

	// `on <...>` tail, shared by the weekly and monthly forms.
	var on string
	if i := strings.Index(h, " on "); i >= 0 {
		on = strings.TrimSpace(h[i+len(" on "):])
		h = strings.TrimSpace(h[:i])
	}

	freq, interval, err := parseFreq(h, typed)
	if err != nil {
		return nil, err
	}
	opt := &rrule.ROption{Freq: freq, Interval: interval}
	if on == "" {
		return opt, nil
	}

	switch freq {
	case rrule.WEEKLY:
		days, err := parseWeekdayList(on)
		if err != nil {
			return nil, err
		}
		opt.Byweekday = days
	case rrule.MONTHLY:
		if err := applyMonthlyOn(opt, on); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("`on ...` is only meaningful with a weekly or monthly rule")
	}
	return opt, nil
}

// parseRaw reads a typed RRULE line. Every refusal here is of a line the
// library accepts and rewrites (ruleParts): RRuleString() would put a rule on
// disk that nobody typed, at exit 0. A `COUNT=2;COUNT=0` and a lone `COUNT=0`
// were both stored as a series with no end. An INTERVAL past maxInterval is
// refused here too, in the short spelling's words: it went on to the
// expansion, which called the rule just typed a stored one.
func parseRaw(typed string, resolveDate func(string) (time.Time, error)) (*rrule.ROption, error) {
	parts := ruleParts(typed)
	if name, ok := repeatedPart(parts); ok {
		return nil, fmt.Errorf("%s is written twice in %q; a rule takes each part once (RFC 5545)", name, typed)
	}
	if err := refuseValues(parts, typed); err != nil {
		return nil, err
	}
	opt, err := parseLine(typed)
	if err != nil {
		return nil, fmt.Errorf("not a usable RRULE line: %v", err)
	}
	if err := refuseZeroWeekday(parts); err != nil {
		return nil, err
	}
	if untilIsDay(parts) {
		if resolveDate == nil {
			return nil, fmt.Errorf("an UNTIL that is a bare date is not accepted here")
		}
		day := opt.Until.Format(time.DateOnly)
		until, err := resolveDate(day)
		if err != nil {
			return nil, fmt.Errorf("the UNTIL %s: %v", day, err)
		}
		opt.Until = until.UTC()
	}
	return opt, nil
}

func parseFreq(h, typed string) (rrule.Frequency, int, error) {
	switch h {
	case "daily":
		return rrule.DAILY, 0, nil
	case "weekly":
		return rrule.WEEKLY, 0, nil
	case "monthly":
		return rrule.MONTHLY, 0, nil
	case "yearly":
		return rrule.YEARLY, 0, nil
	}
	m := everyRe.FindStringSubmatch(h)
	if m == nil {
		return 0, 0, fmt.Errorf("unknown recurrence spelling %q; expected one of: %s (or a raw RRULE line)", typed, strings.Join(Spellings, ", "))
	}
	if why := numberFault("INTERVAL", m[1]); why != "" {
		return 0, 0, fmt.Errorf("the interval in %q %s", typed, why)
	}
	n, _ := strconv.Atoi(m[1])
	switch strings.TrimSuffix(m[2], "s") {
	case "day":
		return rrule.DAILY, n, nil
	case "week":
		return rrule.WEEKLY, n, nil
	case "month":
		return rrule.MONTHLY, n, nil
	default:
		return rrule.YEARLY, n, nil
	}
}

// parseWeekdayList reads the weekly `on <days>` tail as a SET: a day named
// twice is one member, kept where it was first typed.
//
// The dedupe is furrow's own. rrule-go joins BYDAY in the order given and never
// dedupes, so `weekly on mon,mon` would store `BYDAY=MO,MO` — a rule that
// behaves identically (BYDAY is a membership filter there, not a per-entry
// generator) but contradicts Compile's promise of a canonical spelling, and is
// read back verbatim by `furrow show`. Silent rather than a refusal: naming a
// set member twice is not an error anywhere else in furrow (labels, deps,
// repos all sort-and-dedupe).
//
// The seen-set keys on the whole rrule.Weekday — day AND n — so an
// nth-qualified weekday (+2MO) stays its own member, never a duplicate of the
// bare day.
func parseWeekdayList(on string) ([]rrule.Weekday, error) {
	var out []rrule.Weekday
	seen := make(map[rrule.Weekday]bool)
	for f := range strings.SplitSeq(on, ",") {
		f = strings.TrimSpace(f)
		w, ok := weekdays[f]
		if !ok {
			return nil, fmt.Errorf("%q is not a weekday; use mon,tue,wed,thu,fri,sat,sun", f)
		}
		if seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("`on` needs at least one weekday")
	}
	return out, nil
}

// applyMonthlyOn reads the three monthly shapes: a day of the month, `last`,
// and an ordinal weekday (`2nd tue`, `last fri`).
//
// `monthly on 31` and `monthly on last` are deliberately DIFFERENT rules: RFC
// 5545 says a BYMONTHDAY that a month does not have is skipped, so 31 lands 7
// times a year, while -1 is the last day of every month and always lands. The
// caller warns about the first; it is not an error, because skipping is the
// standard's answer and the operator may mean exactly that.
func applyMonthlyOn(opt *rrule.ROption, on string) error {
	fields := strings.Fields(on)
	switch len(fields) {
	case 1:
		if fields[0] == "last" {
			opt.Bymonthday = []int{-1}
			return nil
		}
		d, err := strconv.Atoi(fields[0])
		if err != nil || d < 1 || d > 31 {
			return fmt.Errorf("%q is not a day of the month; use 1..31, `last`, or an ordinal weekday like `2nd tue`", on)
		}
		opt.Bymonthday = []int{d}
		return nil
	case 2:
		nth, ok := ordinals[fields[0]]
		if !ok {
			return fmt.Errorf("%q is not an ordinal; use 1st, 2nd, 3rd, 4th, 5th, or last", fields[0])
		}
		w, ok := weekdays[fields[1]]
		if !ok {
			return fmt.Errorf("%q is not a weekday; use mon,tue,wed,thu,fri,sat,sun", fields[1])
		}
		opt.Byweekday = []rrule.Weekday{w.Nth(nth)}
		return nil
	default:
		return fmt.Errorf("%q is not a monthly `on` spelling; use a day (15), `last`, or an ordinal weekday (`2nd tue`, `last fri`)", on)
	}
}

// Next returns the first occurrence strictly after `after`, expanding the rule
// from `anchor` in the calendar loc. edge says which of a task's dates the
// series counts from (Edge), as it does for every expansion below.
//
// ok=false means the series is over — an UNTIL that has passed, a COUNT spent,
// or a rule that can never match again. That is the case the library reports
// with a ZERO time.Time rather than an error, which is why every caller has to
// look at ok and not just err.
//
// Occurrences keep the anchor's WALL CLOCK: a monthly rule anchored at 23:59:59
// local stays at 23:59:59 local across a DST boundary instead of sliding an
// hour. loc is the calendar that clock is read in, and it is a parameter rather
// than the zone `anchor` happens to carry: the answer must not depend on whether
// a caller remembered to hand the stored (UTC) anchor over in board time.
func Next(line string, anchor time.Time, edge Edge, after time.Time, loc *time.Location) (time.Time, bool, error) {
	loc = calendar(loc)
	r, err := build(line, anchor, edge, loc)
	if err != nil {
		return time.Time{}, false, err
	}
	// "Strictly after" is decided in the CALENDAR, which is where `after` was
	// measured — not in the gap-free frame the library expands in. On the day a
	// zone skips the rule's clock, zoned() reads the lattice point back by one of
	// Wall's two rules, and each direction lost a comparison made in the frame.
	//
	//   - EARLIER: a bare-date series' 23:59:59 keeps its day (America/Nuuk's
	//     reads 22:59:59). Compared in the frame, such an occurrence still looked
	//     ahead of a close that had just settled it, so the close handed back the
	//     very day it closed — a weekly series stood on one date forever (t-js5f).
	//   - LATER: a timed clock lands the gap's width on (America/New_York's 02:30
	//     reads 03:30 EDT, Europe/London's 01:30 02:30 BST, America/Santiago's
	//     00:30 01:30, America/Nuuk's 23:30 00:30 the next morning). A walk that
	//     started AT naked(after) stepped over a point moved past `after`, so a
	//     close inside the gap's width lost that occurrence — a week of a weekly
	//     rule, a month of a monthly one — and no `skipped` counted it (t-5w8g).
	//
	// So the walk starts one reach early, and a point is handed out only when
	// its reading is later than `after` both as an instant and as a wall clock.
	// A point a gap moved later passes both tests. The wall clock is for the hour
	// a zone repeats: its two passes are one occurrence (see naked), and an end
	// of day is read at its SECOND pass (Wall), so with the instant alone a close
	// at the first pass — a due stored there before t-bc99 — saw the occurrence
	// still ahead and handed it back an hour later. Before Wall read a timed
	// clock at its first pass everywhere, London's 01:30 did the same. The first point
	// that qualifies is the earliest: a rule fires at most once a day at the
	// anchor's clock (sub-daily rules are refused), and zoned moves a point by
	// at most one gap.
	bare := naked(after, loc)
	for cur := bare.Add(-reach); ; {
		next := r.After(cur, false)
		if next.IsZero() {
			return time.Time{}, false, nil
		}
		if z := zoned(next, loc); z.After(after) && naked(z, loc).After(bare) {
			return z, true, nil
		}
		cur = next
	}
}

// CountBetween reports how many occurrences fall strictly between lo and hi.
//
// It is what makes a late close honest: closing a monthly task two months after
// its due skips two occurrences, and `furrow done` says so rather than quietly
// pretending the series never lapsed.
func CountBetween(line string, anchor time.Time, edge Edge, lo, hi time.Time, loc *time.Location) (int, error) {
	loc = calendar(loc)
	r, err := build(line, anchor, edge, loc)
	if err != nil {
		return 0, err
	}
	// The window is read in the CALENDAR it was measured in, for the reason Next
	// gives: the two frames disagree by the skipped hour on the days a zone skips
	// one, and the occurrence that landed on such a day would then be counted on
	// the wrong side of an edge.
	//
	// Iterate rather than materialize: Between allocates the whole slice, which a
	// pathological stored rule can make enormous. Walking stops at hi.
	n := 0
	next := r.Iterator()
	for {
		t, ok := next()
		if !ok {
			break
		}
		z := zoned(t, loc)
		if !z.Before(hi) {
			break
		}
		if z.After(lo) {
			n++
		}
	}
	return n, nil
}

// ErrNothingLeft is Bindable's refusal of a rule that is accepted and still has
// no occurrence after the anchor. It names no cause, because several end there
// — a COUNT of one, an UNTIL inside the first period, an UNTIL before the
// anchor — and a caller that can tell them apart (Until) words the one it sees.
var ErrNothingLeft = errors.New("that rule has no occurrence after the first one — it would end the series on the very next close")

// Bindable reports whether a rule will ever fire again from this anchor. A rule
// that parses, is accepted, and then produces NOTHING is the worst of both — the
// shard says the task recurs and the first close ends the series without anyone
// having asked for that.
func Bindable(line string, anchor time.Time, edge Edge, loc *time.Location) error {
	_, ok, err := Next(line, anchor, edge, anchor, loc)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNothingLeft
	}
	return nil
}

// Valid reports whether a stored rule can be expanded at all: everything build
// refuses, which is a line that stopped parsing (a hand-edited shard, or one
// written by a furrow that knows a spelling this one does not) or that the
// library cannot use, and the shapes the bind door turns away. `furrow lint`
// uses it to name, before anyone closes it, the task every close path refuses.
func Valid(line string, anchor time.Time, edge Edge, loc *time.Location) error {
	_, err := build(line, anchor, edge, loc)
	return err
}

// maxInterval is the ceiling on a rule's INTERVAL, in the short spelling and a
// raw line alike. RFC 5545 names none, but the expansion is integer date
// arithmetic: past the int32 range every occurrence lands nowhere and the
// refusal that came back was "no occurrence after the first one" — true, and
// nothing to do with the cause (t-qps2). Ten thousand days is over 27 years,
// wider than any series worth a board.
const maxInterval = 10000

// parseLine is the library's parse of a raw line, typed or stored, in any case:
// the library reads only capitals, and ruleParts reads a line in capitals. The
// typed door always upper-cased one, the stored door did not, so `add` stored
// `freq=daily;count=2` as FREQ=DAILY;COUNT=2 while the same line written into a
// shard was refused by lint and every close (t-ha50).
func parseLine(line string) (*rrule.ROption, error) {
	return rrule.StrToROption(strings.ToUpper(line))
}

// parseStored reads a line off a shard. Compile stores every UNTIL as an
// instant; one a shard was hand-edited to hold as a bare DATE is read as typed,
// a day of loc, so binding the line again cannot move the end of the series.
func parseStored(line string, loc *time.Location) (*rrule.ROption, error) {
	opt, err := parseLine(line)
	if err != nil {
		return nil, fmt.Errorf("stored recurrence rule %q does not parse: %v", line, err)
	}
	if untilIsDay(ruleParts(line)) {
		y, mo, d := opt.Until.Date()
		opt.Until = Wall(y, mo, d, 23, 59, 59, 0, loc).UTC()
	}
	return opt, nil
}

// build is the one door every expansion of a STORED rule passes, so it refuses
// the shapes the bind door (Compile, then Bindable) turns away: a sub-daily
// rule, a DTSTART, a number with no day to count to, a part written twice, an
// INTERVAL below one or past maxInterval, a COUNT below one, and a weekday
// numbered 0.
// A shard can carry any of them without passing that door — a hand-edit, a
// merge, another furrow version (v6 capped no INTERVAL) — and a close that
// expanded one anyway handed the rule on to a new occurrence: a sub-daily one
// after one hour, a SECONDLY one after counting millions of skipped
// occurrences (t-4qy8).
func build(line string, anchor time.Time, edge Edge, loc *time.Location) (series, error) {
	loc = calendar(loc)
	// The parts first: the library refuses a value it cannot read in Go's words.
	parts := ruleParts(line)
	if name, ok := repeatedPart(parts); ok {
		return series{}, fmt.Errorf("stored recurrence rule %q: %s is written twice; a rule takes each part once (RFC 5545)", line, name)
	}
	if err := refuseValues(parts, ""); err != nil {
		return series{}, fmt.Errorf("stored recurrence rule %q: %v", line, err)
	}
	opt, err := parseStored(line, loc)
	if err != nil {
		return series{}, err
	}
	if err := refuseSubDaily(opt); err != nil {
		return series{}, fmt.Errorf("stored recurrence rule %q: %v", line, err)
	}
	if err := refuseOutOfReach(opt); err != nil {
		return series{}, fmt.Errorf("stored recurrence rule %q: %v", line, err)
	}
	if err := refuseZeroWeekday(parts); err != nil {
		return series{}, fmt.Errorf("stored recurrence rule %q: %v", line, err)
	}
	// The anchor is what the series counts from (dtstartFault). It enters the
	// library in the gap-free frame, so every occurrence comes back in that frame
	// too.
	opt.Dtstart = anchorFrame(anchor, edge, loc)
	if !opt.Until.IsZero() {
		// UNTIL is stored as a true instant and the library compares it against
		// the occurrences it builds, so it is read in the same frame as they are —
		// otherwise a bounded series loses (or gains) its last occurrence by the
		// board zone's whole offset. Through anchorFrame, as the anchor is: a bare
		// `until <day>` is that day's end, and on the day a zone skips its last
		// second its clock (22:59:59 on America/Nuuk's 2027-03-27) is below the
		// frame's 23:59:59 that day's occurrence is built at — read naked, the
		// series ended a day short, and one bound the day before was refused as
		// having nothing left. DayEnds whatever the series counts from: an until
		// is a last day, and a series of start dates has that day's occurrence at
		// its first instant, inside it. The line on disk is untouched: it is
		// rendered from OrigOptions in Compile, never from a built rule.
		opt.Until = anchorFrame(opt.Until, DayEnds, loc)
	}
	opt.Byweekday = everyWeekday(opt)
	from, err := widenFirstWeek(opt)
	if err != nil {
		return series{}, fmt.Errorf("stored recurrence rule %q is not usable: %v", line, err)
	}
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return series{}, fmt.Errorf("stored recurrence rule %q is not usable: %v", line, err)
	}
	return series{r, from}, nil
}

// series is a stored rule as build hands it out: the library's rule, and the
// first point it may yield. from is zero unless widenFirstWeek moved the
// rule's DTSTART back; the points before it are the widened days', and no
// occurrence of the series. Only the two walks the expansions use are offered,
// so none can read the rule past from.
type series struct {
	r    *rrule.RRule
	from time.Time
}

// After is the library's After, from from on.
func (s series) After(t time.Time, inc bool) time.Time {
	if t.Before(s.from) {
		t, inc = s.from, true
	}
	return s.r.After(t, inc)
}

// Iterator is the library's Iterator, from from on.
func (s series) Iterator() rrule.Next {
	next := s.r.Iterator()
	return func() (time.Time, bool) {
		for {
			t, ok := next()
			if !ok || !t.Before(s.from) {
				return t, ok
			}
		}
	}
}

// widenFirstWeek starts a WEEKLY rule with a BYSETPOS on the first day of its
// anchor's week, and returns the anchor: the first point the series may yield.
// It returns zero, and changes nothing, for any other rule.
//
// BYSETPOS picks from the set one period of the rule holds, and the period of
// a WEEKLY rule is a week from its WKST (RFC 5545 §3.3.10). The library builds
// the first week from DTSTART on instead (rrule-go v1.8.2 rrule.go:501, after
// python-dateutil), so `FREQ=WEEKLY;BYDAY=MO,WE,FR;BYSETPOS=1,-1` anchored on
// Tuesday 2028-02-29 handed out Wednesday 03-01 as that week's first: the
// week's first is Monday 02-28, before the anchor, and its last Friday 03-03.
// MONTHLY and YEARLY build their whole period, and DAILY's is one day.
//
// A rule that names no day takes its DTSTART's weekday (RFC 5545 §3.3.10; the
// library's NewRRule does), so that day is written out before DTSTART moves: a
// `FREQ=WEEKLY;BYSETPOS=1` anchored on a Wednesday is every Wednesday, and
// with the widened DTSTART alone it became every Monday.
//
// A COUNT counts from the anchor (Count), so it grows by the points the
// widened days hold.
func widenFirstWeek(opt *rrule.ROption) (time.Time, error) {
	if opt.Freq != rrule.WEEKLY || len(opt.Bysetpos) == 0 {
		return time.Time{}, nil
	}
	from := opt.Dtstart
	day := (int(from.Weekday()) + 6) % 7 // the library's MO is 0
	back := (day - opt.Wkst.Day() + 7) % 7
	if back == 0 {
		return time.Time{}, nil
	}
	if len(opt.Byweekday) == 0 && len(opt.Bymonthday) == 0 && len(opt.Byyearday) == 0 &&
		len(opt.Byweekno) == 0 && len(opt.Byeaster) == 0 {
		opt.Byweekday = []rrule.Weekday{[]rrule.Weekday{rrule.MO, rrule.TU, rrule.WE, rrule.TH, rrule.FR, rrule.SA, rrule.SU}[day]}
	}
	opt.Dtstart = from.AddDate(0, 0, -back)
	if opt.Count > 0 {
		lead := *opt
		lead.Count = 0
		r, err := rrule.NewRRule(lead)
		if err != nil {
			return time.Time{}, err
		}
		next := r.Iterator()
		for t, ok := next(); ok && t.Before(from); t, ok = next() {
			opt.Count++
		}
	}
	return from, nil
}

// naked carries a wall clock across the library boundary, as if it were UTC.
//
// The library derives every occurrence's calendar day from January 1 at LOCAL
// MIDNIGHT in dtstart's zone (rrule-go v1.8.2 rrule.go:337 builds it with
// time.Date; :635 and :669 read the day off it). In a zone whose local midnight
// does not exist — America/Santiago, America/Havana and Atlantic/Azores spring
// forward AT 00:00 — Go resolves that construction BACKWARD onto the previous
// day, and the whole year's day grid shifts with it: a daily rule emits the day
// before twice and never the gap day (a close then under-reports `skipped` by
// one), and a BYDAY/BYMONTHDAY rule lands a day early — a `weekly on sun` chore
// promised for a Saturday, with no duplicate to notice it by. Upstream's fix is
// one line, but furrow pins the version, so the frame is furrow's job.
//
// A UTC frame has no gap and no repeated hour, so the day grid is exact. What it
// costs is that ordering inside the frame is WALL-CLOCK ordering — the one hour a
// zone repeats compares equal — which is the ordering a rule promising dates
// means anyway.
func naked(t time.Time, loc *time.Location) time.Time {
	w := t.In(loc)
	y, mo, d := w.Date()
	h, mi, s := w.Clock()
	return time.Date(y, mo, d, h, mi, s, 0, time.UTC)
}

// zoned is naked's inverse: the wall clock t carries, read back in loc.
//
// A wall clock the zone SKIPS has no instant of its own, and Wall's two rules
// say where its lattice point comes back: a timed clock the gap's width LATER,
// at a clock the rule never named; 23:59:59, the end of day a bare-date series
// sits on, EARLIER, on the last second that day has. The 00:00:00 a series of
// bare start dates sits on is a timed clock here, and later is right for it:
// where the gap opens at midnight, that is the day's first instant.
func zoned(t time.Time, loc *time.Location) time.Time {
	y, mo, d := t.Date()
	h, mi, s := t.Clock()
	return Wall(y, mo, d, h, mi, s, 0, loc)
}

// Wall is time.Date for a wall clock the calendar may not have, or have twice. A
// timed clock loc has once is time.Date's own answer untouched. A clock loc
// SKIPS or REPEATS, and the end of a day, are read by the rules below, the same
// in every zone. A nil loc is UTC (calendar).
//
//   - A timed clock the zone skips lands the gap's width LATER, never earlier:
//     America/New_York's 02:30 on a spring-forward day is 03:30 EDT,
//     Europe/London's 01:30 is 02:30 BST, America/Santiago's 00:30 is 01:30,
//     America/Nuuk's 23:30 is 00:30 the next morning.
//   - A timed clock the zone repeats is its FIRST pass: America/New_York's
//     01:30 on a fall-back night is 01:30 EDT, Europe/London's 01:30 is
//     01:30 BST.
//   - 23:59:59 is not a time but the END OF A DAY — what a bare date binds
//     (app's parseDueAt) and the lattice a bare-date series sits on — and it
//     keeps its day: the last second of it the zone has. America/Nuuk and
//     America/Scoresbysund spring forward AT 23:00, so there it is 22:59:59.
//     The gap's width later is 00:59:59 the NEXT day, which hands a Saturday
//     chore out on a Sunday (t-1x3s A) and puts two points of a daily series
//     on one calendar day, where a close that settles the day takes both. A
//     day the zone skips whole (Pacific/Apia's 2011-12-30) has no second to
//     keep and reads later, as a timed clock does. Where the zone shows
//     23:59:59 TWICE (America/Santiago falls back from midnight to 23:00), the
//     day ends at the second pass: time.Date names the first one west of UTC,
//     and a due bound there was overdue for the day's whole last hour (t-bc99).
//
// time.Date cannot be left to any of them. It promises an instant "correct in
// one of the two zones involved in the transition" and not which, and the side
// it takes follows the zone's offset: from UTC east it reads a skipped clock
// under the offset in force BEFORE the gap, which shows the gap's width later,
// and west of UTC under the one after it, which shows it EARLIER. A daily 02:30
// moved an hour back in New York where a daily 01:30 moved an hour on in
// London (t-qfbx). A repeated clock it reads at the first pass west of UTC and
// at the second east of it, so a typed `--due 2027-11-07T01:30` was 01:30 EDT
// on a New York board and the same night's 01:30 on a London one was GMT.
//
// For the repeated clock, RFC 5545 §3.3.5: a local time that "occurs more than
// once ... refers to the first occurrence". The end of a day is not a clock
// typed for its own sake, and stays at the last second the day has.
//
// For "later", RFC 5545 answers twice. §3.3.10: recurrence instances with a
// "nonexistent local time ... MUST be ignored and MUST NOT be counted as part
// of the recurrence set". §3.3.5: a local time that "does not occur ... is
// interpreted using the UTC offset before the gap in local times", so
// TZID=America/New_York:20070311T023000 "indicates March 11, 2007 at 3:30 A.M.
// EDT". furrow keeps the occurrence rather than ignoring it (t-e5g4) and reads
// a timed clock as §3.3.5 does, which is the rule `--due-shift` documents
// ("lands the gap's width later, never earlier; a bare date keeps its day").
//
// This is the one implementation of both rules: a series' occurrences (zoned)
// and app's bare-date bind, shift and settle window all call here, so no two
// of them can disagree about one skipped clock.
func Wall(year int, month time.Month, day, hour, minute, sec, nsec int, loc *time.Location) time.Time {
	loc = calendar(loc)
	got := time.Date(year, month, day, hour, minute, sec, nsec, loc)
	// The clock got shows, against the one asked for, both as UTC instants. Equal
	// when loc has the clock; ahead when time.Date already read a skipped one
	// under the pre-gap offset. Behind means it read under the post-gap offset —
	// got then sits before the transition and shows the pre-gap clock, short of
	// the one asked for by exactly the gap's width.
	_, off := got.Zone()
	shown := got.Add(time.Duration(off) * time.Second)
	asked := time.Date(year, month, day, hour, minute, sec, nsec, time.UTC)
	short := asked.Sub(shown)
	h, m, s := asked.Clock()
	dayEnds := h == 23 && m == 59 && s == 59
	if short == 0 {
		if dayEnds {
			return lastPass(got)
		}
		return firstPass(got)
	}
	later := got
	if short > 0 {
		later = got.Add(short)
	}
	if !dayEnds {
		return later
	}
	// later sits under the offset the gap opened, which took force at the
	// transition; the second before that is the last one the zone had, and it
	// is the asked day's unless the gap swallowed the day whole.
	change, _ := later.ZoneBounds()
	last := change.Add(-time.Second)
	ly, lmo, ld := last.Date()
	if ay, amo, ad := asked.Date(); change.IsZero() || ly != ay || lmo != amo || ld != ad {
		return later
	}
	return last.Add(time.Duration(asked.Nanosecond()))
}

// firstPass is the first instant that shows t's wall clock: the first pass when
// t is the second one of an hour its zone repeats, t itself otherwise.
func firstPass(t time.Time) time.Time {
	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return t
	}
	_, before := start.Add(-time.Second).Zone()
	_, after := t.Zone()
	again := t.Add(-time.Duration(before-after) * time.Second)
	if before <= after || !again.Before(start) {
		return t
	}
	return again
}

// lastPass is the last instant that shows t's wall clock: the second pass when t
// is the first one of an hour its zone repeats, t itself otherwise.
func lastPass(t time.Time) time.Time {
	_, change := t.ZoneBounds()
	if change.IsZero() {
		return t
	}
	_, before := t.Zone()
	_, after := change.Zone()
	again := t.Add(time.Duration(before-after) * time.Second)
	if after >= before || again.Before(change) {
		return t
	}
	return again
}

// Edge is the end of a calendar day a series' bare dates sit on, which follows
// from the date the series counts from: a deadline given as a bare date is the
// END of that day, a start date given as one is its first instant. The caller
// passes it, because an anchor alone does not say: a timed due may stand at
// 00:00, and a timed start at 23:59:59.
type Edge int

const (
	DayEnds   Edge = iota // counted from a due: a bare date ends its day
	DayStarts             // counted from a start: a bare date starts its day
)

// Bare reports whether t is a bare date of a series counted on this edge: the
// test that tells a series promising DAYS from one promising instants. A bare
// date binds Wall of its day at Clock, read here at the whole second, and the
// clock alone does not say. On the day a zone skips its last second the end of
// day sits at an earlier clock (22:59:59 in America/Nuuk), and a reader that
// asked for 23:59:59 stopped seeing a bare date there: a due shifted onto that
// day and on again kept 22:59:59, and a series bound on it ran as a timed one
// (t-qfbx). On the day a zone skips its own midnight (America/Santiago's
// 2026-09-06 begins at 01:00) the day starts at a later clock.
//
// Wall's instant alone does not say either. On the day a zone REPEATS its last
// hour (America/Santiago's 2026-04-04 runs 23:00 twice) two instants show
// 23:59:59 and Wall names the second. Both end that day — the two passes of a
// repeated hour are one occurrence (naked) — so Clock is a bare date's at
// either pass, and Wall is asked only about the clocks that are not Clock: held
// to its instant, a due written at the other pass
// (`--due 2026-04-04T23:59:59-03:00`, or a bare date stored before Wall named
// the second) would run as a timed series.
func (e Edge) Bare(t time.Time, loc *time.Location) bool {
	loc = calendar(loc)
	w := t.In(loc)
	hour, minute, sec := e.Clock()
	if h, m, s := w.Clock(); h == hour && m == minute && s == sec {
		return true
	}
	y, mo, d := w.Date()
	return t.Truncate(time.Second).Equal(Wall(y, mo, d, hour, minute, sec, 0, loc))
}

// Clock is the wall clock a bare date of this edge is asked for: Wall of it is
// the instant the date binds, on a day whose zone skips that clock too.
func (e Edge) Clock() (hour, minute, sec int) {
	if e == DayStarts {
		return 0, 0, 0
	}
	return 23, 59, 59
}

// anchorFrame is the anchor in the frame: naked, except that a bare date
// (Edge.Bare) is the frame's 23:59:59 or 00:00:00 of its day, whatever clock
// the zone left that day. A series bound on the day its last second is skipped
// then sits on the lattice of one bound the day before, not on a 22:59:59 of
// its own, and one bound on a day with no midnight not on a 01:00. build reads
// a rule's UNTIL through it too, so a bare `until <day>` is the frame point
// that day's own occurrence is built at.
func anchorFrame(anchor time.Time, edge Edge, loc *time.Location) time.Time {
	if !edge.Bare(anchor, loc) {
		return naked(anchor, loc)
	}
	y, mo, d := anchor.In(loc).Date()
	h, m, s := edge.Clock()
	return time.Date(y, mo, d, h, m, s, 0, time.UTC)
}

// calendar is the zone an expansion is read in. A nil one is UTC, never the
// running machine's zone: a caller that supplies none must not get a different
// series depending on where it ran.
func calendar(loc *time.Location) *time.Location {
	if loc == nil {
		return time.UTC
	}
	return loc
}

// Period is what a rule SKIPS when the day it lands on does not exist there:
// the months that lack that day, or — when the rule fires in a single month of
// the year, as February 29 or a 5th weekday of January does — the years that
// lack one.
type Period int

const (
	Months Period = iota + 1
	Years
)

// Skip is one rule's missing-day problem: the day it names, and the period that
// day is missing from. Exactly one of Day, YearDay, Week and Nth is set, and it
// tells the four apart; each is negative when the rule counts from the end of
// the period.
type Skip struct {
	Period  Period
	Day     int          // of the month: 29 to 31
	YearDay int          // of the year: 366
	Week    int          // of the year: 53
	Nth     int          // of one Weekday: the 5th of a month, the 53rd of a year
	Weekday time.Weekday // with Nth; its zero is Sunday
	Month   time.Month   // the month a 5th Weekday is missing from, when the Period is Years
}

// Skips reports whether a rule names a day that some periods do not have — a
// day of the month past 28, a ±5th weekday of the month, or a day only some
// years have (yearSkip), each counted from either end — which RFC 5545 answers
// by SKIPPING the period instead of clamping into it. The caller says
// so once, at bind time: the operator who typed `monthly on 31` usually meant
// `monthly on last`, the one who typed `monthly on 5th fri` gets 4 or 5
// occurrences a year, and the one who anchored a yearly rule on February 29
// would otherwise find out in four years.
//
// Which period is skipped follows the rule's SHAPE, not its FREQ. `yearly`
// anchored on January 31 names its month as part of the rule and lands every
// January, so it is silent; `FREQ=MONTHLY;BYMONTH=2;BYMONTHDAY=29` fires only
// on February 29 and skips years like any other leap-day rule. A frequency test
// would get both backwards.
//
// The answer is read off the shape too, not off an expansion: each shape has
// its own remedy, and a calendar year is the wrong bin for a week number, whose
// first Monday can fall in December. A shape whose skipped periods no one day
// names stays silent.
//
// loc is the board's calendar, as for Next/Valid/OffLattice: the day a rule
// lands on is a wall-clock fact, and an anchor handed over in UTC — how the
// shard stores it — reads as the NEXT day east of Greenwich after 23:59:59,
// so `monthly on 31` anchored on a local January 31 asked about February 1 and
// went silent. Skips used to be the one sibling that left the conversion to
// its caller (t-ax4c).
func Skips(line string, anchor time.Time, loc *time.Location) (Skip, bool) {
	opt, err := parseLine(line)
	if err != nil {
		return Skip{}, false
	}
	anchor = anchor.In(calendar(loc))
	takeAnchorsDay(opt, anchor)
	opt.Byweekday = dropCovered(opt.Byweekday)
	if skip, ok := yearSkip(opt); ok {
		return skip, true
	}
	if skip, ok := daySkip(opt, anchor); ok {
		return skip, true
	}
	return weekdaySkip(opt, anchor)
}

// takeAnchorsDay writes out the day a rule that selects none takes from its
// ANCHOR, as the library does when it expands one: `monthly` anchored on the
// 31st skips exactly the months `monthly on 31` does while naming no day at
// all. That is the spelling an operator reaches for first, so it is the one
// that most needs the note. A YEARLY rule takes the anchor's month as well,
// unless a BYMONTH names its own. Only a monthly or yearly period can miss a
// day: a daily or weekly rule lands on whatever day comes next.
func takeAnchorsDay(opt *rrule.ROption, anchor time.Time) {
	if len(opt.Bymonthday) > 0 || len(opt.Byweekday) > 0 || len(opt.Byyearday) > 0 ||
		len(opt.Byweekno) > 0 || len(opt.Byeaster) > 0 {
		return
	}
	switch opt.Freq {
	case rrule.YEARLY:
		if len(opt.Bymonth) == 0 {
			opt.Bymonth = []int{int(anchor.Month())}
		}
		opt.Bymonthday = []int{anchor.Day()}
	case rrule.MONTHLY:
		opt.Bymonthday = []int{anchor.Day()}
	}
}

// dropCovered is a BYDAY list without the numbered entries whose weekday it also
// holds un-numbered. They add no day (everyWeekday), so `FR,+1FR` skips what `FR`
// does, and is read as the one weekday it names.
func dropCovered(list []rrule.Weekday) []rrule.Weekday {
	return slices.DeleteFunc(slices.Clone(list), func(w rrule.Weekday) bool {
		return w.N() != 0 && slices.Contains(list, w.Nth(0))
	})
}

// position is the BYSETPOS entry nearest an end of the set it picks from, and 0
// for a rule without one. The entry nearest an end needs the fewest days, so it
// alone decides whether the rule lands in a period.
func position(opt *rrule.ROption) int {
	nearest := 0
	for _, p := range opt.Bysetpos {
		if nearest == 0 || max(p, -p) < max(nearest, -nearest) {
			nearest = p
		}
	}
	return nearest
}

// daysNeeded is how many of the days a rule names its period must have for the
// rule to land there: one, unless a BYSETPOS asks for a later one. The set a
// BYSETPOS picks from is the FREQ's own period, so it says nothing about a
// month or a year unless that is the FREQ.
func daysNeeded(opt *rrule.ROption, period rrule.Frequency) int {
	if opt.Freq != period {
		return 1
	}
	p := position(opt)
	return max(1, p, -p)
}

// held is how many different days a list names in a period of that length.
// `30,-1` names two in a month of 31 days and one in a month of 30.
func held(days []int, length int) int {
	on := make(map[int]bool, len(days))
	for _, d := range days {
		if d < 0 {
			d += length + 1
		}
		if d >= 1 && d <= length {
			on[d] = true
		}
	}
	return len(on)
}

// firstLacking is the day whose absence makes a rule skip: of periods of these
// lengths, shortest first, the ones that hold fewer than need of the days are
// exactly the ones that lack it. False when every length holds enough, when none
// does, or when a longer one holds fewer than a shorter one (`2,-30` is two days
// in a month of 30 and one in a month of 31), which no one day explains.
func firstLacking(days []int, need int, lengths []int) (int, bool) {
	lands := func(length int) bool { return held(days, length) >= need }
	i := slices.IndexFunc(lengths, lands)
	if i < 1 {
		return 0, false
	}
	for _, length := range lengths[i:] {
		if !lands(length) {
			return 0, false
		}
	}
	return dayBetween(days, lengths[i-1], lengths[i]), true
}

// dayBetween is the first day a period of short days lacks and one of long days
// has, as the list writes it — from the start or from the end — and the longer
// period's last day when the list names none of them: `30,-1;BYSETPOS=2` is the
// 31st.
func dayBetween(days []int, short, long int) int {
	day := 0
	for _, d := range days {
		n := max(d, -d)
		if n > short && n <= long && (day == 0 || n < max(day, -day)) {
			day = d
		}
	}
	if day == 0 {
		return long
	}
	return day
}

// daySkip is Skips' answer for a rule that lands on days of the month. A list
// lands in every month that has ANY of its days (`15,31` and `30,-1` never
// skip, and `30,31` misses February alone), and under a BYSETPOS in every
// period that has ENOUGH of them: `1,31;BYSETPOS=2` misses each month without a
// 31st.
func daySkip(opt *rrule.ROption, anchor time.Time) (Skip, bool) {
	months := firingMonths(opt, anchor)
	if opt.Freq == rrule.YEARLY && len(opt.Bysetpos) > 0 {
		// The set is the whole year's, so a month that lacks the day costs
		// nothing while the others hold enough: `BYMONTHDAY=31;BYSETPOS=-1` is
		// every December 31. Only February's length tells two years apart.
		var common, leap int
		for _, m := range months {
			n := monthDays(m)
			leap += held(opt.Bymonthday, n)
			if m == int(time.February) {
				n--
			}
			common += held(opt.Bymonthday, n)
		}
		if need := daysNeeded(opt, rrule.YEARLY); common >= need || leap < need {
			return Skip{}, false
		}
		return Skip{Day: dayBetween(opt.Bymonthday, 28, 29), Period: Years}, true
	}
	day, ok := firstLacking(opt.Bymonthday, daysNeeded(opt, rrule.MONTHLY), monthLengths(months))
	if !ok {
		return Skip{}, false
	}
	if len(months) == 1 {
		// The one month that has the day in some YEARS and lacks it in others is
		// February.
		return Skip{Day: day, Period: Years}, true
	}
	return Skip{Day: day, Period: Months}, true
}

// yearSkip is Skips' answer for a rule that names a day only some YEARS have:
// the 366th day, a day of week 53, or the 53rd of one weekday, from either end.
// It is asked first, because such a rule lands in no other year whatever else
// it names. A list skips a year only when it has too few days there:
// `BYYEARDAY=1,366` lands each January 1, and with `BYSETPOS=2` in leap years
// alone.
func yearSkip(opt *rrule.ROption) (Skip, bool) {
	if day, ok := firstLacking(opt.Byyearday, daysNeeded(opt, rrule.YEARLY), []int{365, 366}); ok {
		return Skip{Period: Years, YearDay: day}, true
	}
	// A BYSETPOS counts the days of the weeks, not the weeks, so any one week is
	// enough to land.
	if week, ok := firstLacking(opt.Byweekno, 1, []int{52, 53}); ok {
		return Skip{Period: Years, Week: week}, true
	}
	// A BYMONTH makes the number count within the month, which has no 53rd.
	nth, weekday, ok := numberedWeekday(opt)
	if ok && (nth == 53 || nth == -53) && opt.Freq == rrule.YEARLY && len(opt.Bymonth) == 0 {
		return Skip{Period: Years, Nth: nth, Weekday: weekday}, true
	}
	return Skip{}, false
}

// weekdaySkip is Skips' answer for a rule that lands on a ±5th weekday
// (fifthWeekday), which always skips: the years when the rule fires in one month
// of the year, and the months otherwise.
func weekdaySkip(opt *rrule.ROption, anchor time.Time) (Skip, bool) {
	nth, weekday, ok := fifthWeekday(opt)
	if !ok {
		return Skip{}, false
	}
	months := firingMonths(opt, anchor)
	switch len(months) {
	case 0:
		return Skip{}, false
	case 1:
		return Skip{Period: Years, Nth: nth, Weekday: weekday, Month: time.Month(months[0])}, true
	default:
		return Skip{Period: Months, Nth: nth, Weekday: weekday}, true
	}
}

// fifthWeekday reports a rule that lands on the 5th or the fifth-to-last of one
// weekday of the month. Every month has at least four of each weekday, and none
// has a fifth of one every year, so such a rule always skips.
//
// Only the shapes that mean exactly that qualify, under MONTHLY or a YEARLY
// rule narrowed by BYMONTH: one BYDAY entry numbered ±5, or a BYSETPOS no
// nearer an end than ±5 over one un-numbered BYDAY entry — every 5th-weekday
// short spelling is one of them. A longer BYDAY list stays silent by choice,
// though only some land every month: one that pairs the ±5 entry with a weekday
// every month has does (`BYDAY=+5FR,-1FR`: where a 5th Friday exists it is the
// last), while ±5 entries alone (`+5MO,+5FR`) skip — raw lines only, and telling
// them apart would take expanding the rule.
// A YEARLY rule without BYMONTH counts the weekday across the year, which always
// has a 5th. A YEARLY BYSETPOS picks from the whole year's set, so it means a
// month's 5th only when BYMONTH names one month:
// `FREQ=YEARLY;BYMONTH=1,4;BYDAY=FR;BYSETPOS=5` lands every year. Over several
// months' ±5th weekdays it picks one of the few a year has, and whether every
// year has that many depends on the months, so that shape is silent too.
func fifthWeekday(opt *rrule.ROption) (nth int, weekday time.Weekday, ok bool) {
	nth, weekday, ok = numberedWeekday(opt)
	if !ok || (nth != 5 && nth != -5) {
		return 0, 0, false
	}
	switch {
	case opt.Freq == rrule.MONTHLY:
		return nth, weekday, true
	case opt.Freq == rrule.YEARLY && len(opt.Bymonth) > 0:
		numbered := opt.Byweekday[0].N() != 0
		return nth, weekday, len(opt.Bymonth) == 1 || numbered && len(opt.Bysetpos) == 0
	}
	return 0, 0, false
}

// numberedWeekday is the one weekday a rule names and the number it gives it,
// by either spelling: `BYDAY=+5FR`, or `BYDAY=FR;BYSETPOS=5`. What the number
// counts within is the caller's question.
func numberedWeekday(opt *rrule.ROption) (nth int, weekday time.Weekday, ok bool) {
	if len(opt.Byweekday) != 1 {
		return 0, 0, false
	}
	w := opt.Byweekday[0]
	nth = w.N()
	if nth == 0 {
		nth = position(opt)
	}
	// rrule-go numbers the weekdays from Monday (0) to Sunday (6).
	return nth, time.Weekday((w.Day() + 1) % 7), nth != 0
}

// OffLattice reports whether the anchor is NOT itself an occurrence of the
// rule, and names the rule's own first date when it is not.
//
// RFC 5545 §3.3.10 says the COUNT rule part range-bounds the recurrence with
// "the DTSTART property value always counts as the first occurrence" — true
// only while DTSTART is synchronized with the rule, which §3.8.5.3 says it
// SHOULD be and leaves undefined when it is not. furrow's answer to the
// undefined case is the library's: an unsynchronized anchor is never folded
// into the series, so it is one live occurrence OUTSIDE it and a COUNT of n
// yields n MORE after it — `--due <a Friday> --repeat "weekly on mon for 3
// times"` is four tasks, not three. Nothing about that is wrong; it is just
// the opposite of what the RFC sentence teaches, so the caller says it once at
// bind time.
//
// A rule that yields nothing at all from this anchor reports false: the bind
// door (Bindable) refuses that case, so the only way to reach it is a
// hand-edited shard, and a note naming no date would say less than silence.
//
// It EXPANDS the rule, so it runs in the same naked frame Next and CountBetween
// do: asked in the zone's own instants, a zone whose local midnight does not
// exist would answer off by a day and report a lattice date as off-lattice.
func OffLattice(line string, anchor time.Time, edge Edge, loc *time.Location) (first time.Time, off bool) {
	loc = calendar(loc)
	r, err := build(line, anchor, edge, loc)
	if err != nil {
		return time.Time{}, false
	}
	// Inclusive: an anchor ON the lattice is the rule's own first occurrence.
	bare := anchorFrame(anchor, edge, loc)
	next := r.After(bare, true)
	if next.IsZero() || next.Equal(bare) {
		return time.Time{}, false
	}
	return zoned(next, loc), true
}

// Lands reports whether t is one of the dates the series hands out: an
// occurrence of the rule, expanded from anchor in the calendar loc.
//
// It answers for the SERIES, never for the anchor. An anchor the rule does not
// land on (OffLattice) is the occurrence a bind starts from and still not one
// of the rule's dates, so a caller for whom the anchor counts compares against
// it first.
//
// A date is what a lattice point reads back as in the calendar (zoned), not
// the point itself: where a zone's gap displaced an occurrence, the instant a
// close handed out sits at a wall clock the rule never named, and it lands all
// the same. So the lattice points around t are each read back and compared,
// rather than t being looked up in the frame — two days either way, which
// outruns any displacement a calendar has made (the widest gap on record is
// the day Pacific/Apia skipped).
//
// The comparison is of WALL CLOCKS, the ordering the frame itself uses: in the
// hour a zone repeats, both passes of 01:30 are the series' 01:30, and calling
// the second one off the series would send an operator to re-bind a rule at
// the clock it already names. t is read at the whole second, the resolution a
// shard holds.
func Lands(line string, anchor time.Time, edge Edge, t time.Time, loc *time.Location) (bool, error) {
	loc = calendar(loc)
	r, err := build(line, anchor, edge, loc)
	if err != nil {
		return false, err
	}
	bare := naked(t.Truncate(time.Second), loc)
	for cur := bare.Add(-reach); ; {
		next := r.After(cur, false)
		if next.IsZero() || next.After(bare.Add(reach)) {
			return false, nil
		}
		if naked(zoned(next, loc), loc).Equal(bare) {
			return true, nil
		}
		cur = next
	}
}

// reach is how far from an instant a walk over the lattice looks — Next starts
// that far before `after`, Lands looks that far either side of t — so it reads
// back every point a zone's gap displaced across that instant. Two days
// outruns any displacement zoned makes: the widest gap on record is the day
// Pacific/Apia skipped, +24h.
const reach = 48 * time.Hour

// Count is the COUNT a stored rule carries, and whether it carries one, read
// off the line as build's refusal reads it (ruleParts). It is the one
// terminator measured FROM the anchor — an UNTIL is a date and stays where it
// is — so binding a counted rule again starts the count over, and a caller
// that suggests a rebind owes that sentence.
func Count(line string) (int, bool) {
	return partInt(ruleParts(line), "COUNT")
}

// Until is the UNTIL a stored rule carries, and whether it carries one: the
// other terminator a caller words a message from (Count is the first). loc is
// the calendar a bare DATE is a day of. A line that does not parse carries none.
func Until(line string, loc *time.Location) (time.Time, bool) {
	opt, err := parseStored(line, loc)
	if err != nil || opt.Until.IsZero() {
		return time.Time{}, false
	}
	return opt.Until, true
}

// firingMonths is the months a rule can fire in: the months its FREQUENCY
// reaches, narrowed by BYMONTH where it names any.
//
// BYMONTH is a FILTER, not a source — a month it names that the frequency's
// own lattice never reaches is not a month the rule fires in
// (`FREQ=MONTHLY;INTERVAL=2;BYMONTH=1,2` anchored in January fires in January
// alone), so taking BYMONTH outright reported a skip for a February the rule
// never visits.
func firingMonths(opt *rrule.ROption, anchor time.Time) []int {
	months := freqMonths(opt, anchor)
	if len(opt.Bymonth) == 0 {
		return months
	}
	var out []int
	for _, m := range months {
		if slices.Contains(opt.Bymonth, m) {
			out = append(out, m)
		}
	}
	return out
}

// freqMonths is the months the frequency alone reaches, before BYMONTH narrows
// them.
//
// A YEARLY rule reaches all twelve, exactly like a MONTHLY one: measured
// against the library, `FREQ=YEARLY;BYMONTHDAY=29` anchored in January fires
// next in March, so it skips the Februarys, not the years. One that names
// neither a day nor a month fires in the anchor's month alone, which
// takeAnchorsDay writes out.
//
// A MONTHLY rule's INTERVAL is the one narrowing, and it was missed once:
// `every 6 months on 31` reaches January and July, both of which have a 31st,
// so it never skips a month — yet the note said it did, and prescribed `on last`
// for a rule that always lands.
func freqMonths(opt *rrule.ROption, anchor time.Time) []int {
	if opt.Freq == rrule.MONTHLY && opt.Interval > 1 {
		return intervalMonths(int(anchor.Month()), opt.Interval)
	}
	return everyMonth
}

// intervalMonths walks a MONTHLY rule's INTERVAL from the anchor's month until
// it comes back round: 12/gcd(interval,12) months of the year, every one of
// which the rule fires in. An interval coprime with 12 reaches all twelve, which
// is why the caller cannot shortcut on the interval's size.
func intervalMonths(start, interval int) []int {
	seen := make(map[int]bool, 12)
	var out []int
	for m := start; !seen[m]; m = (m-1+interval)%12 + 1 {
		seen[m] = true
		out = append(out, m)
	}
	return out
}

var everyMonth = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}

// monthLengths is how many days long the months can be, each length once and
// the shortest first. February has two.
func monthLengths(months []int) []int {
	var out []int
	for _, m := range months {
		if m == int(time.February) {
			out = append(out, 28)
		}
		out = append(out, monthDays(m))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// monthDays is the length of a month in the longest year it has.
func monthDays(month int) int {
	switch time.Month(month) {
	case time.February:
		return 29
	case time.April, time.June, time.September, time.November:
		return 30
	}
	return 31
}
