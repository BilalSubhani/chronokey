package store

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestTrimKey(t *testing.T) {
	s := openTest(t)
	b := s.NewBatch()
	at := func(off int64) time.Time { return t0.Add(time.Duration(off) * time.Second) }
	op := func(off int64, keys ...string) {
		b.AddOp(Op{Offset: off, Time: at(off), Cmd: "SET", Keys: keys, UnitEnd: off, Replayable: len(keys) == 1,
			Args: [][]byte{[]byte("SET")}})
	}
	cp := func(off int64, key string) {
		b.AddCheckpoint(Checkpoint{Offset: off, Time: at(off), Key: key, Exists: true, ExpireAt: -1, Dump: []byte("v")})
	}
	// a: checkpoints at 10 and 50, changes at 11, 20 (shared with b), 30, 51, 60.
	// b: checkpoint at 19, changes at 20 and 70.
	cp(10, "a")
	cp(19, "b")
	cp(50, "a")
	op(11, "a")
	op(20, "a", "b")
	op(30, "a")
	op(51, "a")
	op(60, "a")
	op(70, "b")
	commit(t, b)

	offsets := func(key string) (idx, cps []int64) {
		h, _ := s.History(0, key, 0, 1<<62, 0)
		for _, e := range h {
			idx = append(idx, e.Offset)
		}
		for off := int64(0); ; {
			c, err := s.CheckpointAfter(0, key, off)
			if err != nil {
				break
			}
			cps, off = append(cps, c.Offset), c.Offset
		}
		return
	}
	trim := func(key string, cutoff int64) TrimResult {
		t.Helper()
		tb := s.NewTrimBatch()
		res, err := s.TrimKey(tb, 0, key, cutoff)
		if err != nil {
			t.Fatal(err)
		}
		commit(t, tb)
		return res
	}
	hasOp := func(off int64) bool {
		_, err := s.Op(off)
		return !errors.Is(err, ErrNotFound)
	}

	// Nothing before the cutoff: untouched.
	if res := trim("a", 5); res.FirstKept != 10 || res.Removed != 0 {
		t.Errorf("cutoff 5: %+v", res)
	}

	// Cutoff 55: the first change kept is 60; its base is the checkpoint
	// at 50, so 51 stays too.
	res := trim("a", 55)
	if res.FirstKept != 50 || res.Deleted || res.Removed != 3 {
		t.Errorf("cutoff 55: %+v", res)
	}
	idx, cps := offsets("a")
	if !reflect.DeepEqual(idx, []int64{51, 60}) || !reflect.DeepEqual(cps, []int64{50}) {
		t.Errorf("a after cutoff 55: index %v, checkpoints %v", idx, cps)
	}
	if hasOp(11) || hasOp(30) || !hasOp(20) || !hasOp(51) {
		t.Errorf("ops: 11 %v, 20 %v (still b's), 30 %v, 51 %v", hasOp(11), hasOp(20), hasOp(30), hasOp(51))
	}

	// Cutoff past a's last change: a goes entirely.
	if res := trim("a", 65); !res.Deleted || res.FirstKept != -1 {
		t.Errorf("cutoff 65: %+v", res)
	}
	if idx, cps := offsets("a"); len(idx)+len(cps) != 0 || hasOp(60) {
		t.Errorf("a still has index %v, checkpoints %v", idx, cps)
	}

	// b keeps its change at 70 and the checkpoint before it; then goes, and
	// the op it shared with a goes with it.
	if res := trim("b", 65); res.FirstKept != 19 || !hasOp(20) {
		t.Errorf("b cutoff 65: %+v, op 20 %v", res, hasOp(20))
	}
	if res := trim("b", 100); !res.Deleted || hasOp(20) || hasOp(70) {
		t.Errorf("b cutoff 100: %+v, ops 20 %v 70 %v", res, hasOp(20), hasOp(70))
	}
	if keys, _, _ := s.NextKeys("", 10); len(keys) != 0 {
		t.Errorf("keys left: %v", keys)
	}
}

func TestNextKeysAndTrimBelow(t *testing.T) {
	s := openTest(t)
	b := s.NewBatch()
	for i, k := range []string{"a", "b\x00x", "c"} {
		b.AddOp(Op{Offset: int64(10 * (i + 1)), Time: t0.Add(time.Duration(i) * time.Second), DB: i % 2, Cmd: "SET",
			Keys: []string{k}, UnitEnd: int64(10 * (i + 1))})
	}
	b.AddBarrier(Barrier{Offset: 15, Time: t0, Kind: Unknown, Reason: "x"})
	commit(t, b)

	var got []KeyRef
	for cur := ""; ; {
		keys, next, err := s.NextKeys(cur, 2)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, keys...)
		if next == "" {
			break
		}
		cur = next
	}
	want := []KeyRef{{0, "a"}, {0, "c"}, {1, "b\x00x"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("keys: %+v, want %+v", got, want)
	}

	if err := s.TrimBelow(20); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Op(10); !errors.Is(err, ErrNotFound) {
		t.Error("op 10 survived")
	}
	if _, err := s.Op(20); err != nil {
		t.Error("op 20 was removed")
	}
	if brs, _ := s.Barriers(0, 100); len(brs) != 0 {
		t.Errorf("barriers left: %v", brs)
	}
	if off, err := s.OffsetAt(t0.Add(5 * time.Second)); err != nil || off != 30 {
		t.Errorf("time index: %d, %v", off, err)
	}

	if err := s.SetTrimmed(500); err != nil || s.Trimmed() != 500 {
		t.Fatal(err)
	}
	if last, _ := s.LastPosition(); last != 499 {
		t.Errorf("LastPosition after trimming = %d, want 499", last)
	}
}
