package capture

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/parse"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

func TestKeyFilter(t *testing.T) {
	if KeyFilter(nil, nil) != nil {
		t.Error("no patterns should mean no filter")
	}
	f := KeyFilter([]string{"session:*", "user:?:cart"}, []string{"session:tmp:*"})
	for key, want := range map[string]bool{
		"session:1": true, "session:tmp:1": false, "user:4:cart": true, "user:42:cart": false, "ratelimit:1": false,
	} {
		if f(key) != want {
			t.Errorf("%s: %v, want %v", key, !want, want)
		}
	}
	skipOnly := KeyFilter(nil, []string{"ratelimit:*"})
	if !skipOnly("session:1") || skipOnly("ratelimit:1") {
		t.Error("skip only: every key but ratelimit:*")
	}
}

func TestFilterChanges(t *testing.T) {
	r := &recorder{keep: KeyFilter([]string{"a:*"}, nil)}
	got := r.filter([]parse.Change{
		{Cmd: "SET", Keys: []string{"b:1"}},                     // dropped
		{Cmd: "MSET", Keys: []string{"a:1", "b:1"}},             // keeps a:1
		{Cmd: "FLUSHDB", Scope: parse.ScopeDB},                  // a barrier: kept
		{Cmd: "SWAPDB", Scope: parse.ScopeAll},                  // a barrier: kept
		{Cmd: "WHATEVER", Keys: []string{"b:2"}, Unknown: true}, // unknown: kept as a barrier
	})
	var cmds []string
	for _, c := range got {
		cmds = append(cmds, c.Cmd+":"+strconv.Itoa(len(c.Keys)))
	}
	want := "MSET:1 FLUSHDB:0 SWAPDB:0 WHATEVER:0"
	if s := strings.Join(cmds, " "); s != want {
		t.Errorf("got %s, want %s", s, want)
	}
}

// TestRecordOnlyFilteredKeys records through the real primary with a filter
// and checks that only matching keys have history, and that their values
// still rebuild from checkpoints (the shadow got every write).
func TestRecordOnlyFilteredKeys(t *testing.T) {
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

	p := "chronokey-filter-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	runErr := make(chan error, 1)
	go func() {
		runErr <- Run(ctx, Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey", Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow: &ShadowConfig{Addr: shadowAddr},
			Store:  st,
			Record: KeyFilter([]string{p + "keep:*"}, []string{p + "keep:skip:*"}),
		})
	}()
	history := func(key string) []store.IndexEntry {
		h, err := st.History(0, key, 0, 1<<62, 0)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	for i := 0; len(history(p+"keep:ready")) == 0; i++ {
		do("SET", p+"keep:ready", strconv.Itoa(i))
		select {
		case err := <-runErr:
			t.Fatalf("Run stopped: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}

	do("SET", p+"other", "x")
	do("SET", p+"keep:skip:1", "x")
	do("SADD", p+"other:set", "m")
	// A command naming a recorded and an unrecorded key: only the
	// recorded one gets history, from a checkpoint (it read the other).
	do("SUNIONSTORE", p+"keep:union", p+"other:set")
	do("SET", p+"keep:a", "1")
	do("APPEND", p+"keep:a", "2")
	do("SET", p+"keep:done", "1")
	for len(history(p+"keep:done")) == 0 {
		select {
		case err := <-runErr:
			t.Fatalf("Run stopped: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}

	for key, want := range map[string]int{
		p + "other": 0, p + "keep:skip:1": 0, p + "other:set": 0, p + "keep:union": 1, p + "keep:a": 2,
	} {
		if n := len(history(key)); n != want {
			t.Errorf("%s: %d changes recorded, want %d", key, n, want)
		}
	}
	if cp, err := st.CheckpointAtOrBefore(0, p+"keep:union", 1<<62); err != nil || !cp.Exists {
		t.Errorf("keep:union has no checkpoint after SUNIONSTORE: %+v %v", cp, err)
	}

	do("DEL", p+"other", p+"keep:skip:1", p+"other:set", p+"keep:union", p+"keep:a", p+"keep:done", p+"keep:ready")
	cancel()
	<-runErr
}
