package reconstruct

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/capture"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// truth is a key's real state on the primary right after one change.
type truth struct {
	exists   bool
	typ      string
	data     any
	expireAt int64
}

// TestRebuildEveryChange is the week 2 acceptance test: keys of every type
// are changed about 100 times each by a random mix of commands; after each
// change the primary's real value is saved. Every one of those moments is
// then rebuilt from the store and must match exactly.
func TestRebuildEveryChange(t *testing.T) {
	addr := os.Getenv("CHRONOKEY_TEST_PRIMARY")
	shadowAddr := os.Getenv("CHRONOKEY_TEST_SHADOW")
	scratchAddr := os.Getenv("CHRONOKEY_TEST_SCRATCH")
	if addr == "" || shadowAddr == "" || scratchAddr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY, CHRONOKEY_TEST_SHADOW or CHRONOKEY_TEST_SCRATCH not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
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

	p := "chronokey-rebuild-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	// A key that exists before recording starts: its first checkpoint must
	// capture the old value.
	do("RPUSH", p+"list", "before-1", "before-2")

	runErr := make(chan error, 1)
	go func() {
		runErr <- capture.Run(ctx, capture.Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey",
				Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow:          &capture.ShadowConfig{Addr: shadowAddr},
			Store:           st,
			CheckpointEvery: 7, // small, so rebuilds mix checkpoints and replay
		})
	}()
	for i := 0; ; i++ {
		do("SET", p+"ready", strconv.Itoa(i))
		if h, _ := st.History(0, p+"ready", 0, 1<<62, 0); len(h) > 0 {
			break
		}
		select {
		case err := <-runErr:
			t.Fatalf("Run stopped: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}

	rng := rand.New(rand.NewPCG(1, 2))
	keys := []string{"str", "counter", "list", "hash", "set", "zset", "stream"}
	truths := map[string][]truth{}
	n := 0
	uniq := func() string { n++; return strconv.Itoa(n) }

	// expireAt is the key's expiry. Before Redis 7.0 there is no
	// PEXPIRETIME: PTTL gives the time left, so the result is only within
	// a few milliseconds (see sameTruth).
	expireAt := func(key string) int64 {
		if v, err := primary.Do("PEXPIRETIME", key); err == nil && v.Kind != repl.Error {
			return v.Int
		}
		ms := do("PTTL", key).Int
		if ms < 0 {
			return -1
		}
		return time.Now().UnixMilli() + ms
	}
	read := func(db int, key string) truth {
		t.Helper()
		do("SELECT", strconv.Itoa(db))
		defer do("SELECT", "0")
		typ := string(do("TYPE", key).Str)
		if typ == "none" {
			return truth{expireAt: -1}
		}
		data, err := render(primary, key, typ)
		if err != nil {
			t.Fatal(err)
		}
		return truth{exists: true, typ: typ, data: data, expireAt: expireAt(key)}
	}

	// change returns a command that always changes the key (so the primary
	// always replicates it). Some read another key, so they aren't
	// replayable and force a checkpoint.
	change := func(k string) []string {
		key := p + k
		// Expiry changes only on existing keys (on a missing key they do
		// nothing and aren't replicated).
		if do("EXISTS", key).Int == 1 {
			switch rng.IntN(12) {
			case 0:
				return []string{"PEXPIRE", key, strconv.Itoa(3600000 + rng.IntN(1000))}
			case 1:
				if do("PTTL", key).Int > 0 {
					return []string{"PERSIST", key}
				}
			}
		}
		switch k {
		case "str":
			switch rng.IntN(3) {
			case 0:
				return []string{"SET", key, "v" + uniq()}
			case 1:
				return []string{"APPEND", key, "+" + uniq()}
			default:
				return []string{"SETRANGE", key, "1", "r" + uniq()}
			}
		case "counter":
			switch rng.IntN(3) {
			case 0:
				return []string{"INCRBY", key, strconv.Itoa(1 + rng.IntN(100))}
			case 1:
				return []string{"DECRBY", key, strconv.Itoa(1 + rng.IntN(100))}
			default:
				// Replicated as SET. A whole increment keeps the value an
				// integer, so INCRBY keeps working.
				return []string{"INCRBYFLOAT", key, strconv.Itoa(1 + rng.IntN(5))}
			}
		case "list":
			switch rng.IntN(4) {
			case 0:
				return []string{"LPUSH", key, "l" + uniq()}
			case 1:
				return []string{"RPUSH", key, "r" + uniq()}
			case 2:
				if do("LLEN", key).Int > 2 {
					return []string{"LPOP", key}
				}
				return []string{"RPUSH", key, "r" + uniq()}
			default:
				return []string{"LSET", key, "0", "s" + uniq()}
			}
		case "hash":
			switch rng.IntN(3) {
			case 0:
				return []string{"HSET", key, "f" + strconv.Itoa(rng.IntN(8)), "v" + uniq()}
			case 1:
				return []string{"HINCRBY", key, "n", strconv.Itoa(1 + rng.IntN(9))}
			default:
				return []string{"HSET", key, "g" + uniq(), "x"}
			}
		case "set":
			switch rng.IntN(4) {
			case 0, 1:
				return []string{"SADD", key, "m" + uniq()}
			case 2:
				if m := strs(do("SMEMBERS", key)); len(m) > 1 {
					return []string{"SREM", key, m[rng.IntN(len(m))]}
				}
				return []string{"SADD", key, "m" + uniq()}
			default:
				// Reads another key: not replayable.
				do("SADD", p+"other", "o"+uniq())
				return []string{"SUNIONSTORE", key, key, p + "other"}
			}
		case "zset":
			switch rng.IntN(3) {
			case 0:
				return []string{"ZADD", key, strconv.Itoa(rng.IntN(1000)), "z" + uniq()}
			case 1:
				if do("ZCARD", key).Int > 0 {
					m := strs(do("ZRANGE", key, "0", "0"))
					return []string{"ZINCRBY", key, "1.5", m[0]}
				}
				return []string{"ZADD", key, "1", "z" + uniq()}
			default:
				if do("ZCARD", key).Int > 2 {
					return []string{"ZPOPMIN", key}
				}
				return []string{"ZADD", key, "2", "z" + uniq()}
			}
		default: // stream
			if rng.IntN(5) == 0 && do("XLEN", key).Int > 3 {
				return []string{"XTRIM", key, "MAXLEN", "2"}
			}
			return []string{"XADD", key, "*", "f", "v" + uniq()}
		}
	}

	fewest := func() int {
		m := 1 << 30
		for _, k := range keys {
			m = min(m, len(truths[k]))
		}
		return m
	}
	for i := 0; fewest() < 100; i++ {
		a := keys[rng.IntN(len(keys))]
		if i%10 == 9 {
			// A transaction over two different keys: both change at the same
			// moment. (Two changes of one key could make the second a no-op.)
			b := keys[(slices.Index(keys, a)+1+rng.IntN(len(keys)-1))%len(keys)]
			ca, cb := change(a), change(b)
			do("MULTI")
			do(ca...)
			do(cb...)
			do("EXEC")
			truths[a] = append(truths[a], read(0, p+a))
			truths[b] = append(truths[b], read(0, p+b))
			continue
		}
		do(change(a)...)
		truths[a] = append(truths[a], read(0, p+a))
	}

	// FLUSHDB in another database: the key's value after the flush must
	// rebuild as absent, then as its new value.
	do("SELECT", "9")
	do("SET", p+"flushed", "a")
	do("APPEND", p+"flushed", "b")
	do("FLUSHDB")
	do("SET", p+"flushed", "c")
	do("SELECT", "0")
	// A key created after recording started: before it, it didn't exist.
	do("SET", p+"late", "x")
	do("SET", p+"done", "1")

	// Wait until everything is recorded.
	for {
		h, _ := st.History(0, p+"done", 0, 1<<62, 0)
		if len(h) > 0 {
			break
		}
		select {
		case err := <-runErr:
			t.Fatalf("Run stopped: %v", err)
		case <-ctx.Done():
			t.Fatal("timed out waiting for recording")
		case <-time.After(50 * time.Millisecond):
		}
	}

	rb := New(st, scratchAddr, "", "")
	defer rb.Close()
	total, checked := 0, 0
	for _, k := range keys {
		h, err := st.History(0, p+k, 0, 1<<62, 0)
		if err != nil {
			t.Fatal(err)
		}
		want := truths[k]
		if len(h) != len(want) {
			t.Fatalf("%s: %d changes recorded, %d made", k, len(h), len(want))
		}
		for i, e := range h {
			v, err := rb.At(ctx, 0, p+k, e.UnitEnd)
			if err != nil {
				t.Fatalf("%s change %d (%s at %d): %v", k, i+1, e.Cmd, e.Offset, err)
			}
			total += v.Replayed
			got := truth{exists: v.Exists, typ: v.Type, data: v.Data, expireAt: v.ExpireAt}
			if !sameTruth(got, want[i]) {
				t.Errorf("%s after change %d (%s):\n got  %s\n want %s", k, i+1, e.Cmd, show(got), show(want[i]))
			}
			checked++
		}
		t.Logf("%-8s %3d changes rebuilt", k, len(h))
	}
	t.Logf("%d moments rebuilt, %d commands replayed in total", checked, total)

	// The flushed key in db 9: a, ab, (flush: absent), c.
	h, _ := st.History(9, p+"flushed", 0, 1<<62, 0)
	if len(h) != 3 {
		t.Fatalf("flushed key: %d changes, want 3", len(h))
	}
	brs, _ := st.Barriers(h[1].Offset, h[2].Offset)
	if len(brs) != 1 || brs[0].Kind != store.FlushDB {
		t.Fatalf("flush barrier: %+v", brs)
	}
	for _, c := range []struct {
		pos    int64
		exists bool
		val    string
	}{{h[0].UnitEnd, true, "a"}, {h[1].UnitEnd, true, "ab"}, {brs[0].Offset, false, ""}, {h[2].UnitEnd, true, "c"}} {
		v, err := rb.At(ctx, 9, p+"flushed", c.pos)
		if err != nil {
			t.Fatal(err)
		}
		if v.Exists != c.exists || (c.exists && v.Data != c.val) {
			t.Errorf("flushed key at %d: exists %v %v, want %v %q", c.pos, v.Exists, v.Data, c.exists, c.val)
		}
	}

	// By time: the moment of a change maps to that change's unit.
	hs, _ := st.History(0, p+"str", 0, 1<<62, 0)
	if pos, err := rb.PositionAt(hs[3].Time); err != nil || pos < hs[3].UnitEnd {
		t.Errorf("PositionAt(time of change 4) = %d, %v; want >= %d", pos, err, hs[3].UnitEnd)
	}
	// Before a key's first change: the list existed before recording
	// started, the late key didn't exist yet.
	hl, _ := st.History(0, p+"list", 0, 1<<62, 1)
	if v, err := rb.At(ctx, 0, p+"list", hl[0].Offset-1); err != nil || !v.Exists ||
		!reflect.DeepEqual(v.Data, []string{"before-1", "before-2"}) {
		t.Errorf("list before its first change: %+v, %v", v, err)
	}
	hlate, _ := st.History(0, p+"late", 0, 1<<62, 1)
	if v, err := rb.At(ctx, 0, p+"late", hlate[0].Offset-1); err != nil || v.Exists {
		t.Errorf("late key before it was created: %+v, %v", v, err)
	}
	if v, err := rb.At(ctx, 0, p+"late", hl[0].Offset); err != nil || v.Exists {
		t.Errorf("late key long before it was created: %+v, %v", v, err)
	}
	// Before recording started there is no history.
	if _, err := rb.At(ctx, 0, p+"str", 1); !errors.Is(err, ErrNoHistory) {
		t.Errorf("before recording: err = %v, want ErrNoHistory", err)
	}

	cleanup := []string{"DEL", p + "ready", p + "other", p + "done", p + "late"}
	for _, k := range keys {
		cleanup = append(cleanup, p+k)
	}
	do(cleanup...)
	cancel()
	<-runErr
}

func show(t truth) string {
	return fmt.Sprintf("exists=%v type=%s expire=%d data=%v", t.exists, t.typ, t.expireAt, t.data)
}

// TestRebuildUnderLoad pipelines 20,000 INCRs over 200 keys in chunks of
// 1,000, so Chronokey processes large batches (one checkpoint pause covers
// many units). The truth needs no reads: after a key's j-th INCR its value
// is j. Every one of the 20,000 moments must rebuild to exactly that.
func TestRebuildUnderLoad(t *testing.T) {
	addr := os.Getenv("CHRONOKEY_TEST_PRIMARY")
	shadowAddr := os.Getenv("CHRONOKEY_TEST_SHADOW")
	scratchAddr := os.Getenv("CHRONOKEY_TEST_SCRATCH")
	if addr == "" || shadowAddr == "" || scratchAddr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY, CHRONOKEY_TEST_SHADOW or CHRONOKEY_TEST_SCRATCH not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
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

	runErr := make(chan error, 1)
	go func() {
		runErr <- capture.Run(ctx, capture.Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey",
				Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow:          &capture.ShadowConfig{Addr: shadowAddr},
			Store:           st,
			CheckpointEvery: 7,
		})
	}()
	p := "chronokey-load-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	for i := 0; ; i++ {
		primary.Do("SET", p+"ready", strconv.Itoa(i))
		if h, _ := st.History(0, p+"ready", 0, 1<<62, 0); len(h) > 0 {
			break
		}
		select {
		case err := <-runErr:
			t.Fatalf("Run stopped: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}

	const keys, total, chunk = 200, 20000, 1000
	rng := rand.New(rand.NewPCG(3, 4))
	count := make([]int, keys)
	start := time.Now()
	for sent := 0; sent < total; sent += chunk {
		cmds := make([][]string, chunk)
		for i := range cmds {
			k := rng.IntN(keys)
			count[k]++
			cmds[i] = []string{"INCR", p + strconv.Itoa(k)}
		}
		if _, err := primary.Pipeline(cmds); err != nil {
			t.Fatal(err)
		}
	}
	primary.Do("SET", p+"done", "1")
	for {
		if h, _ := st.History(0, p+"done", 0, 1<<62, 0); len(h) > 0 {
			break
		}
		select {
		case err := <-runErr:
			t.Fatalf("Run stopped: %v", err)
		case <-ctx.Done():
			t.Fatal("timed out waiting for recording")
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Logf("%d writes recorded in %v", total, time.Since(start).Round(time.Millisecond))

	rb := New(st, scratchAddr, "", "")
	defer rb.Close()
	start = time.Now()
	for k := range keys {
		key := p + strconv.Itoa(k)
		h, err := st.History(0, key, 0, 1<<62, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(h) != count[k] {
			t.Fatalf("key %d: %d changes recorded, %d made", k, len(h), count[k])
		}
		for j, e := range h {
			v, err := rb.At(ctx, 0, key, e.UnitEnd)
			if err != nil {
				t.Fatalf("key %d change %d: %v", k, j+1, err)
			}
			if !v.Exists || v.Data != strconv.Itoa(j+1) {
				t.Fatalf("key %d after change %d: got %v (exists %v), want %d", k, j+1, v.Data, v.Exists, j+1)
			}
		}
	}
	t.Logf("%d moments rebuilt in %v", total, time.Since(start).Round(time.Millisecond))

	del := []string{"DEL", p + "ready", p + "done"}
	for k := range keys {
		del = append(del, p+strconv.Itoa(k))
	}
	primary.Do(del...)
	cancel()
	<-runErr
}

// A value above the size cap can't be rebuilt; the error says why. No
// scratch is needed to find that out.
func TestTooLarge(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	b := st.NewBatch()
	b.AddCheckpoint(store.Checkpoint{Offset: 10, Time: time.Now(), Key: "big", Exists: true, ExpireAt: -1,
		Size: 3 << 20, Hash: make([]byte, 32)})
	if err := b.Commit(true); err != nil {
		t.Fatal(err)
	}
	rb := New(st, "127.0.0.1:1", "", "")
	defer rb.Close()
	_, err = rb.At(context.Background(), 0, "big", 10)
	if !errors.Is(err, ErrTooLarge) || !strings.Contains(err.Error(), "3145728 bytes") {
		t.Errorf("err = %v, want ErrTooLarge with the size", err)
	}
}

// TestRetention records history, then moves the sweeper's clock so the
// retention cutoff falls in the middle of it. Every kept moment must still
// rebuild exactly; a key with no change since the cutoff disappears, and
// when it changes again it is recorded from a fresh checkpoint.
func TestRetention(t *testing.T) {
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

	var fakeNow atomic.Int64
	fakeNow.Store(time.Now().UnixNano())
	p := "chronokey-retention-test:" + strconv.FormatInt(time.Now().UnixNano(), 10) + ":"
	runErr := make(chan error, 1)
	go func() {
		runErr <- capture.Run(ctx, capture.Config{
			Replica: repl.ReplicaConfig{
				Addr: addr, User: "chronokey", Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
			},
			Shadow:          &capture.ShadowConfig{Addr: shadowAddr},
			Store:           st,
			CheckpointEvery: 3,
			Retention: &capture.Retention{
				Keep: time.Hour, Every: 50 * time.Millisecond,
				Now: func() time.Time { return time.Unix(0, fakeNow.Load()) },
			},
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

	var hot []string // the value of "hot" after each change
	change := func(n int) {
		for range n {
			v := strconv.Itoa(len(hot))
			if len(hot)%4 == 3 {
				// Two keys at once: the op is shared with "multi".
				do("MSET", p+"hot", v, p+"multi", v)
			} else {
				do("SET", p+"hot", v)
			}
			hot = append(hot, v)
		}
	}
	change(10)
	do("SET", p+"old", "a")
	do("APPEND", p+"old", "b")
	waitFor(func() bool { return len(history(p+"old")) == 2 })
	time.Sleep(300 * time.Millisecond)
	cut := time.Now()
	time.Sleep(300 * time.Millisecond)
	change(10)
	do("SET", p+"done", "1")
	waitFor(func() bool { return len(history(p+"done")) == 1 })

	// An hour after the cut: everything before it is past retention.
	fakeNow.Store(cut.Add(time.Hour).UnixNano())
	waitFor(func() bool { return len(history(p+"old")) == 0 })
	time.Sleep(200 * time.Millisecond) // let that sweep finish

	rb := New(st, scratchAddr, "", "")
	defer rb.Close()
	h := history(p + "hot")
	if len(h) < 10 || len(h) > 10+3 {
		t.Fatalf("hot kept %d changes, want the 10 after the cut plus at most a checkpoint's worth", len(h))
	}
	for i, e := range h {
		want := hot[len(hot)-len(h)+i]
		v, err := rb.At(ctx, 0, p+"hot", e.UnitEnd)
		if err != nil || !v.Exists || v.Data != want {
			t.Errorf("hot change %d after retention: %v %v, want %q", i, v.Data, err, want)
		}
	}
	// Just before the first kept change: the kept base checkpoint, which
	// must hold exactly the value then (or no answer at all).
	if v, err := rb.At(ctx, 0, p+"hot", h[0].Offset-1); err == nil && v.Data != hot[len(hot)-len(h)-1] {
		t.Errorf("hot before its kept history: %v, want %q", v.Data, hot[len(hot)-len(h)-1])
	}

	// "old" changes again: it needs (and gets) a fresh checkpoint.
	do("APPEND", p+"old", "c")
	waitFor(func() bool { return len(history(p+"old")) == 1 })
	e := history(p + "old")[0]
	if v, err := rb.At(ctx, 0, p+"old", e.UnitEnd); err != nil || v.Data != "abc" {
		t.Errorf("old after its new change: %v, %v; want abc", v.Data, err)
	}
	if v, err := rb.At(ctx, 0, p+"old", e.Offset-1); err != nil || v.Data != "ab" {
		t.Errorf("old just before its new change: %v, %v; want ab", v.Data, err)
	}

	do("DEL", p+"ready", p+"hot", p+"multi", p+"old", p+"done")
	cancel()
	<-runErr
}

// sameTruth compares two states, letting expiry times differ by up to a
// second: on primaries before Redis 7.0 the truth's expiry comes from PTTL.
func sameTruth(a, b truth) bool {
	d := a.expireAt - b.expireAt
	if (a.expireAt < 0) != (b.expireAt < 0) || d > 1000 || d < -1000 {
		return false
	}
	a.expireAt, b.expireAt = 0, 0
	return reflect.DeepEqual(a, b)
}
