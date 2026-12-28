package gitrepo

import "testing"

// Only a path git reads as something else is marked: a message about any other
// prints the path as it is.
func TestPathspecMarksOnlyWhatGitReadsAsAPattern(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		".furrow/bodies/assets/t-k3m9p-shot.png": ".furrow/bodies/assets/t-k3m9p-shot.png",
		"my board/a:b (1).md":                    "my board/a:b (1).md",
		"n [1].md":                               ":(literal)n [1].md",
		"n*.md":                                  ":(literal)n*.md",
		"n?.md":                                  ":(literal)n?.md",
		`n\1.md`:                                 `:(literal)n\1.md`,
		":n/a.md":                                ":(literal):n/a.md",
	} {
		if got := Pathspec(path); got != want {
			t.Errorf("Pathspec(%q) = %q; want %q", path, got, want)
		}
	}
}
