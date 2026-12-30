package fsstore

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/akira-toriyama/furrow/v12/internal/core"
)

// Every file of a store is reached through an os.Root opened on the store's
// directory, by a name relative to it, and never by a path of its own.
//
// A shared board is what `git pull` wrote, and git writes a symbolic link
// where a commit holds one. Reached by path, a bodies/<id>.md that links to a
// file outside the board was read like a body: `show` printed that file,
// `note` copied it into the board, and an `attach` into a linked
// bodies/assets wrote outside it. So anyone who may push to a board could
// read and write the files of every other clone's user (t-mdv7).
//
// The root refuses a name that leaves it: a link to a path outside, at the
// name or in any directory on the way, and any absolute link. That refusal is
// the kind symlink-escape (leaves), with nothing read and nothing written. A
// relative link that stays inside the store is followed by a read, and a
// write replaces the link with the file it writes: a rename never follows one.
//
// The root is opened for each call and closed after it. A store value holds
// no descriptor, so it needs no Close, and a directory that is replaced
// between two calls is reached where it now is.
//
// The files beside the shards that the store does not hold — config.toml,
// .gitattributes, .local/ — are the app's, and it reaches them the same way,
// through a root on the board's directory (WriteFileIn and the rest). The one
// file furrow writes through a link is the user-level config.toml, which is in
// no board (WriteFileAtomic has why).

// tree is a store's directory, open. Its methods take names relative to it,
// slash-separated, and return either the refusal of a name that leaves the
// directory or the os error as it came.
type tree struct {
	root *os.Root
	dir  string // the directory's path, for a message
	// in is the directory's name in the board that holds it ("" for a board's
	// own): a refusal names its link as the board does, archive/ included.
	in string
}

// open opens the store's directory. A store that lies inside a board
// (Inside) is opened through the board's root, so its own directory may not
// lead out of the board either.
func (s *Store) open() (*tree, error) {
	if s.board == "" {
		r, err := os.OpenRoot(s.root)
		if err != nil {
			return nil, notDir(err, s.root, os.Stat)
		}
		return &tree{root: r, dir: s.root}, nil
	}
	outer, err := os.OpenRoot(s.board)
	if err != nil {
		return nil, notDir(err, s.board, os.Stat)
	}
	defer func() { _ = outer.Close() }()
	name := s.nameInBoard()
	r, err := outer.OpenRoot(name)
	if err != nil {
		return nil, (&tree{root: outer, dir: s.board}).leaves(name, notDir(err, name, outer.Stat))
	}
	return &tree{root: r, dir: s.root, in: name}, nil
}

// notDir is err, the failure to open the directory name as a root, as
// ENOTDIR when a file stands where the directory would be: a store that holds
// no file there (HasTaskShard), as an open of a path under such a file always
// said. os.OpenRoot says it in an error that is text alone.
func notDir(err error, name string, stat func(string) (os.FileInfo, error)) error {
	if fi, serr := stat(name); serr == nil && !fi.IsDir() {
		return &os.PathError{Op: "open", Path: name, Err: syscall.ENOTDIR}
	}
	return err
}

// nameInBoard is the store's directory as the board that holds it names it.
func (s *Store) nameInBoard() string {
	rel, err := filepath.Rel(s.board, s.root)
	if err != nil {
		return s.root // not under the board: the root refuses it
	}
	return filepath.ToSlash(rel)
}

// makeDir creates the store's directory, as open reaches it.
func (s *Store) makeDir() error {
	if s.board == "" {
		return os.MkdirAll(s.root, 0o755)
	}
	outer, err := os.OpenRoot(s.board)
	if err != nil {
		return err
	}
	t := &tree{root: outer, dir: s.board}
	defer t.close()
	return t.mkdirAll(s.nameInBoard())
}

// in runs f on the store's directory, opened for this one call.
func in[T any](s *Store, f func(t *tree) (T, error)) (T, error) {
	t, err := s.open()
	if err != nil {
		var zero T
		return zero, err
	}
	defer t.close()
	return f(t)
}

func (s *Store) readFile(name string) ([]byte, error) {
	return in(s, func(t *tree) ([]byte, error) { return t.readFile(name) })
}

func (s *Store) stat(name string) (os.FileInfo, error) {
	return in(s, func(t *tree) (os.FileInfo, error) { return t.stat(name) })
}

func (s *Store) readDir(name string) ([]os.DirEntry, error) {
	return in(s, func(t *tree) ([]os.DirEntry, error) { return t.readDir(name) })
}

func (s *Store) mkdirAll(name string) error {
	_, err := in(s, func(t *tree) (struct{}, error) { return struct{}{}, t.mkdirAll(name) })
	return err
}

// join joins names of the store's files, which are slash-separated; dirOf is
// the directory of one.
func join(elem ...string) string { return path.Join(elem...) }
func dirOf(name string) string   { return path.Dir(name) }

func (t *tree) close() { _ = t.root.Close() }

func (t *tree) readFile(name string) ([]byte, error) {
	b, err := t.root.ReadFile(name)
	return b, t.leaves(name, err)
}

