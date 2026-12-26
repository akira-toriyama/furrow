package config

import (
	"fmt"
	"slices"
	"strings"
)

// EpicLanes is the effective [epic.lanes]: the lanes an epic can be in, and the
// roles furrow reads them by. The names, their number and their order are the
// board's; furrow owns only the roles, so nothing may compare an epic's lane
// with a literal name. The field set is core.EpicLanes' (internal/app converts
// one struct into the other, because this package does not import core).
type EpicLanes struct {
	Order    []string        // every lane, in the order a listing shows them
	Default  string          // where a new epic goes
	Active   string          // the epics being worked
	Standing string          // the permanent epics; "" = the board has no such lane
	Done     string          // where a finished epic goes
	Closed   map[string]bool // the closed lanes, Done always included
}

// rawEpicLanes is the [epic.lanes] table as decoded. The single-lane keys are
// POINTERS because an unset key reads as the recommended name, while an
// explicit "" is an answer of its own: "no such lane" for standing, the one
// role a board may leave out, and a name that is no lane for the others.
type rawEpicLanes struct {
	Order    []string `toml:"order"`
	Default  *string  `toml:"default"`
	Active   *string  `toml:"active"`
	Standing *string  `toml:"standing"`
	Done     *string  `toml:"done"`
	Closed   []string `toml:"closed"`
}

// The dotted keys of the table, as `config set` and every warning spell them.
const (
	epicLanesTable       = "epic.lanes"
	epicLanesOrderKey    = epicLanesTable + ".order"
	epicLanesDefaultKey  = epicLanesTable + ".default"
	epicLanesActiveKey   = epicLanesTable + ".active"
	epicLanesStandingKey = epicLanesTable + ".standing"
	epicLanesDoneKey     = epicLanesTable + ".done"
	epicLanesClosedKey   = epicLanesTable + ".closed"
)

// epicLanesFallback ends every warning about the table: unlike [lanes], one
// mistake costs the whole of it (see resolveEpicLanes).
const epicLanesFallback = "the whole [epic.lanes] table falls back to its defaults"

// IsEpicLanesWarning reports whether a Load warning is about [epic.lanes]: one
// of the causes behind Config.EpicLanesBroken.
func IsEpicLanesWarning(w string) bool { return strings.HasSuffix(w, epicLanesFallback) }

func defaultEpicLanes() EpicLanes {
	return EpicLanes{
		Order:    []string{"active", "shortlist", "someday", "standing", "achieved", "dropped"},
		Default:  "someday",
		Active:   "active",
		Standing: "standing",
		Done:     "achieved",
		Closed:   setOf([]string{"achieved", "dropped"}),
	}
}

// isEpicLanesKey reports whether a dotted key's value is part of [epic.lanes]:
// one of its keys, or a parent written as something other than a table
// (`epic = 3`, `[epic]` with `lanes = 3`), which loses all of them.
func isEpicLanesKey(key string) bool {
	return key == "epic" || key == epicLanesTable || strings.HasPrefix(key, epicLanesTable+".")
}

// epicRole is one key as read for one lane: the lane it means, and whether the
// file says so or the recommended name fills in.
type epicRole struct {
	key, lane string
	set       bool
}

func readEpicRole(key string, v *string, recommended string) epicRole {
	if v == nil {
		return epicRole{key: key, lane: recommended}
	}
	return epicRole{key: key, lane: *v, set: true}
}

// subject opens a warning about the role's own value.
func (r epicRole) subject() string {
	if r.set {
		return fmt.Sprintf("%s %q", r.key, r.lane)
	}
	return fmt.Sprintf("%s is unset, and its default %q", r.key, r.lane)
}

// name is the key alone, for a warning about more than one of them.
func (r epicRole) name() string {
	if r.set {
		return r.key
	}
	return r.key + " (unset, so its default)"
}

