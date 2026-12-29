package fsstore

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// maxReaders caps the goroutines that read one directory's files. A read of a
// file is system calls, not CPU, and past this many the load of a board of
// 2,300 tasks got no faster (measured on 12 cores, 2026-12-29). Each reader has
// one file open at a time, so a load holds at most this many descriptors and
// the two of its directories, whatever the size of the board.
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
