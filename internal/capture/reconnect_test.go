package capture

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/parse"
	"github.com/BilalSubhani/chronokey/internal/repl"
)

// proxy forwards TCP connections to target and can cut them, either at once
// or right after a given byte pattern passes from the primary to Chronokey.
type proxy struct {
	ln     net.Listener
	target string

	mu       sync.Mutex
	conns    []net.Conn
	cutAfter []byte
	cut      chan struct{} // closed when a pattern cut happened
	paused   bool          // refuse new connections
}

func newProxy(t *testing.T, target string) *proxy {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &proxy{ln: ln, target: target}
	t.Cleanup(func() { ln.Close(); p.cutAll() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			paused := p.paused
			p.mu.Unlock()
			if paused {
				c.Close()
				continue
			}
			go p.serve(c)
		}
	}()
	return p
}

func (p *proxy) addr() string { return p.ln.Addr().String() }

func (p *proxy) serve(client net.Conn) {
	server, err := net.Dial("tcp", p.target)
	if err != nil {
		client.Close()
		return
	}
	p.mu.Lock()
	p.conns = append(p.conns, client, server)
	p.mu.Unlock()
	go func() { io.Copy(server, client); server.Close() }()

	// Primary to Chronokey: watch for the cut pattern.
	buf := make([]byte, 32<<10)
	var tail []byte
	for {
		n, err := server.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			p.mu.Lock()
			pat := p.cutAfter
			p.mu.Unlock()
			if pat != nil {
				window := append(tail, chunk...)
				if i := bytes.Index(window, pat); i >= 0 {
					end := i + len(pat) - len(tail) // pattern end within chunk
					client.Write(chunk[:end])
					p.mu.Lock()
					p.cutAfter = nil
					close(p.cut)
					p.mu.Unlock()
					client.Close()
					server.Close()
					return
				}
				tail = append(tail[:0:0], window[max(0, len(window)-len(pat)+1):]...)
			}
			if _, werr := client.Write(chunk); werr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	client.Close()
	server.Close()
}

func (p *proxy) cutAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		c.Close()
	}
	p.conns = nil
}

// setPaused makes the proxy refuse (true) or accept (false) new connections.
func (p *proxy) setPaused(v bool) {
	p.mu.Lock()
	p.paused = v
	p.mu.Unlock()
}

func (p *proxy) cutAfterBytes(pat []byte) <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cutAfter = pat
	p.cut = make(chan struct{})
	return p.cut
}

