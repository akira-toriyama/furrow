package core

// OneEditApart reports whether a and b differ by one letter added, dropped or
// changed, or by two neighbors swapped. Not by two letters: furrow has names
// that near to each other (--due and --dep, `remove` and `move`).
func OneEditApart(a, b string) bool {
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	return len(a) <= 1 && len(b) <= 1 || len(a) == 2 && len(b) == 2 && a[0] == b[1] && a[1] == b[0]
}
