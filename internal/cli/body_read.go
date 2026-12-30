// How much of a body `show` and `epic show` print: --no-body, --section and
// --outline, one meaning for a task and an epic. And the --section of a write,
// which names a section as those reads do.

package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// bodyRead is what the three flags ask for; the zero value is the whole body.
type bodyRead struct {
	none     bool
	outline  bool
	sections []string // headings, as core.FindSection takes them
}

func addBodyReadFlags(cmd *cobra.Command, r *bodyRead) {
	cmd.Flags().BoolVar(&r.none, "no-body", false, "leave out the body")
	cmd.Flags().StringArrayVar(&r.sections, "section", nil, "print only the section under this heading (repeatable)")
	cmd.Flags().BoolVar(&r.outline, "outline", false, "print only the body's headings, each after the bytes in its section")
	// Each says what to print in the body's place, so two of them contradict.
	cmd.MarkFlagsMutuallyExclusive("no-body", "section", "outline")
}

// bodyOnly is whether the text output is a part of the body and no metadata.
func (r bodyRead) bodyOnly() bool { return r.outline || len(r.sections) > 0 }

// of is what r reads of body, id's body: the body as it is, or the sections in
// the order they were asked for, a blank line between two. A section's bytes
// are kept, so one alone is as long as its outline row says.
func (r bodyRead) of(id, body string) (string, error) {
	if len(r.sections) == 0 {
		return body, nil
	}
	parts := make([]string, 0, len(r.sections))
	for _, ref := range r.sections {
		s, err := core.FindSection(id, body, ref)
		if err != nil {
			return "", err
		}
		parts = append(parts, body[s.Start:s.End])
	}
	for i := range parts[1:] {
		parts[i] = strings.TrimRight(parts[i], "\r\n")
	}
	return strings.Join(parts, "\n\n"), nil
}

// sectionWrite is the --section of a write (`note`, `edit --body`): the
// heading of the one section the write goes to, named as a read names it, ""
// when the write is to the whole body.
type sectionWrite struct{ heading string }

func (w *sectionWrite) register(cmd *cobra.Command, usage string) {
	cmd.Flags().StringVar(&w.heading, "section", "", usage)
}

// sectionEffect is the envelope key a write to one section adds: the heading
// it went to, as the body holds it after the write. A prefix can reach another
// section than the caller meant, and this is where that shows.
func sectionEffect(extra map[string]any, sec core.Section) map[string]any {
	if sec.Heading == "" {
		return extra
	}
	return mergeExtra(extra, map[string]any{"section": sec.Heading})
}

// besideEffect is sectionEffect for a note put beside a line: the line as the
// body has it, under the key that says which side of it the note is on
// (`before` and `after` are the envelope's own).
func besideEffect(extra map[string]any, line string, after bool) map[string]any {
	switch {
	case line == "":
		return extra
	case after:
		return mergeExtra(extra, map[string]any{"after_line": line})
	}
	return mergeExtra(extra, map[string]any{"before_line": line})
}

// inSection is what the key of the place a write reached adds to its text
// line, after the id: ` in ## heading` for sectionEffect's, and ` before
// "line"` or ` after "line"` for besideEffect's, a long line cut short.
func inSection(extra map[string]any) string {
	if h, ok := extra["section"].(string); ok {
		return " in " + h
	}
	for _, side := range []string{"before", "after"} {
		if line, ok := extra[side+"_line"].(string); ok {
			return fmt.Sprintf(" %s %q", side, clipValue(line))
		}
	}
	return ""
}

// headingView is one row of --outline: a heading, and the bytes of its section
// with the ones below it.
type headingView struct {
	Level   int    `json:"level"`
	Heading string `json:"heading"`
	Bytes   int    `json:"bytes"`
}

func outlineOf(body string) []headingView {
	secs := core.BodySections(body)
	rows := make([]headingView, 0, len(secs))
	for _, s := range secs {
		rows = append(rows, headingView{Level: s.Level, Heading: s.Heading, Bytes: s.End - s.Start})
	}
	return rows
}

// printBodyPart is the text output of a bodyOnly read; body is what r.of gave.
func printBodyPart(r bodyRead, body string) {
	if !r.outline {
		fmt.Fprintln(out, strings.TrimRight(body, "\r\n"))
		return
	}
	rows := outlineOf(body)
	if len(rows) == 0 {
		fmt.Fprintln(out, "(no headings)")
		return
	}
	width := 0
	for _, h := range rows {
		width = max(width, len(strconv.Itoa(h.Bytes)))
	}
	for _, h := range rows {
		fmt.Fprintf(out, "%*d  %s\n", width, h.Bytes, h.Heading)
	}
}
