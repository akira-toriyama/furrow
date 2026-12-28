// Package dirlock is an exclusive, advisory, cross-process lock on a
// directory, taken on the directory itself: no lock file is created, so
// nothing appears in `git status` and nothing is left behind. The operating
// system owns the lock and drops it when the holding process exits, however
// it exits, so a crashed or killed holder never has to be cleaned up after.
//
// It is furrow's board lock (internal/app's LockBoard); it loads and writes
// nothing of the store.
package dirlock

import (
	"context"
	"errors"
	"os"
	"time"
)

// ErrTimeout is Acquire's error when another process still held the lock
// after the wait.
var ErrTimeout = errors.New("dirlock: the lock is still held")

// ErrUnsupported is Acquire's error when the lock cannot exist here: the
// build target has no directory lock, or the filesystem refuses one.
var ErrUnsupported = errors.New("dirlock: not supported here")

// Poll bounds between two attempts while another process holds the lock.
const (
	pollMin = time.Millisecond
	pollMax = 10 * time.Millisecond
)

// Lock is a held lock. The zero value is not usable; Acquire makes one.
type Lock struct{ f *os.File }

// Release gives the lock up. It is safe on a nil Lock and safe to call twice.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	letGo(l.f)
	l.f = nil
}

// letGo gives up what f holds and closes it. The lock is free once it returns,
// which the close alone does not promise (unlock).
func letGo(f *os.File) {
	unlock(f)
	_ = f.Close()
}

// Acquire takes the lock on dir, polling for up to wait while another process
// holds it (wait <= 0 tries once). It returns ErrTimeout when the wait ran
// out, ErrUnsupported when no lock can be had here, and ctx's error when ctx
// was cancelled first.
func Acquire(ctx context.Context, dir string, wait time.Duration) (*Lock, error) {
	f, err := open(dir)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for delay := pollMin; ; delay = min(delay*2, pollMax) {
		got, err := tryLock(f)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		if got {
			return &Lock{f: f}, nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			_ = f.Close()
			return nil, ErrTimeout
		}
		timer := time.NewTimer(min(delay, left))
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Held reports whether another open of dir holds the lock right now, without
// waiting and without keeping anything: the question of a reader, which takes
// no turn at the board. An error is ErrUnsupported, or dir not opening.
func Held(dir string) (bool, error) {
	f, err := open(dir)
	if err != nil {
		return false, err
	}
	return heldElsewhere(f)
}

// heldElsewhere asks Held's question of f, an open of the directory, and lets
// f go: the shared lock it asks with refuses an Acquire while it lasts.
func heldElsewhere(f *os.File) (bool, error) {
	defer letGo(f)
	free, err := tryShared(f)
	return err == nil && !free, err
}
