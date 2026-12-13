package store

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func commit(t *testing.T, b *Batch) {
	t.Helper()
	if err := b.Commit(false); err != nil {
		t.Fatal(err)
	}
}

var t0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func TestOpRoundTrip(t *testing.T) {
	s := openTest(t)
	op := Op{
		Offset: 120, Time: t0, DB: 3, Cmd: "SET", Keys: []string{"k"},
		Args: [][]byte{[]byte("SET"), []byte("k"), []byte("v\x00\xff")}, TxnID: 100, UnitEnd: 150,
		Replayable: true,
	}
	b := s.NewBatch()
	b.AddOp(op)
	commit(t, b)

	got, err := s.Op(120)
	if err != nil {
		t.Fatal(err)
	}
	got.Time = got.Time.UTC()
	if !reflect.DeepEqual(got, op) {
		t.Errorf("got %+v, want %+v", got, op)
	}
	if _, err := s.Op(121); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing op: err = %v, want ErrNotFound", err)
	}
}

func TestHistory(t *testing.T) {
	s := openTest(t)
	b := s.NewBatch()
	for i := int64(1); i <= 10; i++ {
		b.AddOp(Op{Offset: i * 10, Time: t0.Add(time.Duration(i) * time.Second), Cmd: "INCR",
			Keys: []string{"counter"}, UnitEnd: i * 10, Replayable: true})
	}
	// Keys that share a prefix with "counter" or contain zero bytes, and the
	// same key in another database, must not show up in its history.
	for _, k := range []string{"counter\x00x", "counterx", "counte"} {
		b.AddOp(Op{Offset: 5, Time: t0, Cmd: "SET", Keys: []string{k}, UnitEnd: 5})
	}
	b.AddOp(Op{Offset: 7, Time: t0, DB: 1, Cmd: "SET", Keys: []string{"counter"}, UnitEnd: 7})
	commit(t, b)

	all, err := s.History(0, "counter", 0, 1<<62, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 10 || all[0].Offset != 10 || all[9].Offset != 100 {
		t.Fatalf("history: %d entries %+v", len(all), all)
	}
	if all[3].Cmd != "INCR" || !all[3].Replayable || !all[3].Time.Equal(t0.Add(4*time.Second)) {
		t.Errorf("entry 3 = %+v", all[3])
	}

	some, _ := s.History(0, "counter", 30, 60, 0)
	if len(some) != 4 || some[0].Offset != 30 || some[3].Offset != 60 {
		t.Errorf("range [30,60]: %+v", some)
	}
	limited, _ := s.History(0, "counter", 0, 1<<62, 3)
	if len(limited) != 3 {
		t.Errorf("limit 3: got %d", len(limited))
	}
	zero, _ := s.History(0, "counter\x00x", 0, 1<<62, 0)
	if len(zero) != 1 || zero[0].Offset != 5 {
		t.Errorf("key with zero byte: %+v", zero)
	}
	other, _ := s.History(1, "counter", 0, 1<<62, 0)
	if len(other) != 1 || other[0].Offset != 7 {
		t.Errorf("db 1: %+v", other)
	}
}

func TestCheckpointAtOrBefore(t *testing.T) {
	s := openTest(t)
	b := s.NewBatch()
	for _, off := range []int64{100, 200, 300} {
		b.AddCheckpoint(Checkpoint{Offset: off, Time: t0, Key: "k", Exists: true, ExpireAt: -1,
			Dump: []byte{byte(off / 100)}})
	}
	b.AddCheckpoint(Checkpoint{Offset: 400, Time: t0, Key: "k", Exists: false, ExpireAt: -1})
	b.AddCheckpoint(Checkpoint{Offset: 250, Time: t0, Key: "kk", Exists: true, ExpireAt: 99, Dump: []byte("x")})
	commit(t, b)

	for _, tt := range []struct {
		at, want int64
		exists   bool
	}{
		{100, 100, true}, {199, 100, true}, {200, 200, true}, {299, 200, true},
		{350, 300, true}, {400, 400, false}, {1 << 40, 400, false},
	} {
		cp, err := s.CheckpointAtOrBefore(0, "k", tt.at)
		if err != nil {
			t.Fatalf("at %d: %v", tt.at, err)
		}
		if cp.Offset != tt.want || cp.Exists != tt.exists {
			t.Errorf("at %d: got offset %d exists %v, want %d %v", tt.at, cp.Offset, cp.Exists, tt.want, tt.exists)
		}
	}
	if _, err := s.CheckpointAtOrBefore(0, "k", 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("before first: err = %v, want ErrNotFound", err)
	}
	cp, _ := s.CheckpointAtOrBefore(0, "kk", 1000)
	if cp.ExpireAt != 99 || string(cp.Dump) != "x" {
		t.Errorf("kk: %+v", cp)
	}

	for _, tt := range []struct{ after, want int64 }{{0, 100}, {99, 100}, {100, 200}, {350, 400}} {
		cp, err := s.CheckpointAfter(0, "k", tt.after)
		if err != nil || cp.Offset != tt.want {
			t.Errorf("after %d: got %d, %v; want %d", tt.after, cp.Offset, err, tt.want)
		}
	}
	// After the last one: nothing.
	if _, err := s.CheckpointAfter(0, "k", 400); !errors.Is(err, ErrNotFound) {
		t.Errorf("after last: err = %v, want ErrNotFound", err)
	}
}

func TestBarriersAndOffsetAt(t *testing.T) {
	s := openTest(t)
	b := s.NewBatch()
	b.AddOp(Op{Offset: 10, Time: t0, Cmd: "SET", Keys: []string{"a"}, UnitEnd: 10})
	b.AddBarrier(Barrier{Offset: 20, Time: t0.Add(time.Second), Kind: FlushDB, DB: 2, Reason: "FLUSHDB"})
	b.AddOp(Op{Offset: 30, Time: t0.Add(2 * time.Second), Cmd: "SET", Keys: []string{"a"}, UnitEnd: 30})
	b.AddBarrier(Barrier{Offset: 40, Time: t0.Add(3 * time.Second), Kind: Unknown, Reason: "SWAPDB"})
	commit(t, b)

	if brs, err := s.Barriers(40, 10); err != nil || len(brs) != 0 {
		t.Errorf("empty range: %v, %v", brs, err)
	}
	brs, err := s.Barriers(10, 40)
	if err != nil {
		t.Fatal(err)
	}
	if len(brs) != 2 || brs[0].Kind != FlushDB || brs[0].DB != 2 || brs[1].Kind != Unknown || brs[1].Reason != "SWAPDB" {
		t.Errorf("barriers: %+v", brs)
	}
	if brs, _ := s.Barriers(20, 39); len(brs) != 0 {
		t.Errorf("(20,39]: %+v", brs)
	}

	for _, tt := range []struct {
		at   time.Time
		want int64
	}{
		{t0, 10}, {t0.Add(1500 * time.Millisecond), 20}, {t0.Add(2 * time.Second), 30}, {t0.Add(time.Hour), 40},
	} {
		got, err := s.OffsetAt(tt.at)
		if err != nil || got != tt.want {
			t.Errorf("OffsetAt(%v) = %d, %v; want %d", tt.at.Sub(t0), got, err, tt.want)
		}
	}
	if _, err := s.OffsetAt(t0.Add(-time.Second)); !errors.Is(err, ErrNotFound) {
		t.Errorf("before first: err = %v, want ErrNotFound", err)
	}
}

// Reopening must find everything that was committed.
func TestReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b := s.NewBatch()
	b.AddOp(Op{Offset: 1, Time: t0, Cmd: "SET", Keys: []string{"k"}, UnitEnd: 1})
	if err := b.Commit(true); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Op(1); err != nil {
		t.Errorf("after reopen: %v", err)
	}
}

