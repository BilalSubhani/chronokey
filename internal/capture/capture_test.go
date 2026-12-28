package capture

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/parse"
	"github.com/BilalSubhani/chronokey/internal/repl"
)

// TestRunRealPrimary follows a real primary and checks the change log for a
// plain write, a transaction and a write in another database. It is skipped
// unless CHRONOKEY_TEST_PRIMARY is set (see internal/repl TestRealPrimary).
func TestRunRealPrimary(t *testing.T) {
	addr := os.Getenv("CHRONOKEY_TEST_PRIMARY")
	if addr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY not set")
	}
	needKeySpecs(t, addr)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	changes := make(chan parse.Change, 100)
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey",
				Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			OnChange: func(c parse.Change) error { changes <- c; return nil },
		})
	}()

	prefix := "chronokey-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	c := dial(t, addr)
	// Writes made before the full resync are in the snapshot, not the
	// stream, so wait until the first marker write shows up.
	for {
		c.do(t, "SET", prefix+"marker", "1")
		select {
		case ch := <-changes:
			if len(ch.Keys) == 1 && ch.Keys[0] == prefix+"marker" {
				goto synced
			}
		case err := <-done:
			t.Fatalf("Run stopped: %v", err)
		case <-time.After(500 * time.Millisecond):
		}
	}
synced:
	// Later marker writes may still arrive; the checks below skip them.

	c.do(t, "MULTI")
	c.do(t, "INCR", prefix+"a")
	c.do(t, "HSET", prefix+"h", "f", "v")
	c.do(t, "EXEC")
	c.do(t, "SELECT", "5")
	c.do(t, "SET", prefix+"db5", "v")
	c.do(t, "DEL", prefix+"db5")
	c.do(t, "SELECT", "0")

	want := []struct {
		cmd, key string
		db       int
		txn      bool
	}{
		{"INCR", prefix + "a", 0, true},
		{"HSET", prefix + "h", 0, true},
		{"SET", prefix + "db5", 5, false},
		{"DEL", prefix + "db5", 5, false},
	}
	var txn int64
	for i, w := range want {
		var ch parse.Change
		// Skip markers and writes from other tests sharing the primary.
		for ch.Cmd == "" || len(ch.Keys) != 1 || ch.Keys[0] == prefix+"marker" ||
			!strings.HasPrefix(ch.Keys[0], prefix) {
			select {
			case ch = <-changes:
			case err := <-done:
				t.Fatalf("Run stopped: %v", err)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for change %d", i)
			}
		}
		if ch.Cmd != w.cmd || len(ch.Keys) != 1 || ch.Keys[0] != w.key || ch.DB != w.db || (ch.TxnID != 0) != w.txn {
			t.Errorf("change %d = %+v, want %+v", i, ch, w)
		}
		if w.txn {
			if txn != 0 && ch.TxnID != txn {
				t.Errorf("change %d: txn %d, want %d", i, ch.TxnID, txn)
			}
			txn = ch.TxnID
		}
	}
	c.do(t, "DEL", prefix+"marker", prefix+"a", prefix+"h")

	cancel()
	if err := <-done; err != context.Canceled {
		t.Errorf("Run returned %v after cancel, want context.Canceled", err)
	}
}

type client struct {
	r *repl.Reader
	w *bufio.Writer
}

func dial(t *testing.T, addr string) *client {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &client{r: repl.NewReader(conn), w: bufio.NewWriter(conn)}
}

func (c *client) do(t *testing.T, args ...string) {
	t.Helper()
	c.w.Write(repl.AppendCommand(nil, args...))
	if err := c.w.Flush(); err != nil {
		t.Fatal(err)
	}
	v, err := c.r.ReadValue()
	if err != nil || v.Kind == repl.Error {
		t.Fatalf("%v: %v %s", args, err, v.Str)
	}
}

