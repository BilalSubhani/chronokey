package capture

import (
	"bufio"
	"context"
	"net"
	"os"
	"strconv"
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
		for ch.Cmd == "" || (len(ch.Keys) == 1 && ch.Keys[0] == prefix+"marker") {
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
