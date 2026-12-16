package capture

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// TestRecordSizeCap records a value above the cap: the command is kept
// without its arguments, the checkpoint keeps only size and hash, and the
// key's next change (small again) gets a full checkpoint.
func TestRecordSizeCap(t *testing.T) {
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
	do := func(args ...string) {
		t.Helper()
		if _, err := primary.Do(args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}

	p := "chronokey-sizecap-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	runErr := make(chan error, 1)
	go func() {
		runErr <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey", Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow:   &ShadowConfig{Addr: shadowAddr},
			Store:    st,
			MaxValue: 200,
		})
	}()
	wait := func(key string, n int) []store.IndexEntry {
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
				t.Fatal("timed out")
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	for i := 0; ; i++ {
		do("SET", p+"ready", strconv.Itoa(i))
		if h, _ := st.History(0, p+"ready", 0, 1<<62, 0); len(h) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	do("SET", p+"k", "small")
	// Random bytes: DUMP compresses strings, so repeated text would stay
	// under the cap.
	noise := make([]byte, 1000)
	rand.Read(noise)
	do("SET", p+"k", base64.StdEncoding.EncodeToString(noise))
	do("SET", p+"k", "small again")
	h := wait(p+"k", 3)

	op, err := st.Op(h[1].Offset)
	if err != nil || len(op.Args) != 1 || string(op.Args[0]) != "SET" || op.Replayable {
		t.Errorf("large SET: args %q, replayable %v, %v", op.Args, op.Replayable, err)
	}
	if op, _ := st.Op(h[0].Offset); len(op.Args) != 3 {
		t.Errorf("small SET lost its arguments: %q", op.Args)
	}
	big, err := st.CheckpointAtOrBefore(0, p+"k", h[1].UnitEnd)
	if err != nil || big.Offset != h[1].UnitEnd || !big.TooLarge() || big.Size < 1000 || len(big.Hash) != 32 {
		t.Errorf("checkpoint after the large SET: %+v, %v", big, err)
	}
	// The next change is small: a full checkpoint follows it.
	for {
		cp, err := st.CheckpointAtOrBefore(0, p+"k", 1<<62)
		if err == nil && cp.Offset >= h[2].UnitEnd {
			if cp.TooLarge() || len(cp.Dump) == 0 {
				t.Errorf("checkpoint after the small SET: %+v", cp)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("no checkpoint after the small SET")
		case <-time.After(50 * time.Millisecond):
		}
	}

	do("DEL", p+"k", p+"ready")
	cancel()
	<-runErr
}

// TestBigKeyCheckpoints changes a hash of about 400 KB a thousand times:
// at one checkpoint per 100 changes that would be 10 copies of it, but a
// key that big gets one per 700 changes.
func TestBigKeyCheckpoints(t *testing.T) {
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
	p := "chronokey-bigkey-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	defer primary.Do("DEL", p+"h", p+"ready")

	runErr, done := make(chan error, 1), make(chan struct{})
	defer func() { cancel(); <-done }() // stop recording before the store closes
	go func() {
		defer close(done)
		runErr <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey", Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow: &ShadowConfig{Addr: shadowAddr},
			Store:  st,
		})
	}()
	for i := 0; ; i++ {
		if _, err := primary.Do("SET", p+"ready", strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
		if h, _ := st.History(0, p+"ready", 0, 1<<62, 0); len(h) > 0 {
			break
		}
		select {
		case err := <-runErr:
			t.Fatalf("Run stopped: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}

	// 300 fields of random text (DUMP compresses repeats): about 400 KB.
	var cmds [][]string
	noise := make([]byte, 1000)
	for i := range 300 {
		rand.Read(noise)
		cmds = append(cmds, []string{"HSET", p + "h", "f" + strconv.Itoa(i), base64.StdEncoding.EncodeToString(noise)})
	}
	for range 1000 {
		cmds = append(cmds, []string{"HINCRBY", p + "h", "n", "1"})
	}
	if _, err := primary.Pipeline(cmds); err != nil {
		t.Fatal(err)
	}
	for {
		h, err := st.History(0, p+"h", 0, 1<<62, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(h) >= 1300 {
			break
		}
		select {
		case err := <-runErr:
			t.Fatalf("Run stopped: %v", err)
		case <-ctx.Done():
			t.Fatalf("timed out with %d changes recorded", len(h))
		case <-time.After(50 * time.Millisecond):
		}
	}
	n, off := 0, int64(-1)
	for {
		cp, err := st.CheckpointAfter(0, p+"h", off)
		if err != nil {
			break
		}
		n, off = n+1, cp.Offset
	}
	// One before the first change, then one per 100 changes while the hash
	// is small (about 50 fields, 3 checkpoints), then one per 700.
	if n < 2 || n > 6 {
		t.Errorf("%d checkpoints for 1300 changes of a growing 400 KB hash, want 2-6", n)
	}
	t.Logf("%d checkpoints", n)
}
