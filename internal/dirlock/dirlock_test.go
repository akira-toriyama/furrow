//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package dirlock

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestAcquireExcludesASecondHolderUntilRelease(t *testing.T) {
	dir := t.TempDir()
	first, err := Acquire(context.Background(), dir, 0)
	if err != nil {
		t.Fatalf("first Acquire: %v", err)
	}
	if _, err := Acquire(context.Background(), dir, 30*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("second Acquire while held = %v, want ErrTimeout", err)
	}
	first.Release()
	first.Release() // twice is safe
	second, err := Acquire(context.Background(), dir, 0)
	if err != nil {
		t.Fatalf("Acquire after Release: %v", err)
	}
	second.Release()
}

// A waiter gets the lock as soon as the holder lets go, well inside its wait.
func TestAcquireWaitsOutAHolder(t *testing.T) {
	dir := t.TempDir()
	held, err := Acquire(context.Background(), dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(50*time.Millisecond, held.Release)
	start := time.Now()
	l, err := Acquire(context.Background(), dir, 10*time.Second)
	if err != nil {
		t.Fatalf("Acquire behind a holder that releases: %v", err)
	}
	defer l.Release()
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("waited %v for a lock released after 50ms", waited)
	}
}

func TestAcquireStopsOnCancel(t *testing.T) {
	dir := t.TempDir()
	held, err := Acquire(context.Background(), dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	if _, err := Acquire(ctx, dir, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("Acquire under a cancelled context = %v, want context.Canceled", err)
	}
}

func TestAcquireLeavesNothingInTheDirectory(t *testing.T) {
	dir := t.TempDir()
	l, err := Acquire(context.Background(), dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("the lock left %d entr(ies) behind; it must create no file", len(entries))
	}
}

// The lock dies with its holder, and a child the holder started does not
// keep it: the descriptor is close-on-exec. The helper process takes the
// lock, starts a long sleep, and is then killed outright.
func TestLockDiesWithItsHolderAndIsNotInheritedByChildren(t *testing.T) {
	if os.Getenv("DIRLOCK_HELPER_DIR") != "" {
		if _, err := Acquire(context.Background(), os.Getenv("DIRLOCK_HELPER_DIR"), 0); err != nil {
			os.Exit(3)
		}
		child := exec.Command("sleep", "5")
		if err := child.Start(); err != nil {
			os.Exit(4)
		}
		os.Stdout.WriteString("held\n")
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep binary")
	}
	dir := t.TempDir()
	helper := exec.Command(os.Args[0], "-test.run=^TestLockDiesWithItsHolderAndIsNotInheritedByChildren$")
	helper.Env = append(os.Environ(), "DIRLOCK_HELPER_DIR="+dir)
	out, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := out.Read(buf); err != nil || string(buf) != "held\n" {
		t.Fatalf("helper did not take the lock: %q %v", buf, err)
	}
	if _, err := Acquire(context.Background(), dir, 0); !errors.Is(err, ErrTimeout) {
		t.Fatalf("Acquire while the helper holds the lock = %v, want ErrTimeout", err)
	}
	if err := helper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = helper.Wait()
	// The helper's `sleep` child is still alive here; it must not hold the lock.
	l, err := Acquire(context.Background(), dir, 2*time.Second)
	if err != nil {
		t.Fatalf("Acquire after the holder was killed = %v, want the lock", err)
	}
	l.Release()
}

// Held answers for the holder that is there now, takes nothing itself, and
// two askers do not see each other.
func TestHeldSeesAHolderAndKeepsNothing(t *testing.T) {
	dir := t.TempDir()
	if held, err := Held(dir); err != nil || held {
		t.Fatalf("Held on a free directory = %v, %v", held, err)
	}
	l, err := Acquire(context.Background(), dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if held, err := Held(dir); err != nil || !held {
			t.Fatalf("Held while another open holds the lock = %v, %v", held, err)
		}
	}
	l.Release()
	if held, err := Held(dir); err != nil || held {
		t.Fatalf("Held after the release = %v, %v", held, err)
	}
	again, err := Acquire(context.Background(), dir, 0)
	if err != nil {
		t.Fatalf("Acquire after Held asked: %v", err)
	}
	again.Release()
}

// The lock is free as soon as Release or Held has returned, also while a child
// that another goroutine is starting has a copy of the descriptor: it has one
// from its fork until its exec, and a flock goes with the open file, not with
// the descriptor. On a loaded machine that was long enough for an Acquire that
// does not wait to find a lock "still held" that its holder had let go
// (t-2dv4). The dup is that child's copy.
func TestTheLockIsFreeOnceLetGoWhileAChildHasTheDescriptor(t *testing.T) {
	forked := func(t *testing.T, f *os.File) {
		t.Helper()
		fd, err := syscall.Dup(int(f.Fd())) // #nosec G115 -- a file descriptor fits an int
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = syscall.Close(fd) })
	}
	assertFree := func(t *testing.T, dir string) {
		t.Helper()
		l, err := Acquire(context.Background(), dir, 0)
		if err != nil {
			t.Errorf("Acquire = %v, want the lock", err)
		}
		l.Release()
	}
	t.Run("after Release", func(t *testing.T) {
		dir := t.TempDir()
		l, err := Acquire(context.Background(), dir, 0)
		if err != nil {
			t.Fatal(err)
		}
		forked(t, l.f)
		l.Release()
		assertFree(t, dir)
	})
	t.Run("after Held", func(t *testing.T) {
		dir := t.TempDir()
		f, err := open(dir)
		if err != nil {
			t.Fatal(err)
		}
		forked(t, f)
		if held, err := heldElsewhere(f); err != nil || held {
			t.Fatalf("heldElsewhere on a free directory = %v, %v", held, err)
		}
		assertFree(t, dir)
	})
}
