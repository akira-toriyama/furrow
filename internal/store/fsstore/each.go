package fsstore

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// maxReaders caps the goroutines that read one directory's files, and with
// them the descriptors a load holds at once: a reader has one file open at a
// time, whatever the size of the board.
//
// Eight is the measured choice (2026-12-30, a board of 2,300 tasks, 12 CPUs,
// load average 4 to 6). Median ms of `ls --json`, for the first run on a board
// just cloned, whose files are not in the page cache, and for a warm one:
//
//	readers    1    4      8   12
//	first    297  110  82-85   80
//	warm      80   48     49   51
//
// Twelve gain little on the first run and make a warm `show` and `ls -q` 6 and
// 12% slower. Four are as fast on a warm board, and 8% faster at `search`, but
// 30% slower on the first run.
const maxReaders = 8

// eachOf runs f(i) for every i in [0, n) and returns when every call has: on
// up to maxReaders goroutines, and no more than the CPUs this process may use.
// f is called once for each i, in no order.
func eachOf(n int, f func(i int)) {
	workers := min(runtime.GOMAXPROCS(0), maxReaders, n)
	if workers <= 1 {
		for i := range n {
			f(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := int(next.Add(1) - 1); i < n; i = int(next.Add(1) - 1) {
				f(i)
			}
		})
	}
	wg.Wait()
}
