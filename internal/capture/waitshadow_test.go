package capture

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

// fakeShadow answers every ROLE with the next of states ("state offset"),
// repeating the last one, and stands in for a shadow Valkey.
func fakeShadow(t *testing.T, states []string) *repl.Client {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		for i := 0; ; i++ {
			// Read one command: *1, $4, ROLE.
			for range 3 {
				if _, err := r.ReadString('\n'); err != nil {
					return
				}
			}
			var state string
			var off int64
			fmt.Sscanf(states[min(i, len(states)-1)], "%s %d", &state, &off)
			fmt.Fprintf(conn, "*5\r\n$5\r\nslave\r\n$9\r\n127.0.0.1\r\n:7380\r\n$%d\r\n%s\r\n:%d\r\n", len(state), state, off)
		}
	}()
	c, err := repl.DialClient(context.Background(), ln.Addr().String(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func shortWaits(t *testing.T, stall, max time.Duration) {
	oldStall, oldMax := shadowWaitTimeout, shadowWaitMax
	shadowWaitTimeout, shadowWaitMax = stall, max
	t.Cleanup(func() { shadowWaitTimeout, shadowWaitMax = oldStall, oldMax })
}

// A shadow that keeps moving is waited for, even past the stall timeout:
// right after a full sync it may still be loading its snapshot.
func TestWaitShadowSlowButMoving(t *testing.T) {
	shortWaits(t, 30*time.Millisecond, 5*time.Second)
	var states []string
	for i := range 400 { // still loading for a while, then catching up slowly
		if i < 200 {
			states = append(states, "sync -1")
		} else {
			states = append(states, fmt.Sprintf("connected %d", 1000+(i-200)*5))
		}
	}
	states = append(states, "connected 2000")
	start := time.Now()
	if err := waitShadow(fakeShadow(t, states), 2000); err != nil {
		t.Fatalf("waitShadow: %v", err)
	}
	if time.Since(start) < 30*time.Millisecond {
		t.Fatalf("test did not outlast the stall timeout (%v)", time.Since(start))
	}
}

// A shadow that stops moving is given up on after the stall timeout.
func TestWaitShadowStalled(t *testing.T) {
	shortWaits(t, 50*time.Millisecond, 5*time.Second)
	start := time.Now()
	err := waitShadow(fakeShadow(t, []string{"connected 1000"}), 2000)
	if !errors.Is(err, errShadowBehind) || !errors.Is(err, errShadowLost) {
		t.Fatalf("err = %v, want shadow behind", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("gave up after %v, want about the stall timeout", d)
	}
}

// Even a moving shadow is not waited for beyond the cap.
func TestWaitShadowCap(t *testing.T) {
	shortWaits(t, time.Second, 80*time.Millisecond)
	var states []string
	for i := range 100000 {
		states = append(states, fmt.Sprintf("connected %d", i))
	}
	err := waitShadow(fakeShadow(t, states), 1<<40)
	if !errors.Is(err, errShadowBehind) || !strings.Contains(err.Error(), "want") {
		t.Fatalf("err = %v, want shadow behind", err)
	}
}

// Passing the checkpoint offset still stops the recorder.
func TestWaitShadowPast(t *testing.T) {
	shortWaits(t, time.Second, 5*time.Second)
	err := waitShadow(fakeShadow(t, []string{"connected 3000"}), 2000)
	var stop errStop
	if !errors.As(err, &stop) {
		t.Fatalf("err = %v, want errStop", err)
	}
}
