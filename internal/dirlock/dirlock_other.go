//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd)

package dirlock

import "os"

// A build target without flock(2) on directories has no board lock: Acquire
// answers ErrUnsupported and the caller carries on unserialized, as every
// furrow before the lock did. furrow ships for linux and darwin only.
func open(string) (*os.File, error) { return nil, ErrUnsupported }

func tryLock(*os.File) (bool, error)   { return false, ErrUnsupported }
func tryShared(*os.File) (bool, error) { return false, ErrUnsupported }
func unlock(*os.File)                  {}