func (t *tree) stat(name string) (os.FileInfo, error) {
	fi, err := t.root.Stat(name)
	return fi, t.leaves(name, err)
}

// within opens the directory dir once, for a caller that reads many of its
// files, and returns the read of one by its name there: what readFile(join(dir,
// name)) returns, for every name. A read through the tree's own root opens dir
// again for each file, which was most of the time a load of 2,000 shards took.
//
// The directory's own root refuses a name the tree's root follows, a link to
// another directory of the store, and any other failure is the tree's to word,
// so a read that fails there is made again the old way. Where dir cannot be
// opened as a root, every read is. The caller calls done when it has read; read
// is safe to call from several goroutines (os.Root's methods are).
func (t *tree) within(dir string) (read func(name string) ([]byte, error), done func()) {
	whole := func(name string) ([]byte, error) { return t.readFile(join(dir, name)) }
	sub, err := t.root.OpenRoot(dir)
	if err != nil {
		return whole, func() {}
	}
	return func(name string) ([]byte, error) {
		if b, err := sub.ReadFile(name); err == nil {
			return b, nil
		}
		return whole(name)
	}, func() { _ = sub.Close() }
}

// readDir lists the directory name, sorted by filename as os.ReadDir sorts.
func (t *tree) readDir(name string) ([]os.DirEntry, error) {
	d, err := t.root.Open(name)
	if err != nil {
		return nil, t.leaves(name, err)
	}
	defer func() { _ = d.Close() }()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}

func (t *tree) mkdirAll(name string) error {
	return t.leaves(name, t.root.MkdirAll(name, 0o755))
}

// remove deletes the file name; one that is not there is not an error. The
// stat asks first whether the name leaves the directory: a remove takes the
// link itself, so the root would not refuse it, and a store that reads and
// writes nothing through a link does not unlink through one either.
func (t *tree) remove(name string) error {
	if _, err := t.stat(name); core.AsError(err) != nil {
		return err
	}
	if err := t.root.Remove(name); err != nil && !os.IsNotExist(err) {
		return t.leaves(name, err)
	}
	return nil
}

func (t *tree) rename(from, to string) error {
	return t.leaves(to, t.root.Rename(from, to))
}

// stage writes data to a temp file beside name and fsyncs it, and returns the
// temp's name. The temp is the caller's to rename or remove.
func (t *tree) stage(name string, data []byte) (string, error) {
	// A temp is made 0600 and the rename carries that over, so every shard
	// and body a board holds was owner-only — unreadable the moment a board is
	// shared between users, while the directories above were 0755 (t-rns9).
	// A file being replaced keeps the mode it has; a new one gets 0644.
	//
	// The stat is also what refuses a write to a name that leaves the
	// directory: the rename that follows would only replace the link.
	mode := os.FileMode(0o644)
	switch fi, err := t.stat(name); {
	case err == nil:
		mode = fi.Mode().Perm()
	case core.AsError(err) != nil:
		return "", err
	}
	return t.stageAs(name, data, mode)
}

// stageAs is stage with the mode the file is to have.
func (t *tree) stageAs(name string, data []byte, mode os.FileMode) (string, error) {
	dir := path.Dir(name)
	var f *os.File
	var tmp string
	for try := 0; ; try++ {
		tmp = path.Join(dir, tempName())
		var err error
		// #nosec G304 -- a name under the store's root, which refuses any other.
		f, err = t.root.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) || try == 100 {
			if refusal := t.leaves(tmp, err); core.AsError(refusal) != nil {
				return "", refusal
			}
			return "", core.Internalf("", "create temp in %s: %v", t.abs(dir), err)
		}
	}
	fail := func(what string, err error) (string, error) {
		_ = f.Close()
		_ = t.root.Remove(tmp)
		return "", core.Internalf("", "%s temp: %v", what, err)
	}
	if _, err := f.Write(data); err != nil {
		return fail("write", err)
	}
	if err := f.Sync(); err != nil {
		return fail("fsync", err)
	}
	if err := f.Chmod(mode); err != nil {
		return fail("chmod", err)
	}
	if err := f.Close(); err != nil {
		_ = t.root.Remove(tmp)
		return "", core.Internalf("", "close temp: %v", err)
	}
	return tmp, nil
}

// tempName draws a staging file's name: tempPrefix and digits, the name
// os.CreateTemp gave one. sync knows a staging file a killed write left by
// that shape (the app's stagingPath), an older furrow's sync included.
func tempName() string {
	var b [4]byte
	_, _ = rand.Read(b[:]) // never fails: it fills b or the process dies
	return tempPrefix + strconv.FormatUint(uint64(binary.LittleEndian.Uint32(b[:])), 10)
}

// write puts data at name: staged beside it, fsynced, and renamed over it —
// atomic on a single filesystem.
func (t *tree) write(name string, data []byte) error {
	tmp, err := t.stage(name, data)
	if err != nil {
		return err
	}
	if err := t.rename(tmp, name); err != nil {
		_ = t.root.Remove(tmp)
		return failed(err, "", "rename temp -> %s: %v", t.abs(name), err)
	}
	return nil
}

