package restore

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/capture"
	"github.com/BilalSubhani/chronokey/internal/reconstruct"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

func TestDecide(t *testing.T) {
	val := func(data any, exp int64) *reconstruct.Value {
		return &reconstruct.Value{Exists: true, Type: "string", Data: data, ExpireAt: exp}
	}
	absent := &reconstruct.Value{ExpireAt: -1}
	const now = 1_000_000
	for _, tt := range []struct {
		name            string
		target, current *reconstruct.Value
		want            Action
	}{
		{"absent then and now", absent, nil, None},
		{"absent then, exists now", absent, val("x", -1), Delete},
		{"same value", val("x", -1), val("x", -1), None},
		{"different value", val("x", -1), val("y", -1), Restore},
		{"different expiry", val("x", now+5), val("x", -1), Restore},
		{"gone now", val("x", -1), nil, Restore},
		{"expired since, gone now", val("x", now-1), nil, None},
		{"expired since, exists now", val("x", now-1), val("y", -1), Delete},
		{"module type (no readable form)", val(nil, -1), val(nil, -1), Restore},
	} {
		it := Item{Target: tt.target, Current: tt.current}
		decide(&it, now)
		if it.Action != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, it.Action, tt.want)
		}
	}
}

func TestPayloadVersion(t *testing.T) {
	// DUMP of the string "hello" from Valkey 8.1: RDB version 11.
	dump := []byte("\x00\x05hello\x0b\x00\x01\x02\x03\x04\x05\x06\x07\x08")
	if v := payloadVersion(dump); v != 11 {
		t.Errorf("version %d, want 11", v)
	}
	if v := payloadVersion([]byte("short")); v != -1 {
		t.Errorf("short payload: %d", v)
	}
}

func TestPlansExpireAndAreUsedOnce(t *testing.T) {
	now := time.Unix(1000, 0)
	r := &Restorer{plans: map[string]*Plan{}, now: func() time.Time { return now }}
	r.keep(&Plan{ID: "a", Expires: now.Add(PlanTTL)})
	r.keep(&Plan{ID: "b", Expires: now.Add(PlanTTL)})
	if r.take("a") == nil || r.take("a") != nil {
		t.Error("a plan must be usable exactly once")
	}
	now = now.Add(PlanTTL + time.Second)
	if r.take("b") != nil {
		t.Error("an expired plan was returned")
	}
	for i := range maxPlans + 5 {
		r.keep(&Plan{ID: strconv.Itoa(i), Expires: now.Add(PlanTTL + time.Duration(i))})
	}
	if len(r.plans) != maxPlans || r.plans["0"] != nil {
		t.Errorf("%d plans kept, oldest still there: %v", len(r.plans), r.plans["0"] != nil)
	}
}

