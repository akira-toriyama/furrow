// Checklist edits — the list-shaped field whose validation must read the same
// snapshot the edit lands in.

package app

import (
	"strings"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// checkIndexErr is the out-of-range refusal of the three index modes. It says
// the base and the range: `check <id> 1` meant as "the first item" was told
// `index 1 out of range (have 1 item(s))`, which reads as a count that should
// have been enough (t-25cv). On a list of two or more the same slip is in
// range and marks the wrong item — the row `check` prints back is what shows it.
func checkIndexErr(id string, item, n int) error {
	if n == 0 {
		return core.Validationf(id, "checklist index %d out of range: the task has no checklist items (`furrow check %s --add <text>` adds one)", item, id)
	}
	return core.Validationf(id, "checklist index %d out of range: the index is zero-based (0..%d for %d item(s)) — `furrow show %s` prints it beside each item", item, n-1, n, id)
}

// Check sets a checklist item's done state by zero-based index. An out-of-range
// index is a validation error (not a silent no-op), so the CLI exit code and
// the {"error":...} envelope honor the contract.
func (a *App) Check(id string, item int, done bool) (*core.Task, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	id = idx.ResolveID(id)
	t, i := idx.Find(id)
	if i < 0 {
		return nil, a.notFoundTask(id)
	}
	if item < 0 || item >= len(t.Checklist) {
		return nil, checkIndexErr(id, item, len(t.Checklist))
	}
	return a.mutateIn(idx, id, a.Clock.Now(), func(t *core.Task) error {
		t.Checklist[item].Done = done
		return nil
	}, nil)
}

// RemoveCheck deletes the checklist item at the zero-based index. An
// out-of-range index is a validation error (never a silent no-op), mirroring
// Check — so an agent's exit code and envelope honor the contract.
func (a *App) RemoveCheck(id string, item int) (*core.Task, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	id = idx.ResolveID(id)
	t, i := idx.Find(id)
	if i < 0 {
		return nil, a.notFoundTask(id)
	}
	if item < 0 || item >= len(t.Checklist) {
		return nil, checkIndexErr(id, item, len(t.Checklist))
	}
	return a.mutateIn(idx, id, a.Clock.Now(), func(t *core.Task) error {
		t.Checklist = append(t.Checklist[:item], t.Checklist[item+1:]...)
		return nil
	}, nil)
}

// RewordCheck replaces the text of the checklist item at the zero-based index,
// preserving its done state. Out-of-range index and empty text are validation
// errors.
func (a *App) RewordCheck(id string, item int, text string) (*core.Task, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, core.Validationf(id, "checklist item text must not be empty")
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	id = idx.ResolveID(id)
	t, i := idx.Find(id)
	if i < 0 {
		return nil, a.notFoundTask(id)
	}
	if item < 0 || item >= len(t.Checklist) {
		return nil, checkIndexErr(id, item, len(t.Checklist))
	}
	return a.mutateIn(idx, id, a.Clock.Now(), func(t *core.Task) error {
		t.Checklist[item].Text = text
		return nil
	}, nil)
}

// AddChecks appends several checklist items in one write, so `check --add A
// --add B` records both (a repeated flag kept only the last before). Items are
// appended verbatim, preserving order and any commas in the text.
func (a *App) AddChecks(id string, items []string) (*core.Task, error) {
	if err := requireNonBlank(id, "--add", items); err != nil {
		return nil, err
	}
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	return a.mutateIn(idx, idx.ResolveID(id), a.Clock.Now(), func(t *core.Task) error {
		for _, text := range items {
			t.Checklist = append(t.Checklist, core.ChecklistItem{Text: text})
		}
		return nil
	}, nil)
}
