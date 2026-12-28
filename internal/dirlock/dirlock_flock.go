//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package dirlock

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// open opens the directory read-only. os.Open sets close-on-exec, so no
// program furrow runs (git, $EDITOR) has the descriptor, and with it the lock.
// The child has both from the fork until that exec, though (unlock).
func open(dir string) (*os.File, error) { return os.Open(dir) } // #nosec G304 -- the board directory furrow already resolved

// tryLock makes one non-blocking flock(2) attempt. flock locks belong to the
// open file, so two opens of one directory exclude each other even inside one
// process, and the kernel releases the lock when the last descriptor closes —
// which a process's exit does for it — or when one of them unlocks it.
func tryLock(f *os.File) (bool, error) { return flock(f, syscall.LOCK_EX) }

// tryShared makes one non-blocking attempt at a shared lock, which only an
// exclusive holder refuses: Held asks with it, so that two readers asking at
// once do not answer each other "held".
func tryShared(f *os.File) (bool, error) { return flock(f, syscall.LOCK_SH) }

// unlock drops the lock whoever else has the open file. Closing it does not: a
// child that another goroutine is starting holds a copy of every descriptor
// from its fork until its exec, and with the copy a lock whose holder had let
// it go. Beside 8 goroutines that kept starting programs, an Acquire that did
// not wait was refused in 6,673 of 51,083 rounds, and with the unlock in none
// of 71,829 (macOS, t-2dv4). An error leaves it to the close.
func unlock(f *os.File) { _, _ = flock(f, syscall.LOCK_UN) }

func flock(f *os.File, how int) (bool, error) {
	for {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB) // #nosec G115 -- a file descriptor fits an int
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return false, nil
		case errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EOPNOTSUPP),
			errors.Is(err, syscall.ENOLCK), errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.EINVAL):
			return false, fmt.Errorf("%w: flock: %v", ErrUnsupported, err)
		default:
			return false, fmt.Errorf("flock: %w", err)
		}
	}
}
