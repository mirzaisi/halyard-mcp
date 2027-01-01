//go:build windows

package ipc

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// grow calls itself depth times with a frame of about 512 bytes, so the
// read below starts at a random place in the goroutine's stack and its
// helper calls cross stack boundaries (stack growth copies the stack).
//
//go:noinline
func grow(depth int, f func()) byte {
	var pad [512]byte
	pad[depth%512] = byte(depth)
	if depth == 0 {
		f()
		return pad[0]
	}
	return grow(depth-1, f) + pad[1]
}

// Many connections reading with short deadlines while their goroutines' stacks
// grow and the collector runs: the memory overlapped I/O hands to the kernel
// must not move (pipeOp). With the OVERLAPPED structure on the goroutine
// stack this crashed the process ("unexpected signal during runtime
// execution") in 2 of 3 runs of 25 s (stress TestTwentyClientsAtOnce,
// long run); with pipeOp, 3 of 3 runs were clean.
func TestOverlappedMemoryNeverMoves(t *testing.T) {
	addr := fmt.Sprintf(`\\.\pipe\halyard-ovstack-%d`, time.Now().UnixNano())
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				// the server writes a byte now and then and closes at random
				for i := 0; ; i++ {
					select {
					case <-stop:
						c.Close()
						return
					default:
					}
					time.Sleep(time.Duration(i%3) * time.Millisecond)
					if _, err := c.Write([]byte{1}); err != nil {
						c.Close()
						return
					}
					if i%50 == 49 {
						c.Close()
						return
					}
				}
			}()
		}
	}()
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
				time.Sleep(time.Millisecond)
			}
		}
	}()
	var ops atomic.Int64
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for r := 0; ; r++ {
				select {
				case <-stop:
					return
				default:
				}
				c, err := dial(addr, 3*time.Second)
				if err != nil {
					continue
				}
				for k := 0; k < 30; k++ {
					grow((g*31+r*7+k*13)%300, func() {
						b := make([]byte, 64)
						_ = c.SetReadDeadline(time.Now().Add(time.Duration(k%3) * time.Millisecond))
						_, _ = c.Read(b)
						ops.Add(1)
					})
				}
				c.Close()
			}
		}(g)
	}
	time.Sleep(15 * time.Second)
	close(stop)
	wg.Wait()
	t.Logf("%d reads", ops.Load())
}
