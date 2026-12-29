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
		decide(&it, now, 0)
		if it.Action != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, it.Action, tt.want)
		}
	}
}

func TestPrimaryFor(t *testing.T) {
	for _, tt := range []struct {
		server, version string
		rdb             int
		pttl            bool
	}{
		{"redis", "6.0.20", 9, true},
		{"redis", "6.2.14", 9, true},
		{"redis", "7.0.15", 10, false},
		{"redis", "7.2.5", 11, false},
		{"redis", "7.4.1", -1, false},
		{"redis", "8.0.2", -1, false},
		{"valkey", "7.2.8", 11, false},
		{"valkey", "8.1.1", 11, false},
		{"valkey", "9.0.0", -1, false},
		{"", "garbage", -1, false},
	} {
		p := primaryFor(tt.server, tt.version)
		if p.rdb != tt.rdb || p.noExpireTime != tt.pttl {
			t.Errorf("%s %s: rdb %d, PTTL %v; want %d, %v", tt.server, tt.version, p.rdb, p.noExpireTime, tt.rdb, tt.pttl)
		}
	}
}

// On Redis 6.x the current expiry comes from PTTL, a few ms off the
// target even right after restoring it: within the slack it's the same.
func TestDecideExpirySlack(t *testing.T) {
	v := func(exp int64) *reconstruct.Value {
		return &reconstruct.Value{Exists: true, Type: "string", Data: "x", ExpireAt: exp}
	}
	it := Item{Target: v(50_000), Current: v(50_004)}
	decide(&it, 1000, 1000)
	if it.Action != None {
		t.Errorf("4 ms apart with 1 s of slack: %s, want none", it.Action)
	}
	decide(&it, 1000, 0)
	if it.Action != Restore {
		t.Errorf("4 ms apart with no slack: %s, want restore", it.Action)
	}
	it = Item{Target: v(50_000), Current: v(-1)}
	decide(&it, 1000, 1000)
	if it.Action != Restore {
		t.Errorf("expiry removed: %s, want restore", it.Action)
	}
}

func TestFingerprintSlack(t *testing.T) {
	a := current{dump: []byte("v"), expireAt: 10_000}.fingerprint()
	moved := current{dump: []byte("v"), expireAt: 10_400}.fingerprint()
	if a.same(moved, 0) {
		t.Error("an expiry 400 ms later counted as the same with no slack")
	}
	if !a.same(moved, 1000) {
		t.Error("an expiry 400 ms later counted as changed with 1 s of slack")
	}
	persisted := current{dump: []byte("v"), expireAt: -1}.fingerprint()
	if a.same(persisted, 1000) {
		t.Error("removing the expiry wasn't noticed")
	}
	if a.same(current{dump: []byte("w"), expireAt: 10_000}.fingerprint(), 1000) {
		t.Error("a new value wasn't noticed")
	}
	if !(current{}).fingerprint().same(current{}.fingerprint(), 0) {
		t.Error("two missing keys differ")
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
	// PSETEX: every version has it, and before 7.0 it replicates with a
	// relative expiry, which a rebuild must turn into the time it meant.
	do("PSETEX", k("ttl"), strconv.FormatInt(time.Hour.Milliseconds(), 10), "t")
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