func TestLastPosition(t *testing.T) {
	s := openTest(t)
	if p, err := s.LastPosition(); err != nil || p != -1 {
		t.Fatalf("empty store: %d, %v", p, err)
	}
	b := s.NewBatch()
	b.AddOp(Op{Offset: 50, Time: t0, Cmd: "SET", Keys: []string{"k"}, UnitEnd: 50})
	b.AddBarrier(Barrier{Offset: 70, Time: t0, Kind: Unknown})
	b.AddOp(Op{Offset: 60, Time: t0, Cmd: "SET", Keys: []string{"k"}, UnitEnd: 60})
	commit(t, b)
	if p, _ := s.LastPosition(); p != 70 {
		t.Errorf("LastPosition = %d, want 70", p)
	}
}

func TestCheckpointTooLarge(t *testing.T) {
	s := openTest(t)
	b := s.NewBatch()
	h := make([]byte, 32)
	h[0] = 7
	b.AddCheckpoint(Checkpoint{Offset: 10, Time: t0, Key: "big", Exists: true, ExpireAt: -1, Size: 5 << 20, Hash: h})
	b.AddCheckpoint(Checkpoint{Offset: 10, Time: t0, Key: "small", Exists: true, ExpireAt: -1, Dump: []byte("x")})
	commit(t, b)
	big, err := s.CheckpointAtOrBefore(0, "big", 10)
	if err != nil || !big.TooLarge() || big.Size != 5<<20 || big.Hash[0] != 7 || len(big.Dump) != 0 {
		t.Errorf("big: %+v, %v", big, err)
	}
	small, err := s.CheckpointAtOrBefore(0, "small", 10)
	if err != nil || small.TooLarge() || string(small.Dump) != "x" {
		t.Errorf("small: %+v, %v", small, err)
	}
}
