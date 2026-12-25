package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
)

// ndjsonLineMax is the longest line an NDJSON input may have.
const ndjsonLineMax = 4 * 1024 * 1024

// ndjsonInput is how one flag reads NDJSON, and what its refusals say.
type ndjsonInput struct {
	flag    string   // the flag that names the input
	one     string   // what one object is
	keys    []string // the closed vocabulary of an object's keys
	tooLong string   // what to do with a line past ndjsonLineMax
}

// each hands every object of data to do, with its line number and its values
// by key; blank lines are skipped. A line is checked against the vocabulary
// before it is handed over, so a misspelled key is named with its line rather
// than silently ignored, and so is one written twice.
func (in ndjsonInput) each(data []byte, do func(line int, raw []byte, fields map[string]json.RawMessage) error) error {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), ndjsonLineMax) // a body rides the line
	lineNo := 0
	for sc.Scan() {
		lineNo++
		raw := strings.TrimSpace(sc.Text())
		if lineNo == 1 {
			raw = strings.TrimPrefix(raw, "\uFEFF") // an editor's byte-order mark is not line 1's first field
		}
		if raw == "" {
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &fields); err != nil || fields == nil {
			if json.Valid([]byte(raw)) {
				return core.Validationf("", "%s line %d: not a JSON object, one %s per line: got %s", in.flag, lineNo, in.one, clipValue(raw))
			}
			return core.Validationf("", "%s line %d: not a JSON object: %v — an object is one line, and inside its text a line break is written \\n, a double quote \\\" and a backslash \\\\. A quoted heredoc (<<'EOF') passes these on as they are, and the `echo` of zsh does not", in.flag, lineNo, err)
		}
		var unknown []string
		for k := range fields {
			if !slices.Contains(in.keys, k) {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			slices.Sort(unknown)
			e := core.Validationf("", "%s line %d: unknown field(s) %s (valid: %s)", in.flag, lineNo, strings.Join(unknown, ", "), strings.Join(in.keys, ", "))
			e.Candidates = slices.Clone(in.keys)
			return e
		}
		if k := repeatedKey([]byte(raw)); k != "" {
			return core.Validationf("", "%s line %d: the key %q is written twice; keep one", in.flag, lineNo, k)
		}
		if err := do(lineNo, []byte(raw), fields); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return core.Validationf("", "%s line %d is longer than the %d MiB a line may carry; %s", in.flag, lineNo+1, ndjsonLineMax/(1024*1024), in.tooLong)
		}
		return core.Internalf("", "%s: reading input: %v", in.flag, err)
	}
	return nil
}

// replacements is the input of `edit --replace`: one {"old", "new"} a line.
var replacements = ndjsonInput{
	flag:    "--replace",
	one:     "replacement",
	keys:    []string{"old", "new"},
	tooLong: "replace the whole body with `furrow edit <id> --body-file` instead",
}

// strayEscape finds a \b or a \f in a JSON string: a backspace or a form feed,
// which no markdown holds, where the caller copied a regex or a path from the
// body and left its backslash single. In `new` it would be written, unseen, at
// exit 0. A caller who means the character has \u0008 and \u000c.
var strayEscape = regexp.MustCompile(`^"(?:[^\\]|\\[^bf])*\\([bf])`)

// parseReplacements reads the replacements of data, in line order. Both keys
// are on every line, and both are strings: an `old` that names no text would be
// everywhere, while an empty `new` takes the text out.
func parseReplacements(data []byte) ([]core.Replacement, error) {
	var reps []core.Replacement
	err := replacements.each(data, func(line int, _ []byte, fields map[string]json.RawMessage) error {
		var r core.Replacement
		for _, f := range []struct {
			key  string
			into *string
		}{{"old", &r.Old}, {"new", &r.New}} {
			value, ok := fields[f.key]
			if !ok {
				return core.Validationf("", `--replace line %d: %q is missing; a replacement is {"old": "<text>", "new": "<text>"}, and "new": "" takes the text out`, line, f.key)
			}
			if err := json.Unmarshal(value, f.into); err != nil || value[0] != '"' {
				return core.Validationf("", "--replace line %d: %q must be a string, got %s", line, f.key, clipValue(string(value)))
			}
			if m := strayEscape.FindSubmatch(value); m != nil {
				return core.Validationf("", `--replace line %d: %q has \%s in it, which JSON reads as a control character and not as a backslash and a letter; double the backslash (\\%[3]s)`, line, f.key, m[1])
			}
		}
		if r.Old == "" {
			return core.Validationf("", `--replace line %d: "old" is empty; give it the text to replace. To add text, put the text beside it in "old", and both in "new"`, line)
		}
		reps = append(reps, r)
		return nil
	})
	if err == nil && len(reps) == 0 {
		err = core.Validationf("", `--replace: no replacements in the input; write one {"old": "<text>", "new": "<text>"} a line`)
	}
	return reps, err
}
