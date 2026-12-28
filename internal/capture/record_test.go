package capture

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// TestRecordCheckpoints records through the real primary and shadow and
// checks the store: ops for every change, and checkpoints exactly where the
// rules put them, holding exactly the value at that offset.
func TestRecordCheckpoints(t *testing.T) {
	addr, shadowAddr := os.Getenv("CHRONOKEY_TEST_PRIMARY"), os.Getenv("CHRONOKEY_TEST_SHADOW")
	if addr == "" || shadowAddr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY or CHRONOKEY_TEST_SHADOW not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	primary, err := repl.DialClient(ctx, addr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer primary.Close()
	do := func(args ...string) repl.Value {
		t.Helper()
		v, err := primary.Do(args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return v
	}
	// dumpOf returns the DUMP payload of a string value, for comparing with
	// checkpoints (with sameValue: an older primary encodes differently).
	p := "chronokey-record-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	dumpOf := func(val string) string {
		do("SET", p+"tmp", val)
		return string(do("DUMP", p+"tmp").Str)
	}

	do("SET", p+"existing", "old")
	oldDump := string(do("DUMP", p+"existing").Str)

	runErr := make(chan error, 1)
	go func() {
		runErr <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey",
				Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow:          &ShadowConfig{Addr: shadowAddr},
			Store:           st,
			CheckpointEvery: 5,
		})
	}()
	// waitKey waits until the store has at least n changes of key.
	waitKey := func(key string, n int) []store.IndexEntry {
		t.Helper()
		for {
			h, err := st.History(0, key, 0, 1<<62, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(h) >= n {
				return h
			}
			select {
			case err := <-runErr:
				t.Fatalf("Run stopped: %v", err)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %d changes of %s (have %d)", n, key, len(h))
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	// Wait until recording is live: writes right after PSYNC may be in the
	// snapshot instead of the stream.
	for i := 0; ; i++ {
		do("SET", p+"ready", strconv.Itoa(i))
		if h, _ := st.History(0, p+"ready", 0, 1<<62, 0); len(h) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
		if ctx.Err() != nil {
			t.Fatal("recording never started")
		}
	}

	do("APPEND", p+"existing", "!")
	for range 12 {
		do("INCR", p+"counter")
	}
	do("SADD", p+"s1", "a", "b")
	do("SADD", p+"s2", "b", "c")
	do("SINTERSTORE", p+"dst", p+"s1", p+"s2")
	do("MULTI")
	do("SET", p+"t1", "x")
	do("SET", p+"t2", "y")
	do("EXEC")
	do("SET", p+"done", "1")
	waitKey(p+"done", 1)

	cp := func(key string, off int64) store.Checkpoint {
		t.Helper()
		c, err := st.CheckpointAtOrBefore(0, key, off)
		if err != nil {
			t.Fatalf("checkpoint of %s at %d: %v", key, off, err)
		}
		return c
	}

	// The existing key: checkpoint just before its first change, holding
	// the value from before Chronokey ever saw it change.
	h := waitKey(p+"existing", 1)
	c := cp(p+"existing", h[0].Offset-1)
	if !c.Exists || !sameValue(t, c.Dump, []byte(oldDump)) {
		t.Errorf("existing: checkpoint before first change = %+v, want the old value", c)
	}

	// The counter: absent before the first INCR. Periodic checkpoints may
	// wait until the end of a batch (decision 0015), so check what matters:
	// each holds exactly the value at its position, the first comes at or
	// after change 5, and they are at least 5 changes apart.
	h = waitKey(p+"counter", 12)
	if c := cp(p+"counter", h[0].Offset-1); c.Exists {
		t.Errorf("counter before first INCR: exists")
	}
	var at []int // change indexes with a checkpoint right after them
	for i, e := range h {
		c := cp(p+"counter", e.Offset)
		if c.Offset != e.Offset {
			continue
		}
		if !sameValue(t, c.Dump, []byte(dumpOf(strconv.Itoa(i+1)))) {
			t.Errorf("counter checkpoint after change %d holds the wrong value", i+1)
		}
		at = append(at, i)
	}
	if len(at) == 0 || at[0] < 4 {
		t.Errorf("counter checkpoints after changes %v, want the first at 5 or later", plus1(at))
	}
	for j := 1; j < len(at); j++ {
		if at[j]-at[j-1] < 5 {
			t.Errorf("counter checkpoints after changes %v: closer than 5 apart", plus1(at))
		}
	}

	// SINTERSTORE reads other keys, so dst gets a checkpoint right after it.
	h = waitKey(p+"dst", 1)
	if h[0].Replayable {
		t.Errorf("SINTERSTORE marked replayable")
	}
	if c := cp(p+"dst", h[0].Offset); c.Offset != h[0].Offset || !c.Exists {
		t.Errorf("dst: checkpoint %+v, want one at %d", c, h[0].Offset)
	}

	// The transaction: both changes share a transaction ID and unit end.
	h1, h2 := waitKey(p+"t1", 1), waitKey(p+"t2", 1)
	op1, err := st.Op(h1[0].Offset)
	if err != nil {
		t.Fatal(err)
	}
	op2, err := st.Op(h2[0].Offset)
	if err != nil {
		t.Fatal(err)
	}
	if op1.TxnID == 0 || op1.TxnID != op2.TxnID || op1.UnitEnd != op2.UnitEnd || op1.UnitEnd <= op2.Offset {
		t.Errorf("transaction ops: %+v / %+v", op1, op2)
	}
	if string(op1.Args[0]) != "SET" || string(op1.Args[2]) != "x" {
		t.Errorf("op args: %q", op1.Args)
	}

	keys := []string{"DEL"}
	for _, k := range []string{"ready", "existing", "counter", "s1", "s2", "dst", "t1", "t2", "done", "tmp"} {
		keys = append(keys, p+k)
	}
	do(keys...)
	cancel()
	<-runErr
}

func plus1(xs []int) []int {
	out := make([]int, len(xs))
	for i, x := range xs {
		out[i] = x + 1
	}
	return out
}
