package parse

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

// loadTable reads the COMMAND INFO reply captured from Valkey 8.1.
func loadTable(t *testing.T) *Table {
	t.Helper()
	f, err := os.Open("testdata/command-info-valkey-8.1.resp")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	v, err := repl.NewReader(f).ReadValue()
	if err != nil {
		t.Fatal(err)
	}
	tbl, err := NewTable(v)
	if err != nil {
		t.Fatal(err)
	}
	return tbl
}

func args(s string) [][]byte {
	var out [][]byte
	for f := range strings.FieldsSeq(s) {
		out = append(out, []byte(f))
	}
	return out
}

func TestWriteKeys(t *testing.T) {
	tbl := loadTable(t)
	tests := []struct {
		cmd      string
		wantName string
		want     []string
	}{
		{"SET k v", "SET", []string{"k"}},
		{"set k v EX 10", "SET", []string{"k"}},
		{"MSET a 1 b 2 c 3", "MSET", []string{"a", "b", "c"}},
		{"DEL a b c", "DEL", []string{"a", "b", "c"}},
		{"HSET h f v f2 v2", "HSET", []string{"h"}},
		{"INCRBY counter 5", "INCRBY", []string{"counter"}},
		// Only the destination changes; the sources are read.
		{"SINTERSTORE dst s1 s2", "SINTERSTORE", []string{"dst"}},
		{"ZUNIONSTORE dst 2 z1 z2 WEIGHTS 1 2", "ZUNIONSTORE", []string{"dst"}},
		{"RENAME old new", "RENAME", []string{"old", "new"}},
		{"SMOVE src dst member", "SMOVE", []string{"src", "dst"}},
		{"LMOVE src dst LEFT RIGHT", "LMOVE", []string{"src", "dst"}},
		{"COPY src dst", "COPY", []string{"dst"}},
		// Subcommand with the key in position 2.
		{"XGROUP CREATE stream grp $", "XGROUP CREATE", []string{"stream"}},
		{"PEXPIREAT k 1700000000000", "PEXPIREAT", []string{"k"}},
		// Count-based key lists.
		{"EVAL script 2 k1 k2 arg", "EVAL", []string{"k1", "k2"}},
		{"EVAL script 0 arg", "EVAL", nil},
		// Keyword-based begin_search: STORE <key>.
		{"GEORADIUS src 0 0 10 km STORE dst", "GEORADIUS", []string{"dst"}},
		// A shard channel is not a key.
		{"SPUBLISH chan msg", "SPUBLISH", nil},
		{"PUBLISH chan msg", "PUBLISH", nil},
	}
	for _, tt := range tests {
		t.Run(tt.cmd, func(t *testing.T) {
			keys, name, ok := tbl.WriteKeys(args(tt.cmd))
			if !ok {
				t.Fatal("command not found")
			}
			if name != tt.wantName || !reflect.DeepEqual(keys, tt.want) {
				t.Errorf("got %s %q, want %s %q", name, keys, tt.wantName, tt.want)
			}
		})
	}
}

func TestWriteKeysUnknown(t *testing.T) {
	if _, _, ok := loadTable(t).WriteKeys(args("NOSUCHCMD k")); ok {
		t.Error("unknown command reported as known")
	}
}

func TestParser(t *testing.T) {
	tbl := loadTable(t)
	p := NewParser(tbl, 100)
	now := time.Unix(0, 0)

	feed := func(cmd string, off int64) []Change {
		t.Helper()
		out, err := p.Feed(args(cmd), off, now)
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		return out
	}

	if out := feed("PING", 110); out != nil || p.SafeOffset() != 110 {
		t.Errorf("PING: got %v, safe %d", out, p.SafeOffset())
	}
	feed("SELECT 3", 120)
	got := feed("SET k v", 130)
	want := []Change{{Offset: 130, Time: now, DB: 3, Cmd: "SET", Keys: []string{"k"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SET: got %+v, want %+v", got, want)
	}

	// A transaction is held back until EXEC, and the safe offset does not
	// move inside it.
	feed("MULTI", 140)
	if out := feed("INCR a", 150); out != nil {
		t.Errorf("change inside MULTI returned early: %+v", out)
	}
	feed("SELECT 0", 160)
	feed("DEL b", 170)
	if p.SafeOffset() != 130 {
		t.Errorf("safe offset inside MULTI = %d, want 130", p.SafeOffset())
	}
	got = feed("EXEC", 180)
	want = []Change{
		{Offset: 150, Time: now, DB: 3, Cmd: "INCR", Keys: []string{"a"}, TxnID: 140},
		{Offset: 170, Time: now, DB: 0, Cmd: "DEL", Keys: []string{"b"}, TxnID: 140},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EXEC: got %+v, want %+v", got, want)
	}
	if p.SafeOffset() != 180 {
		t.Errorf("safe offset after EXEC = %d, want 180", p.SafeOffset())
	}

	got = feed("FLUSHDB", 190)
	if len(got) != 1 || got[0].Scope != ScopeDB || got[0].DB != 0 {
		t.Errorf("FLUSHDB: got %+v", got)
	}
	got = feed("SOMEMODULE.CMD k", 200)
	if len(got) != 1 || !got[0].Unknown || got[0].Cmd != "SOMEMODULE.CMD" {
		t.Errorf("unknown command: got %+v", got)
	}
}

func TestParserErrors(t *testing.T) {
	tbl := loadTable(t)
	for _, seq := range [][]string{
		{"EXEC"},
		{"MULTI", "MULTI"},
		{"SELECT x"},
		{"SELECT"},
	} {
		p := NewParser(tbl, 0)
		var err error
		for i, c := range seq {
			_, err = p.Feed(args(c), int64(i+1), time.Time{})
		}
		if err == nil {
			t.Errorf("%q: no error", seq)
		}
	}
}
