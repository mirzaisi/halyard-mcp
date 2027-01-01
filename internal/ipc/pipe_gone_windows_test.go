//go:build windows

package ipc

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

// hangUp connects to the pipe and closes the connection at once, as a
// client that gave up would (the owner's log, 28 Dec: "The pipe is being
// closed", ERROR_NO_DATA from ConnectNamedPipe, ended Serve for good).
func hangUp(t *testing.T, addr string) {
	t.Helper()
	c, err := dial(addr, 5*time.Second)
	if err != nil {
		t.Errorf("dial: %v", err)
		return
	}
	c.Close()
}

// A client that connected and hung up before its connection was accepted
// does not end the listening: the first Accept meets exactly that.
func TestAClientThatHungUpBeforeAcceptIsSkipped(t *testing.T) {
	addr := testAddr(t)
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	hangUp(t, addr) // before anything accepts
	done, _ := serveBG(t, l, ServeOptions{}, echo)
	callOnce(t, addr, "after-hang-up")
	select {
	case err := <-done:
		t.Fatalf("Serve ended: %v", err)
	default:
	}
}

// 200 clients that connect and hang up at once, while others make calls:
// every call answers, and the next one too.
func TestTwoHundredHangUpsWhileOthersWork(t *testing.T) {
	addr := testAddr(t)
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	done, _ := serveBG(t, l, ServeOptions{}, echo)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for w := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := Dial(addr)
			if err != nil {
				t.Errorf("worker %d: %v", w, err)
				return
			}
			defer c.Close()
			for {
				select {
				case <-stop:
					return
				default:
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				r, err := c.Call(ctx, "work", nil)
				cancel()
				if err != nil || r.Text != "work" {
					t.Errorf("worker %d: %v %q", w, err, r.Text)
					return
				}
			}
		}()
	}
	var hw sync.WaitGroup
	for range 4 {
		hw.Add(1)
		go func() {
			defer hw.Done()
			for range 50 {
				hangUp(t, addr)
			}
		}()
	}
	hw.Wait()
	close(stop)
	wg.Wait()
	callOnce(t, addr, "next")
	select {
	case err := <-done:
		t.Fatalf("Serve ended: %v", err)
	default:
	}
}

// A listener opened again while a connection of the broken one still holds
// an instance of the name: Listen refuses (the name is in use), ListenAgain
// joins it, and both the old connection and a new one answer.
func TestListenAgainWhileAConnectionStays(t *testing.T) {
	addr := testAddr(t)
	l, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	var broken breaking
	broken.Listener = l
	var once sync.Once
	gate := make(chan struct{})
	// the first connection is accepted, then the listener breaks
	wrapped := &gated{Listener: &broken, first: func() { once.Do(func() { close(gate) }) }}
	reopened := make(chan error, 1)
	serveBG(t, wrapped, ServeOptions{Reopen: func() (net.Listener, error) {
		if _, err := Listen(addr); err == nil {
			reopened <- nil
		} else {
			reopened <- err
		}
		return ListenAgain(addr)
	}}, echo)
	old, err := Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	<-gate
	if err := <-reopened; !errors.Is(err, ErrInUse) {
		t.Fatalf("Listen while a connection holds the name: %v", err)
	}
	callOnce(t, addr, "new")
	if r, err := old.Call(context.Background(), "old", nil); err != nil || r.Text != "old" {
		t.Fatalf("old connection: %v %q", err, r.Text)
	}
}

// gated accepts one connection from its listener, then lets the listener
// break (breaking's once fires on the second Accept).
type gated struct {
	net.Listener
	n     int
	first func()
}

func (g *gated) Accept() (net.Conn, error) {
	g.n++
	if g.n == 1 {
		b := g.Listener.(*breaking)
		c, err := b.Listener.Accept()
		g.first()
		return c, err
	}
	return g.Listener.Accept()
}