// TestRunWithShadow checks that the shadow ends up identical to the primary:
// same replication offset and byte-identical DUMPs. It needs a primary and a
// shadow; skipped unless CHRONOKEY_TEST_PRIMARY and CHRONOKEY_TEST_SHADOW
// are set (the dev servers: 127.0.0.1:6379 and 127.0.0.1:6380).
func TestRunWithShadow(t *testing.T) {
	addr, shadowAddr := os.Getenv("CHRONOKEY_TEST_PRIMARY"), os.Getenv("CHRONOKEY_TEST_SHADOW")
	if addr == "" || shadowAddr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY or CHRONOKEY_TEST_SHADOW not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	prefix := "chronokey-shadow-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	c := dial(t, addr)
	// Before the sync: these reach the shadow through the snapshot.
	c.do(t, "SET", prefix+"str", "hello")
	c.do(t, "RPUSH", prefix+"list", "a", "b", "c")
	c.do(t, "ZADD", prefix+"z", "1", "a", "2", "b")

	runErr := make(chan error, 1)
	go func() {
		runErr <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey",
				Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow:   &ShadowConfig{Addr: shadowAddr},
			OnChange: func(parse.Change) error { return nil },
		})
	}()

	shadow, err := repl.DialClient(ctx, shadowAddr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer shadow.Close()
	primary, err := repl.DialClient(ctx, addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer primary.Close()

	// Wait for the shadow to be linked to us and caught up.
	waitCaughtUp := func() {
		t.Helper()
		for {
			pOff := replOffset(t, primary)
			info, err := shadow.Do("INFO", "replication")
			if err != nil {
				t.Fatal(err)
			}
			s := string(info.Str)
			if strings.Contains(s, "master_link_status:up") && fieldInt(s, "master_repl_offset") >= pOff {
				return
			}
			select {
			case err := <-runErr:
				t.Fatalf("Run stopped: %v", err)
			case <-ctx.Done():
				t.Fatalf("shadow never caught up:\n%s", s)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	waitCaughtUp()

	// After the sync: these reach the shadow through the forwarded stream.
	c.do(t, "INCR", prefix+"counter")
	c.do(t, "LPUSH", prefix+"list", "z")
	c.do(t, "HSET", prefix+"h", "f", "v")
	c.do(t, "MULTI")
	c.do(t, "SADD", prefix+"set", "x")
	c.do(t, "ZINCRBY", prefix+"z", "10", "a")
	c.do(t, "EXEC")
	c.do(t, "DEL", prefix+"str")
	waitCaughtUp()

	for _, k := range []string{"str", "list", "z", "counter", "h", "set"} {
		pv, err := primary.Do("DUMP", prefix+k)
		if err != nil {
			t.Fatal(err)
		}
		sv, err := shadow.Do("DUMP", prefix+k)
		if err != nil {
			t.Fatal(err)
		}
		if pv.Null != sv.Null || !sameValue(t, pv.Str, sv.Str) {
			t.Errorf("%s differs: primary %q, shadow %q", k, pv.Str, sv.Str)
		}
	}
	primary.Do("DEL", prefix+"list", prefix+"z", prefix+"counter", prefix+"h", prefix+"set")

	cancel()
	<-runErr
}

func replOffset(t *testing.T, c *repl.Client) int64 {
	t.Helper()
	v, err := c.Do("INFO", "replication")
	if err != nil {
		t.Fatal(err)
	}
	return fieldInt(string(v.Str), "master_repl_offset")
}

// fieldInt reads "name:value" from an INFO reply; -1 if missing.
func fieldInt(info, name string) int64 {
	_, after, ok := strings.Cut(info, name+":")
	if !ok {
		return -1
	}
	line, _, _ := strings.Cut(after, "\r\n")
	n, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
	if err != nil {
		return -1
	}
	return n
}

// TestTimesRightAfterSync checks that writes made just after a full sync
// get their own receive times. The primary starts the stream only on an ACK
// that arrives after it has noticed the transfer ended; if that ACK comes
// late, early writes are held back and arrive together.
func TestTimesRightAfterSync(t *testing.T) {
	addr := os.Getenv("CHRONOKEY_TEST_PRIMARY")
	if addr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY not set")
	}
	needKeySpecs(t, addr)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	prefix := "chronokey-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	c := dial(t, addr)

	synced := make(chan struct{}, 1)
	changes := make(chan parse.Change, 100)
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey",
				Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			OnSync:   func(repl.SyncResult) { synced <- struct{}{} },
			OnChange: func(ch parse.Change) error { changes <- ch; return nil },
		})
	}()
	select {
	case <-synced:
	case err := <-done:
		t.Fatalf("Run stopped: %v", err)
	}
	var sent []time.Time
	for i := range 4 {
		sent = append(sent, time.Now())
		c.do(t, "SET", prefix+strconv.Itoa(i), "1")
		time.Sleep(150 * time.Millisecond)
	}
	var got []time.Time
	for len(got) < 4 {
		select {
		case ch := <-changes:
			if len(ch.Keys) == 1 && strings.HasPrefix(ch.Keys[0], prefix) {
				got = append(got, ch.Time)
			}
		case <-ctx.Done():
			t.Fatal("timed out")
		}
	}
	for i := range got {
		if lag := got[i].Sub(sent[i]); lag > 100*time.Millisecond {
			t.Errorf("write %d received %v after it was made", i, lag.Round(time.Millisecond))
		}
	}
	c.do(t, "DEL", prefix+"0", prefix+"1", prefix+"2", prefix+"3")
}

// sameValue reports whether two DUMP payloads hold the same value. An
// older primary writes other encodings and an older RDB version than the
// shadow, so unequal payloads are compared again after a round trip
// through the scratch (Valkey 8.1), which encodes both the same way.
func sameValue(t *testing.T, a, b []byte) bool {
	t.Helper()
	if bytes.Equal(a, b) {
		return true
	}
	addr := os.Getenv("CHRONOKEY_TEST_SCRATCH")
	if a == nil || b == nil || addr == "" {
		return false
	}
	c, err := repl.DialClient(context.Background(), addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	k := fmt.Sprintf("chronokey-capture-test:%d:same", time.Now().UnixNano())
	norm := func(p []byte) []byte {
		if v, err := c.Do("RESTORE", k, "0", string(p), "REPLACE"); err != nil || v.Kind == repl.Error {
			t.Fatalf("RESTORE on the scratch: %v %s", err, v.Str)
		}
		v, err := c.Do("DUMP", k)
		if err != nil {
			t.Fatal(err)
		}
		c.Do("DEL", k)
		return v.Str
	}
	return bytes.Equal(norm(a), norm(b))
}

// needKeySpecs skips tests that run without a shadow when the primary is
// older than Redis 7.0: it has no key specs, and without a shadow there
// is nowhere else to get them.
func needKeySpecs(t *testing.T, addr string) {
	t.Helper()
	c, err := repl.DialClient(context.Background(), addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if v, err := c.Do("COMMAND", "INFO"); err == nil && v.Kind == repl.Array && len(v.Elems) == 0 {
		t.Skip("the primary has no key specs (Redis before 7.0); this test runs without a shadow")
	}
}