// resolveEpicLanes reads the table all-or-nothing: any mistake returns the
// defaults, one warning per cause, and the keys at fault. [lanes] clamps key by
// key, onto another lane of the board; doing that here would have furrow GUESS
// which lane means "being worked", and `next` would hand out the wrong epic's
// tasks. mistyped are the table's keys that decodeSalvaging blanked for a wrong
// type (it worded their warnings). They read as unset from here on, and an
// unset key is legal, so without the list a mistyped role would pass under its
// recommended name.
//
// No finding hides another: a lane missing from `order` is still checked for
// its role. `config set` refuses a write that adds a cause, so a cause that
// surfaced only once another was fixed would refuse the fix. The one exception
// is an unusable `order`, where no name can be looked up.
func resolveEpicLanes(r rawEpicLanes, mistyped []string) (lanes EpicLanes, warn, broken []string) {
	def := defaultEpicLanes()
	broken = append(broken, mistyped...)
	fail := func(cause string, keys ...string) {
		warn = append(warn, cause+"; "+epicLanesFallback)
		broken = append(broken, keys...)
	}
	unread := func(key string) bool { return slices.Contains(mistyped, key) }

	order := def.Order
	if r.Order != nil {
		if order = dedupeNonEmpty(r.Order); len(order) == 0 {
			fail(epicLanesOrderKey+" names no lane", epicLanesOrderKey)
		}
		// A lane with a comma is no lane, as in [lanes]: a role naming it is not
		// in the order either.
		order = slices.DeleteFunc(order, func(l string) bool {
			if strings.Contains(l, ",") {
				fail(commaLane(epicLanesOrderKey, l), epicLanesOrderKey)
				return true
			}
			return false
		})
	}
	isLane := func(l string) bool {
		return len(order) == 0 || unread(epicLanesOrderKey) || slices.Contains(order, l)
	}

	newEpic := readEpicRole(epicLanesDefaultKey, r.Default, def.Default)
	active := readEpicRole(epicLanesActiveKey, r.Active, def.Active)
	standing := readEpicRole(epicLanesStandingKey, r.Standing, def.Standing)
	done := readEpicRole(epicLanesDoneKey, r.Done, def.Done)
	if !standing.set && !isLane(standing.lane) {
		standing.lane = "" // the board leaves the role out
	}

	open := []epicRole{newEpic, active}
	if standing.lane != "" {
		open = append(open, standing)
	}
	open = slices.DeleteFunc(open, func(ro epicRole) bool { return unread(ro.key) })
	roles := open
	if !unread(epicLanesDoneKey) {
		roles = append(slices.Clone(open), done)
	}
	for _, ro := range roles {
		if !isLane(ro.lane) {
			fail(ro.subject()+" is not in "+epicLanesOrderKey, ro.key)
		}
	}

	closed := map[string]bool{}
	switch {
	case r.Closed != nil:
		for _, l := range r.Closed {
			if !closed[l] && !isLane(l) {
				fail(fmt.Sprintf("%s entry %q is not in %s", epicLanesClosedKey, l, epicLanesOrderKey), epicLanesClosedKey)
			}
			closed[l] = true
		}
	case !unread(epicLanesClosedKey):
		for l := range def.Closed {
			if isLane(l) {
				closed[l] = true
			}
		}
	}
	closedBy := map[string][]epicRole{} // lane -> the keys that close it
	for l := range closed {
		closedBy[l] = []epicRole{{key: epicLanesClosedKey, lane: l, set: r.Closed != nil}}
	}
	if !unread(epicLanesDoneKey) {
		closed[done.lane] = true
		closedBy[done.lane] = append(closedBy[done.lane], done)
	}

	// The open roles are different lanes, and none of them is closed. The key
	// that closes the lane is at fault too: `done = "active"` alone is a mistake,
	// in a file that does not have epic.lanes.active.
	for i, ro := range open {
		if by := closedBy[ro.lane]; len(by) > 0 {
			keys, names := []string{ro.key}, []string{}
			for _, c := range by {
				keys, names = append(keys, c.key), append(names, c.name())
			}
			fail(fmt.Sprintf("%s is a closed lane, named by %s", ro.subject(), strings.Join(names, " and ")), keys...)
		}
		for _, other := range open[i+1:] {
			if ro.lane == other.lane {
				fail(fmt.Sprintf("%s and %s both name %q", ro.name(), other.name(), ro.lane), ro.key, other.key)
			}
		}
	}

	if len(broken) > 0 {
		return def, warn, dedupeNonEmpty(broken)
	}
	return EpicLanes{Order: order, Default: newEpic.lane, Active: active.lane, Standing: standing.lane, Done: done.lane, Closed: closed}, nil, nil
}