// abs is name as a path, for a message.
func (t *tree) abs(name string) string {
	return filepath.Join(t.dir, filepath.FromSlash(name))
}

// leaves turns the root's refusal of a name that leaves the directory into
// furrow's (symlink-escape), and returns any other error as it came.
func (t *tree) leaves(name string, err error) error {
	if !escapes(err) {
		return err
	}
	link := t.linkOn(name)
	return &core.Error{
		Code:    core.CodeValidation,
		Kind:    core.KindSymlinkEscape,
		Subject: join(t.in, link),
		Msg: t.abs(link) + " leads out of " + t.dir + " (a symbolic link to a path outside it, or to an absolute path), " +
			"and furrow reads and writes only inside a board's directory — nothing was read or written there; " +
			"remove the link, or restore the file from git",
	}
}

// LinksOut returns the refusal that waits at each symbolic link out of the
// store: one of the directories that hold its shards, bodies and assets, or a
// file in one that the store opens. It is for a caller that must say so before
// a read or a write meets one. It opens no file, and what it cannot list, it
// leaves to the call that will read it.
func (s *Store) LinksOut() []*core.Error {
	t, err := s.open()
	if err != nil {
		if ce := core.AsError(err); ce != nil {
			return []*core.Error{ce}
		}
		return nil
	}
	defer t.close()
	out := t.linksOut(core.TaskShards.Dir, isShard)
	out = append(out, t.linksOut(core.EpicShards.Dir, isShard)...)
	bodies := t.linksOut(bodiesDir, func(name string) bool { return strings.HasSuffix(name, ".md") })
	out = append(out, bodies...)
	if len(bodies) > 0 && bodies[0].Subject == join(t.in, bodiesDir) {
		return out // bodies/ itself: its assets/ would name the same link again
	}
	return append(out, t.linksOut(assetsDir, func(string) bool { return true })...)
}

// HaltingLink returns the refusal of the first link out of the store that halts
// more than what is behind it, nil when there is none: a directory of its shards
// or its bodies, or a task shard, which every read and write of a task loads. A
// link at an epic shard, a body or an attached file halts only the commands that
// open it. It lists tasks/ alone, for a caller that runs before every job.
func (s *Store) HaltingLink() *core.Error {
	t, err := s.open()
	if err != nil {
		return core.AsError(err)
	}
	defer t.close()
	for _, dir := range []string{core.EpicShards.Dir, bodiesDir} {
		if _, err := t.stat(dir); core.AsError(err) != nil {
			return core.AsError(err)
		}
	}
	if links := t.linksOut(core.TaskShards.Dir, isShard); len(links) > 0 {
		return links[0]
	}
	return nil
}

func isShard(name string) bool { return strings.HasSuffix(name, ".json") }

// LinksOutIn is LinksOut for name, a directory under dir that no Store holds.
func LinksOutIn(dir, name string) []*core.Error {
	t, err := openIn(dir)
	if err != nil {
		return nil
	}
	defer t.close()
	return t.linksOut(name, func(string) bool { return true })
}

// linksOut is the refusal of the directory dir when it leaves t, else of each
// link in it that does, in name order, among the names opens accepts.
func (t *tree) linksOut(dir string, opens func(name string) bool) []*core.Error {
	entries, err := t.readDir(dir)
	if ce := core.AsError(err); ce != nil {
		return []*core.Error{ce}
	}
	var out []*core.Error
	for _, e := range entries {
		if e.Type()&os.ModeSymlink == 0 || !opens(e.Name()) {
			continue
		}
		if _, err := t.stat(join(dir, e.Name())); core.AsError(err) != nil {
			out = append(out, core.AsError(err))
		}
	}
	return out
}

// pathEscapes is the text of the error an os.Root returns for a name that
// leaves it. The os package does not export the value, so the text is what
// there is to compare; TestALinkOutOfTheStoreIsRefused fails if it changes.
const pathEscapes = "path escapes from parent"

// escapes reports whether err is an os.Root's refusal of a name that leaves
// it. It reads the innermost error, so a file's name cannot pass for one.
func escapes(err error) bool {
	if err == nil {
		return false
	}
	for {
		inner := errors.Unwrap(err)
		if inner == nil {
			return err.Error() == pathEscapes
		}
		err = inner
	}
}

// linkOn names the symbolic link on the way to name that leaves the
// directory: the first one the root will not follow. It returns name when
// there is none to point at (a name that climbs out by itself).
func (t *tree) linkOn(name string) string {
	parts := strings.Split(path.Clean(name), "/")
	for i := range parts {
		at := path.Join(parts[:i+1]...)
		fi, err := t.root.Lstat(at)
		if err != nil {
			break
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if _, err := t.root.Stat(at); escapes(err) {
			return at
		}
	}
	return name
}

// failed is the error of a file operation of the store: err itself when it is
// already furrow's (the refusal of a name that leaves the board), else an
// internal error.
func failed(err error, subject, format string, a ...any) error {
	if ce := core.AsError(err); ce != nil {
		return ce
	}
	return core.Internalf(subject, format, a...)
}
