// What the pull's resolver does when both sides attached a file under one
// name: `furrow attach` on two clones names the file <id>-<name> on each, and
// the two commits then add different bytes at one path. No command renames an
// attached file, so that stop had no way out but git (t-h455). It is settled
// as a second `attach` in ONE checkout would have gone: both files stay, the
// later one under the next free name, each with its link in the body.

package app

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/akira-toriyama/furrow/v11/internal/core"
	"github.com/akira-toriyama/furrow/v11/internal/gitrepo"
	"github.com/akira-toriyama/furrow/v11/internal/store/fsstore"
)

// bothAddedAsset says whether a conflicted path is an attached file (under
// bodies/assets/ of the board or of its archive/) that both sides added:
// there is no common ancestor, and each side has a file of its own.
func bothAddedAsset(spec, p string, st gitrepo.Stages) bool {
	return st.Base == "" && st.Ours != "" && st.Theirs != "" && attachedName(spec, p) != ""
}

// attachedName is the name of the attached file at a path, in the board or its
// archive/, "" for any other path.
func attachedName(spec, p string) string {
	rel, ok := underSpec(spec, p)
	if !ok {
		return ""
	}
	name, ok := strings.CutPrefix(strings.TrimPrefix(rel, "archive/"), "bodies/assets/")
	if !ok || strings.Contains(name, "/") {
		return ""
	}
	return name
}

// keptTwice is one attached file the resolver kept under a second name: Path,
// where both sides added a file and upstream's stays; As, where this
// checkout's now is; Body, the body its link was rewritten in ("" when no
// body of this checkout's commit linked the file).
//
// Own says that the file at Path is not upstream's: an earlier commit of the
// same pull was moved to that name, out of upstream's way, and a later commit
// of this checkout's had a file there already.
type keptTwice struct {
	Path, As, Body string
	Own            bool
}

func (k keptTwice) disclosure() string {
	s := fmt.Sprintf("both sides attached a file as %s: upstream's keeps that name, and this checkout's is %s", k.Path, k.As)
	if k.Own {
		s = fmt.Sprintf("the pull had moved a file this checkout attached to %s, where a later commit of this checkout's has "+
			"one too: this checkout's earlier file keeps that name, and the later one is %s", k.Path, k.As)
	}
	if k.Body != "" {
		s += ", linked from " + k.Body
	}
	return s
}

// keepAssetTwice settles the stop on p, a path bothAddedAsset accepted, at a
// stopped rebase: upstream's file stays at p, and the one the replayed commit
// added goes to the next free name beside it, with that commit's link to it in
// the body pointed at the new name. nil when the commit's file is already
// there under another name — an earlier commit of this rebase added the same
// bytes at p and was settled here — and p is then upstream's alone.
func keepAssetTwice(ctx context.Context, r *gitrepo.Repo, p string, st gitrepo.Stages) (*keptTwice, error) {
	dir, name := path.Split(p)
	there := func(cand string) bool {
		_, err := os.Stat(filepath.Join(r.Toplevel(), filepath.FromSlash(dir+cand)))
		return err == nil
	}
	already := false
	as := core.NextAssetName(name, func(cand string) bool {
		if cand == name || !there(cand) {
			return cand == name
		}
		already = r.WorktreeBlobs(ctx, dir+cand)[dir+cand] == st.Theirs
		return !already
	})
	if already {
		return nil, r.ResolveAs(ctx, "HEAD", p, true)
	}
	if err := r.KeepBoth(ctx, p, dir+as); err != nil {
		return nil, err
	}
	kept := &keptTwice{Path: p, As: dir + as}
	// Upstream's tip is the rebase's onto: HEAD is detached, and names no
	// upstream. Ends that cannot be read leave the file upstream's.
	if ends, ok := r.MidwayRebaseEnds(ctx); ok && r.FileAt(ctx, ends.Onto, p) == nil {
		kept.Own = true
	}

	// The body that links the file is the one of the id its name begins with;
	// an id may hold a dash of its own, so every cut of the name is asked, the
	// longest first, for a body whose text in the replayed commit links it.
	store := strings.TrimSuffix(dir, "bodies/assets/")
	link := "](assets/" + name + ")"
	for cut := strings.LastIndexByte(name, '-'); cut > 0; cut = strings.LastIndexByte(name[:cut], '-') {
		body := store + core.BodyPath(name[:cut])
		own := string(r.FileAt(ctx, "REBASE_HEAD", body))
		if !strings.Contains(own, link) {
			continue
		}
		// Read and written inside the checkout, as the store reads a body
		// inside the board: a body the pull made a link out of it is refused.
		merged, err := fsstore.ReadFileIn(r.Toplevel(), body)
		if core.AsError(err) != nil {
			return nil, err
		}
		if err != nil {
			break // the stop left no such body: the file stays, unlinked, for lint to name
		}
		relinked := relinkAsset(string(merged), string(r.FileAt(ctx, "HEAD", body)), own, name, as)
		if relinked != string(merged) {
			if err := fsstore.WriteFileIn(r.Toplevel(), body, []byte(relinked)); err != nil {
				return nil, err
			}
			if err := r.Stage(ctx, body); err != nil {
				return nil, err
			}
		}
		kept.Body = body
		break
	}
	return kept, nil
}

// relinkAsset returns merged — a body as a stopped rebase left it, upstream's
// lines and the replayed commit's together — with that commit's links to the
// attached file old pointing at renamed, and upstream's links to old as they
// were. own is the body in the replayed commit, and upstream the body the
// commit is replayed onto.
//
// `attach` writes the same line on both sides when the two files had one name
// to begin with, and git folds two equal additions into one: a line upstream
// has as often as the merge does is upstream's, and the commit's link is put
// after it; a line the merge has more often is the commit's own, and is
// rewritten. A body that already holds the rewritten line is left alone, as
// the path can stop a later commit of the same rebase.
func relinkAsset(merged, upstream, own, old, renamed string) string {
	from, to := "](assets/"+old+")", "](assets/"+renamed+")"
	lines := strings.Split(merged, "\n")
	count := func(in []string, line string) (n int) {
		for _, l := range in {
			if l == line {
				n++
			}
		}
		return n
	}
	theirs := strings.Split(upstream, "\n")
	done := map[string]bool{}
	for _, line := range strings.Split(own, "\n") {
		if !strings.Contains(line, from) || done[line] {
			continue
		}
		done[line] = true
		moved := strings.ReplaceAll(line, from, to)
		if slices.Contains(lines, moved) {
			continue
		}
		last := -1
		for i, l := range lines {
			if l == line {
				last = i
			}
		}
		switch {
		case last < 0 && lines[len(lines)-1] == "": // not in the merge: at the end, before its final newline
			lines = slices.Insert(lines, len(lines)-1, moved)
		case last < 0:
			lines = append(lines, moved)
		case count(lines, line) > count(theirs, line):
			lines[last] = moved
		default:
			lines = slices.Insert(lines, last+1, moved)
		}
	}
	return strings.Join(lines, "\n")
}
