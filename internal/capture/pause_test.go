package capture

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// TestPauseRecording pauses storing mid-stream: changes during the pause
// aren't stored, a barrier marks the gap, and after resuming the key gets
// a fresh checkpoint holding its exact value.
func TestPauseRecording(t *testing.T) {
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

	var paused atomic.Bool
	p := "chronokey-pause-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	runErr := make(chan error, 1)
	go func() {
		runErr <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey", Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow: &ShadowConfig{Addr: shadowAddr},
			Store:  st,
			Paused: paused.Load,
		})
	}()
	history := func(key string) []store.IndexEntry {
		h, err := st.History(0, key, 0, 1<<62, 0)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	waitFor := func(cond func() bool) {
		t.Helper()
		for !cond() {
			select {
			case err := <-runErr:
				t.Fatalf("Run stopped: %v", err)
			case <-ctx.Done():
				t.Fatal("timed out")
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	for i := 0; len(history(p+"ready")) == 0; i++ {
		do("SET", p+"ready", strconv.Itoa(i))
		time.Sleep(100 * time.Millisecond)
	}

	do("SET", p+"k", "1")
	do("SET", p+"mark", "before")
	waitFor(func() bool { return len(history(p+"mark")) == 1 })

	paused.Store(true)
	do("APPEND", p+"k", "2")
	do("SET", p+"during", "x")
	// Nothing to wait for while paused: give the stream time to pass.
	time.Sleep(500 * time.Millisecond)
	paused.Store(false)

	do("APPEND", p+"k", "3")
	waitFor(func() bool { return len(history(p+"k")) == 2 })

	if n := len(history(p + "during")); n != 0 {
		t.Errorf("a change made while paused was stored")
	}
	h := history(p + "k")
	brs, _ := st.Barriers(h[0].UnitEnd, h[1].Offset)
	if len(brs) != 1 || !strings.Contains(brs[0].Reason, "paused") {
		t.Fatalf("barriers in the gap: %+v", brs)
	}
	// After the gap the key gets a checkpoint before its next change,
	// holding exactly "12" (the change made while paused included).
	cp, err := st.CheckpointAtOrBefore(0, p+"k", h[1].Offset)
	if err != nil || cp.Offset < brs[0].Offset {
		t.Fatalf("no fresh checkpoint after the pause: %+v %v", cp, err)
	}
	do("SET", p+"tmp", "12")
	if string(cp.Dump) != string(do("DUMP", p+"tmp").Str) {
		t.Errorf("checkpoint after the pause doesn't hold 12")
	}

	do("DEL", p+"ready", p+"k", p+"mark", p+"during", p+"tmp")
	cancel()
	<-runErr
}