// TestReconnectResumes cuts the connection to the primary twice: once
// between commands while writes continue, and once in the middle of a
// MULTI/EXEC block. Chronokey must resume with +CONTINUE both times, log
// every change exactly once, and keep the shadow identical (an INCR inside
// the cut transaction would differ if the shadow applied it twice).
func TestReconnectResumes(t *testing.T) {
	addr, shadowAddr := os.Getenv("CHRONOKEY_TEST_PRIMARY"), os.Getenv("CHRONOKEY_TEST_SHADOW")
	if addr == "" || shadowAddr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY or CHRONOKEY_TEST_SHADOW not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	px := newProxy(t, addr)
	prefix := "chronokey-reconnect-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"

	var mu sync.Mutex
	var syncs []repl.SyncResult
	seen := map[string]int{} // "CMD key" -> count, for this test's keys
	var order []string
	runErr := make(chan error, 1)
	go func() {
		runErr <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: px.addr(), User: "chronokey",
				Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow: &ShadowConfig{Addr: shadowAddr},
			OnSync: func(r repl.SyncResult) { mu.Lock(); syncs = append(syncs, r); mu.Unlock() },
			OnChange: func(c parse.Change) error {
				if len(c.Keys) == 1 && strings.HasPrefix(c.Keys[0], prefix) {
					id := c.Cmd + " " + strings.TrimPrefix(c.Keys[0], prefix)
					mu.Lock()
					seen[id]++
					order = append(order, id)
					mu.Unlock()
				}
				return nil
			},
		})
	}()

	numSyncs := func() int { mu.Lock(); defer mu.Unlock(); return len(syncs) }
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		for !cond() {
			select {
			case err := <-runErr:
				t.Fatalf("Run stopped while waiting for %s: %v", what, err)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", what)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	seenCount := func(id string) int { mu.Lock(); defer mu.Unlock(); return seen[id] }

	c := dial(t, addr)
	waitFor("first sync", func() bool { return numSyncs() == 1 })
	// Writes right after PSYNC may race the snapshot; wait until one arrives.
	waitFor("stream", func() bool { c.do(t, "SET", prefix+"ready", "1"); return seenCount("SET ready") > 0 })

	// Cut 1: between commands, then keep writing while disconnected.
	for i := range 20 {
		c.do(t, "SET", prefix+"a"+strconv.Itoa(i), "v")
	}
	px.cutAll()
	for i := range 20 {
		c.do(t, "SET", prefix+"b"+strconv.Itoa(i), "v")
	}
	waitFor("second sync", func() bool { return numSyncs() >= 2 })

	// Cut 2: in the middle of a transaction, right after its first command.
	cut := px.cutAfterBytes([]byte(prefix + "txn-first"))
	c.do(t, "MULTI")
	c.do(t, "SET", prefix+"txn-first", "1")
	c.do(t, "INCR", prefix+"txn-counter")
	c.do(t, "SELECT", "4")
	c.do(t, "SET", prefix+"txn-db4", "1")
	c.do(t, "EXEC")
	c.do(t, "SELECT", "0")
	select {
	case <-cut:
	case <-ctx.Done():
		t.Fatal("transaction cut never happened")
	}
	waitFor("third sync", func() bool { return numSyncs() >= 3 })
	c.do(t, "SET", prefix+"done", "1")
	waitFor("last change", func() bool { return seenCount("SET done") > 0 })

	mu.Lock()
	for i, s := range syncs[1:] {
		if s.Full {
			t.Errorf("reconnect %d did a full resync, want +CONTINUE", i+1)
		}
	}
	var want []string
	want = append(want, "SET ready")
	for i := range 20 {
		want = append(want, "SET a"+strconv.Itoa(i))
	}
	for i := range 20 {
		want = append(want, "SET b"+strconv.Itoa(i))
	}
	want = append(want, "SET txn-first", "INCR txn-counter", "SET txn-db4", "SET done")
	// "ready" may have been written more than once while waiting.
	var got []string
	for _, id := range order {
		if id != "SET ready" || len(got) == 0 {
			got = append(got, id)
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("change log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	mu.Unlock()

	// The shadow must match the primary, including the counter.
	primary, err := repl.DialClient(ctx, addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer primary.Close()
	shadow, err := repl.DialClient(ctx, shadowAddr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer shadow.Close()
	waitFor("shadow catch-up", func() bool {
		sv, _ := shadow.Do("INFO", "replication")
		return fieldInt(string(sv.Str), "master_repl_offset") >= replOffset(t, primary)
	})
	for _, k := range []string{"txn-counter", "txn-first", "a0", "b19", "done"} {
		pv, _ := primary.Do("GET", prefix+k)
		sv, _ := shadow.Do("GET", prefix+k)
		if string(pv.Str) != string(sv.Str) || pv.Null != sv.Null {
			t.Errorf("%s: primary %q, shadow %q", k, pv.Str, sv.Str)
		}
	}
	primary.Do("SELECT", "4")
	pv, _ := primary.Do("GET", prefix+"txn-db4")
	shadow.Do("SELECT", "4")
	sv, _ := shadow.Do("GET", prefix+"txn-db4")
	if string(pv.Str) != "1" || string(sv.Str) != "1" {
		t.Errorf("txn-db4 in db 4: primary %q, shadow %q", pv.Str, sv.Str)
	}

	cancel()
	<-runErr
}

// TestReconnectFallsBackToFullResync keeps Chronokey away from the primary
// while more data is written than the primary's backlog holds. The primary
// then can't resume, so Chronokey must do a full resync, rebuild the shadow
// from the new snapshot, and carry on logging.
func TestReconnectFallsBackToFullResync(t *testing.T) {
	addr, shadowAddr := os.Getenv("CHRONOKEY_TEST_PRIMARY"), os.Getenv("CHRONOKEY_TEST_SHADOW")
	if addr == "" || shadowAddr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY or CHRONOKEY_TEST_SHADOW not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	admin, err := repl.DialClient(ctx, addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	// Shrink the backlog to the minimum (16 KB) for this test only.
	v, err := admin.Do("CONFIG", "GET", "repl-backlog-size")
	if err != nil || len(v.Elems) != 2 {
		t.Fatalf("CONFIG GET repl-backlog-size: %v %+v", err, v)
	}
	orig := string(v.Elems[1].Str)
	if _, err := admin.Do("CONFIG", "SET", "repl-backlog-size", "16384"); err != nil {
		t.Fatal(err)
	}
	defer admin.Do("CONFIG", "SET", "repl-backlog-size", orig)

	px := newProxy(t, addr)
	prefix := "chronokey-fullresync-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"

	var mu sync.Mutex
	var syncs []repl.SyncResult
	seen := map[string]bool{}
	runErr := make(chan error, 1)
	go func() {
		runErr <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: px.addr(), User: "chronokey",
				Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow: &ShadowConfig{Addr: shadowAddr},
			OnSync: func(r repl.SyncResult) { mu.Lock(); syncs = append(syncs, r); mu.Unlock() },
			OnChange: func(c parse.Change) error {
				if len(c.Keys) == 1 {
					mu.Lock()
					seen[c.Keys[0]] = true
					mu.Unlock()
				}
				return nil
			},
		})
	}()
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		for {
			mu.Lock()
			ok := cond()
			mu.Unlock()
			if ok {
				return
			}
			select {
			case err := <-runErr:
				t.Fatalf("Run stopped while waiting for %s: %v", what, err)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", what)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}

	c := dial(t, addr)
	waitFor("first sync", func() bool { return len(syncs) == 1 })
	waitFor("stream", func() bool {
		c.do(t, "SET", prefix+"ready", "1")
		return seen[prefix+"ready"]
	})

	// Disconnect and stay away while ~200 KB is written, far more than the
	// 16 KB backlog.
	px.setPaused(true)
	px.cutAll()
	big := strings.Repeat("x", 1000)
	for i := range 200 {
		c.do(t, "SET", prefix+"gap"+strconv.Itoa(i), big)
	}
	px.setPaused(false)

	waitFor("full resync", func() bool { return len(syncs) >= 2 })
	mu.Lock()
	if !syncs[len(syncs)-1].Full {
		t.Errorf("reconnect after backlog overflow: got +CONTINUE, want a full resync")
	}
	mu.Unlock()

	// Writes after the full resync are logged, and the shadow (rebuilt from
	// the new snapshot) has the data written during the gap.
	waitFor("change after full resync", func() bool {
		c.do(t, "SET", prefix+"after", "1")
		return seen[prefix+"after"]
	})
	shadow, err := repl.DialClient(ctx, shadowAddr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer shadow.Close()
	// On a timeout, say where the shadow got stuck (it failed once in CI
	// on Valkey 8.1 with no clue why).
	var shadowInfo string
	var primaryOffset int64
	defer func() {
		if t.Failed() {
			t.Logf("primary offset %d; shadow INFO replication:\n%s", primaryOffset, shadowInfo)
		}
	}()
	waitFor("shadow catch-up", func() bool {
		sv, _ := shadow.Do("INFO", "replication")
		shadowInfo, primaryOffset = string(sv.Str), replOffset(t, admin)
		return fieldInt(shadowInfo, "master_repl_offset") >= primaryOffset
	})
	for _, k := range []string{"gap0", "gap199", "after"} {
		pv, _ := admin.Do("GET", prefix+k)
		sv, _ := shadow.Do("GET", prefix+k)
		if string(pv.Str) != string(sv.Str) {
			t.Errorf("%s: primary %d bytes, shadow %d bytes", k, len(pv.Str), len(sv.Str))
		}
	}
	keys := []string{"DEL", prefix + "ready", prefix + "after"}
	for i := range 200 {
		keys = append(keys, prefix+"gap"+strconv.Itoa(i))
	}
	admin.Do(keys...)

	cancel()
	<-runErr
}
