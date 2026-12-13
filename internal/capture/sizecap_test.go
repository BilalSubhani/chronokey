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
