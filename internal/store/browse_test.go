package store

import (
	"testing"
	"time"
)

func addOps(t *testing.T, s *Store, db int, keys ...string) {
	t.Helper()
	last, _ := s.LastPosition()
	b := s.NewBatch()
	for i, k := range keys {
		off := last + 10 + int64(i)*10
		b.AddOp(Op{Offset: off, Time: t0.Add(time.Duration(off) * time.Second), DB: db, Cmd: "SET",
			Keys: []string{k}, UnitEnd: off, Replayable: true, Args: [][]byte{[]byte("SET"), []byte(k), []byte("v")}})
	}
	commit(t, b)
}

func names(ks []KeyInfo) []string {
	var out []string
	for _, k := range ks {
		out = append(out, k.Key)
	}
	return out
}

func TestKeys(t *testing.T) {
	s := openTest(t)
	addOps(t, s, 0, "session:1", "session:2", "cart:1", "session:1", "sessions", "a\x00b", "a", "session:3")
	addOps(t, s, 1, "session:9")

	all, _, more, err := s.Keys(0, "*", "", 100, 1000)
	if err != nil || more {
		t.Fatal(err, more)
	}
	want := []string{"a", "a\x00b", "cart:1", "session:1", "session:2", "session:3", "sessions"}
	if got := names(all); !equal(got, want) {
		t.Fatalf("all keys = %q, want %q", got, want)
	}
	// session:1 changed twice: its last change is the later one.
	if all[3].LastOffset <= all[4].LastOffset {
		t.Errorf("session:1 last offset %d, should be after session:2's %d", all[3].LastOffset, all[4].LastOffset)
	}

	ks, _, _, _ := s.Keys(0, "session:*", "", 100, 1000)
	if got := names(ks); !equal(got, []string{"session:1", "session:2", "session:3"}) {
		t.Errorf("session:* = %q", got)
	}
	ks, _, _, _ = s.Keys(0, "*:1", "", 100, 1000)
	if got := names(ks); !equal(got, []string{"cart:1", "session:1"}) {
		t.Errorf("*:1 = %q", got)
	}
	ks, _, _, _ = s.Keys(0, "a", "", 100, 1000)
	if got := names(ks); !equal(got, []string{"a"}) {
		t.Errorf("literal a = %q (must not match a\\x00b)", got)
	}
	ks, _, _, _ = s.Keys(1, "*", "", 100, 1000)
	if got := names(ks); !equal(got, []string{"session:9"}) {
		t.Errorf("db 1 = %q", got)
	}

	// Paging: two at a time gives every key once.
	var paged []string
	after := ""
	for {
		ks, _, more, err := s.Keys(0, "*", after, 2, 1000)
		if err != nil {
			t.Fatal(err)
		}
		paged = append(paged, names(ks)...)
		if !more {
			break
		}
		after = ks[len(ks)-1].Key
	}
	if !equal(paged, want) {
		t.Errorf("paged = %q, want %q", paged, want)
	}

	// A scan limit stops early and says where.
	ks, scanned, more, _ := s.Keys(0, "sessions", "", 100, 1000)
	if !equal(names(ks), []string{"sessions"}) || more {
		t.Errorf("sessions = %q more=%v", names(ks), more)
	}
	ks, scanned, more, _ = s.Keys(0, "*s", "", 100, 2)
	if len(ks) != 0 || !more || scanned != "a\x00b" {
		t.Errorf("limited scan = %q, scanned %q, more %v", names(ks), scanned, more)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestOpsPaging(t *testing.T) {
	s := openTest(t)
	addOps(t, s, 0, "a", "b", "c", "d") // offsets 9, 19, 29, 39

	ops, err := s.OpsAfter(19, 10)
	if err != nil || len(ops) != 2 || ops[0].Offset != 29 || ops[1].Offset != 39 {
		t.Fatalf("OpsAfter(19) = %+v, %v", ops, err)
	}
	if ops[0].Args != nil || ops[0].Keys[0] != "c" {
		t.Errorf("feed ops should have keys but no args: %+v", ops[0])
	}
	ops, _ = s.OpsBefore(39, time.Time{}, 2)
	if len(ops) != 2 || ops[0].Offset != 29 || ops[1].Offset != 19 {
		t.Fatalf("OpsBefore(39) = %+v", ops)
	}
	ops, _ = s.OpsBefore(1<<62, t0.Add(25*time.Second), 10)
	if len(ops) != 2 || ops[1].Offset != 29 {
		t.Fatalf("OpsBefore since t0+25s = %+v", ops)
	}
}

func TestChanged(t *testing.T) {
	s := openTest(t)
	ch := s.Changed()
	select {
	case <-ch:
		t.Fatal("closed before any commit")
	default:
	}
	addOps(t, s, 0, "x")
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("not closed after commit")
	}
	if s.Changed() == ch {
		t.Error("a fresh channel should follow")
	}
}
