package core

import (
	"slices"
	"testing"
)

// A key counts as changed when it was set, changed or removed — by the merge's
// own comparison, so a hand-edit's whitespace is not a change.
func TestChangedShardFields(t *testing.T) {
	from := []byte(`{"id": "t-k3m9p", "title": "water", "labels": ["a", "b"], "value": 2, "due": null}`)
	to := []byte(`{"id":"t-k3m9p","title":"water the ferns","labels":["a","b"],"closed":"2026-11-02T09:00:00Z","due":null}`)
	got, err := ChangedShardFields(from, to)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"closed", "title", "value"}; !slices.Equal(got, want) {
		t.Errorf("ChangedShardFields = %v, want %v", got, want)
	}
	if _, err := ChangedShardFields(from, []byte("not json")); err == nil {
		t.Error("a version that is not a JSON object must be an error, not an empty answer")
	}
}