// TestRestore records changes to a few keys, then restores them to an
// earlier moment on the real primary.
func TestRestore(t *testing.T) {
	addr := os.Getenv("CHRONOKEY_TEST_PRIMARY")
	shadowAddr := os.Getenv("CHRONOKEY_TEST_SHADOW")
	scratchAddr := os.Getenv("CHRONOKEY_TEST_SCRATCH")
	if addr == "" || shadowAddr == "" || scratchAddr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY, CHRONOKEY_TEST_SHADOW or CHRONOKEY_TEST_SCRATCH not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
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

	p := "chronokey-restore-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	k := func(s string) string { return p + "r:" + s }
	// Existed before recording started, and never changes until after the
	// moment: restore must still know its old value.
	do("SET", k("old"), "from-before")

	runErr := make(chan error, 1)
	go func() {
		runErr <- capture.Run(ctx, capture.Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey", Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow: &capture.ShadowConfig{Addr: shadowAddr},
			Store:  st,
		})
	}()
	waitFor := func(key string, n int) store.IndexEntry {
		t.Helper()
		for {
			if h, _ := st.History(0, key, 0, 1<<62, 0); len(h) >= n {
				return h[n-1]
			}
			select {
			case err := <-runErr:
				t.Fatalf("Run stopped: %v", err)
			case <-ctx.Done():
				t.Fatal("timed out waiting for recording")
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	// Write until recording has started.
	for i := 0; ; i++ {
		do("SET", p+"ready", strconv.Itoa(i))
		if h, _ := st.History(0, p+"ready", 0, 1<<62, 1); len(h) > 0 {
			break
		}
		select {
		case err := <-runErr:
			t.Fatalf("Run stopped: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}

	// The moment to go back to.
	do("SET", k("str"), "v1")
	do("HSET", k("hash"), "a", "1", "b", "2")
	do("SET", k("gone"), "still here")
	do("SET", k("ttl"), "t", "PXAT", strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10))
	do("SET", k("same"), "unchanged")
	moment := waitFor(k("same"), 1).UnitEnd

	// What happened after it.
	do("SET", k("str"), "v2")
	do("HSET", k("hash"), "a", "changed", "c", "3")
	do("DEL", k("gone"))
	do("PERSIST", k("ttl"))
	do("SET", k("new"), "created later")
	do("SET", k("old"), "overwritten")
	waitFor(k("old"), 1)

	rb := reconstruct.New(st, scratchAddr, "", "")
	defer rb.Close()
	r := New(Config{Addr: addr}, st, rb, slog.New(slog.DiscardHandler))

	plan, err := r.Preview(ctx, Request{Match: p + "r:*", Position: moment})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Action{}
	for _, it := range plan.Items {
		got[it.Key[len(p)+2:]] = it.Action
	}
	want := map[string]Action{"str": Restore, "hash": Restore, "gone": Restore, "ttl": Restore,
		"same": None, "new": Delete, "old": Restore}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("plan:\n got  %v\n want %v", got, want)
	}

	// A write after the preview: nothing may be written.
	do("SET", k("str"), "v3")
	if _, err := r.Execute(ctx, plan.ID); !errors.Is(err, ErrChanged) {
		t.Fatalf("after a concurrent write: err = %v, want ErrChanged", err)
	}
	if s := string(do("GET", k("new")).Str); s != "created later" {
		t.Fatalf("a failed restore changed another key: new = %q", s)
	}
	if _, err := r.Execute(ctx, plan.ID); !errors.Is(err, ErrNoPlan) {
		t.Fatalf("reusing a plan: err = %v, want ErrNoPlan", err)
	}

	plan, err = r.Preview(ctx, Request{Match: p + "r:*", Position: moment})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Execute(ctx, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Restored) != 5 || len(res.Deleted) != 1 || len(res.Failed) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if s := string(do("GET", k("str")).Str); s != "v1" {
		t.Errorf("str = %q", s)
	}
	if h := strs(do("HGETALL", k("hash"))); !reflect.DeepEqual(h, []string{"a", "1", "b", "2"}) {
		t.Errorf("hash = %v", h)
	}
	if s := string(do("GET", k("gone")).Str); s != "still here" {
		t.Errorf("gone = %q", s)
	}
	if ttl := do("PTTL", k("ttl")).Int; ttl <= 0 {
		t.Errorf("ttl lost its expiry: PTTL %d", ttl)
	}
	if n := do("EXISTS", k("new")).Int; n != 0 {
		t.Error("new still exists")
	}
	if s := string(do("GET", k("old")).Str); s != "from-before" {
		t.Errorf("old = %q", s)
	}

	// The restore is recorded like any write: now the plan is all "none".
	waitFor(k("str"), 4)
	plan, err = r.Preview(ctx, Request{Match: p + "r:*", Position: moment})
	if err != nil {
		t.Fatal(err)
	}
	if c := plan.Counts(); c[None] != len(plan.Items) {
		t.Errorf("after restoring, plan should do nothing: %v", c)
	}

	do("DEL", p+"ready", k("str"), k("hash"), k("gone"), k("ttl"), k("same"), k("old"))
	cancel()
	<-runErr
}

func strs(v repl.Value) []string {
	out := make([]string, len(v.Elems))
	for i, e := range v.Elems {
		out[i] = string(e.Str)
	}
	return out
}
