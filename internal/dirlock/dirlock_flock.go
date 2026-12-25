//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package dirlock

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// open opens the directory read-only. os.Open sets close-on-exec, so a child
// process (git, $EDITOR) never inherits the descriptor — and with it the lock.
func open(dir string) (*os.File, error) { return os.Open(dir) } // #nosec G304 -- the board directory furrow already resolved

// tryLock makes one non-blocking flock(2) attempt. flock locks belong to the
// open file, so two opens of one directory exclude each other even inside one
// process, and the kernel releases the lock when the last descriptor closes —
// which a process's exit does for it.
func tryLock(f *os.File) (bool, error) { return flock(f, syscall.LOCK_EX) }

// tryShared makes one non-blocking attempt at a shared lock, which only an
// exclusive holder refuses: Held asks with it, so that two readers asking at
// once do not answer each other "held".
func tryShared(f *os.File) (bool, error) { return flock(f, syscall.LOCK_SH) }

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
