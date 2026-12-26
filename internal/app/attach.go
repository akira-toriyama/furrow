package app

import "github.com/akira-toriyama/furrow/v11/internal/core"

// AttachResult reports the outcome of attaching a file to a task, so the
// CLI can echo the stored path/reference back to the caller (agents want the
// path they can view and the exact body line added).
type AttachResult struct {
	ID   string // task the asset was attached to
	Name string // stored asset basename, e.g. "t-0042-shot.png"
	Path string // store-relative path, e.g. "bodies/assets/t-0042-shot.png"
	Ref  string // body-relative markdown reference, e.g. "assets/t-0042-shot.png"
	Line string // the markdown line appended to the body
	// Before / After are the task as it stood and as the write left it (the
	// body line stamps `updated`), so the CLI emits the one-id mutation
	// envelope every other task write emits.
	Before, After core.Task
}

// Attach copies a file (srcName + its bytes) into the task's asset area
// (bodies/assets/<id>-*) and appends a markdown reference line to the task's
// body. The id must exist. The file's kind is deliberately never inspected —
// an image, a video, a PDF, an email are all just bytes to copy; only the
// rendered line differs (core.AttachLine). It is LFS-independent: a plain file
// copy plus a body edit, so git-lfs (if configured via .gitattributes)
// transparently handles the blob and furrow needs no LFS awareness.
//
// The id is validated before anything is written, so a bad id fails cleanly
// (exit 1) and never leaves a stray asset. One index snapshot carries the
// lookup, the asset and the body line (a second load between them let the task
// vanish with the asset already on disk — t-jg8x), and the body change stamps
// `updated` like every prose write: the shard cannot see a body, so a line
// added to one is invisible to the staleness clock unless the write says so.
//
// The asset, the line and the stamp are one write (whole). The store never
// writes over an asset, so a re-run after a stop that left the asset alone
// stored the file again under a second name, beside one nothing shows.
func (a *App) Attach(id, srcName string, data []byte) (*AttachResult, error) {
	idx, err := a.load()
	if err != nil {
		return nil, err
	}
	id = idx.ResolveID(id)
	t, i := idx.Find(id)
	if i < 0 {
		return nil, a.notFoundTask(id)
	}
	before := *t
	var name, ref, line string
	err = a.whole(func() (err error) {
		if name, err = a.Store.SaveAsset(id, srcName, data); err != nil {
			return err
		}
		ref = core.AssetRef(name)
		line = core.AttachLine(srcName, ref)
		_, err = a.appendBodyLine(idx, id, line)
		return err
	})
	if err != nil {
		return nil, err
	}
	after, _ := idx.Find(id)
	return &AttachResult{
		ID:     id,
		Name:   name,
		Path:   core.AssetPath(name),
		Ref:    ref,
		Line:   line,
		Before: before,
		After:  *after,
	}, nil
}
