package repl

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakePrimary accepts one connection, checks each command it receives
// against script, and writes the scripted reply.
type step struct {
	want  string // expected command, args joined by spaces
	reply string // raw bytes to send back
}

func fakePrimary(t *testing.T, script []step) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := NewReader(conn)
		for _, s := range script {
			v, err := r.ReadValue()
			if err != nil {
				t.Errorf("fake primary: reading %q: %v", s.want, err)
				return
			}
			var args []string
			for _, e := range v.Elems {
				args = append(args, string(e.Str))
			}
			if got := strings.Join(args, " "); got != s.want {
				t.Errorf("fake primary: got %q, want %q", got, s.want)
				return
			}
			conn.Write([]byte(s.reply))
		}
		// Wait for the client to close.
		conn.Read(make([]byte, 1))
	}()
	return ln.Addr().String()
}

func TestFullResync(t *testing.T) {
	const replID = "8f0a5c3b2e1d4f6a7b8c9d0e1f2a3b4c5d6e7f80"
	rdb := "REDIS0011fake-snapshot"
	set := string(AppendCommand(nil, "SET", "k", "v"))
	addr := fakePrimary(t, []step{
		{"AUTH chronokey secret", "+OK\r\n"},
		{"PING", "+PONG\r\n"},
		{"REPLCONF listening-port 7000", "+OK\r\n"},
		{"REPLCONF capa eof capa psync2", "+OK\r\n"},
		{"PSYNC ? -1", "\n\n+FULLRESYNC " + replID + " 100\r\n\n\n$EOF:" + testMark + "\r\n" + rdb + testMark},
		{"REPLCONF ACK 100", set},
		{"REPLCONF ACK " + strconv.Itoa(100+len(set)), ""},
	})

	rp, err := Dial(context.Background(), ReplicaConfig{
		Addr: addr, User: "chronokey", Password: "secret", ListeningPort: 7000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rp.Close()

	var snap bytes.Buffer
	res, err := rp.PSync("", -1, func(SyncResult) (io.Writer, error) { return &snap, nil })
	if err != nil {
		t.Fatal(err)
	}
	want := SyncResult{Full: true, ReplID: replID, Offset: 100, RDBBytes: int64(len(rdb))}
	if res != want {
		t.Errorf("PSync = %+v, want %+v", res, want)
	}
	if snap.String() != rdb {
		t.Errorf("snapshot = %q, want %q", snap.String(), rdb)
	}

	if err := rp.Ack(); err != nil {
		t.Fatal(err)
	}
	if _, err := rp.ReadCommand(); err != nil {
		t.Fatal(err)
	}
	if string(rp.Raw()) != set {
		t.Errorf("command = %q, want %q", rp.Raw(), set)
	}
	if got := rp.StreamOffset(); got != int64(100+len(set)) {
		t.Errorf("StreamOffset() = %d, want %d", got, 100+len(set))
	}
	rp.SetAckOffset(rp.StreamOffset())
	if err := rp.Ack(); err != nil {
		t.Fatal(err)
	}
}

func TestPartialResync(t *testing.T) {
	for _, tt := range []struct {
		name, reply, wantID string
	}{
		{"same id", "+CONTINUE\r\n", "oldid"},
		{"new id after failover", "+CONTINUE newid\r\n", "newid"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			addr := fakePrimary(t, []step{
				{"PING", "+PONG\r\n"},
				{"REPLCONF capa eof capa psync2", "+OK\r\n"},
				{"PSYNC oldid 501", tt.reply},
			})
			rp, err := Dial(context.Background(), ReplicaConfig{Addr: addr})
			if err != nil {
				t.Fatal(err)
			}
			defer rp.Close()
			res, err := rp.PSync("oldid", 500, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := SyncResult{ReplID: tt.wantID, Offset: 500}
			if res != want || rp.StreamOffset() != 500 || rp.AckOffset() != 500 {
				t.Errorf("PSync = %+v, offsets %d/%d; want %+v, 500", res, rp.StreamOffset(), rp.AckOffset(), want)
			}
		})
	}
}

// A primary with requirepass answers everything before AUTH with NOAUTH,
// so the replica must log in before its first PING.
func TestAuthBeforePing(t *testing.T) {
	addr := fakePrimary(t, []step{
		{"AUTH secret", "+OK\r\n"},
		{"PING", "+PONG\r\n"},
		{"REPLCONF capa eof capa psync2", "+OK\r\n"},
	})
	rp, err := Dial(context.Background(), ReplicaConfig{Addr: addr, Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	rp.Close()
}

func TestAuthFailure(t *testing.T) {
	addr := fakePrimary(t, []step{
		{"AUTH bad", "-WRONGPASS invalid username-password pair\r\n"},
	})
	_, err := Dial(context.Background(), ReplicaConfig{Addr: addr, Password: "bad"})
	if !errors.Is(err, ErrReply) || !strings.Contains(err.Error(), "WRONGPASS") {
		t.Errorf("err = %v, want a WRONGPASS reply error", err)
	}
}

// TestRealPrimary runs against a real Valkey or Redis. It is skipped unless
// CHRONOKEY_TEST_PRIMARY is set, e.g. with the dev servers:
//
//	set -a; . dev/.env; set +a
//	CHRONOKEY_TEST_PRIMARY=127.0.0.1:6379 go test ./internal/repl -run RealPrimary
//
// The replica logs in as user "chronokey" with CHRONOKEY_REPL_PASSWORD. Writes
// to the primary use the default user without a password.
func TestRealPrimary(t *testing.T) {
	addr := os.Getenv("CHRONOKEY_TEST_PRIMARY")
	if addr == "" {
		t.Skip("CHRONOKEY_TEST_PRIMARY not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client := newTestClient(t, addr)
	key := "chronokey-test:" + strconv.FormatInt(time.Now().UnixNano(), 10)
	client.do(t, "SET", key, "before-sync")

	rp, err := Dial(ctx, ReplicaConfig{
		Addr: addr, User: "chronokey", Password: os.Getenv("CHRONOKEY_REPL_PASSWORD"),
		ListeningPort: 7000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rp.Close()

	res, err := rp.PSync("", -1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Full || len(res.ReplID) != 40 || res.RDBBytes < 9 {
		t.Fatalf("unexpected sync result %+v", res)
	}
	t.Logf("full resync: id %s offset %d, snapshot %d bytes", res.ReplID, res.Offset, res.RDBBytes)

	// With diskless sync the primary waits for an ACK before streaming.
	go rp.AckEvery(ctx, time.Second)
	client.do(t, "SET", key, "after-sync")
	client.do(t, "DEL", key)

	// Read until we see our DEL; skip SELECT, PING and other keys' writes.
	var seen []string
	for len(seen) == 0 || seen[len(seen)-1] != "DEL "+key {
		v, err := rp.ReadCommand()
		if err != nil {
			t.Fatalf("after %v: %v", seen, err)
		}
		if len(v.Elems) >= 2 && string(v.Elems[1].Str) == key {
			var args []string
			for _, e := range v.Elems {
				args = append(args, string(e.Str))
			}
			seen = append(seen, strings.Join(args, " "))
		}
	}
	if want := []string{"SET " + key + " after-sync", "DEL " + key}; strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Errorf("stream = %q, want %q", seen, want)
	}

	// Our byte count must land exactly on the primary's offset. Other tests
	// may write to the same primary at the same time, so read until we reach
	// the offset the primary reports, then require an exact match.
	info := client.do(t, "INFO", "replication")
	_, after, _ := strings.Cut(info, "master_repl_offset:")
	primaryOff, err := strconv.ParseInt(strings.TrimSpace(strings.SplitN(after, "\n", 2)[0]), 10, 64)
	if err != nil {
		t.Fatalf("parsing master_repl_offset: %v", err)
	}
	for rp.StreamOffset() < primaryOff {
		if _, err := rp.ReadCommand(); err != nil {
			t.Fatal(err)
		}
	}
	if rp.StreamOffset() != primaryOff {
		t.Errorf("stream offset %d passed primary offset %d without landing on it", rp.StreamOffset(), primaryOff)
	}
}

// testClient is a minimal client for writing to the real primary in tests.
type testClient struct {
	conn net.Conn
	r    *Reader
	w    *bufio.Writer
}

func newTestClient(t *testing.T, addr string) *testClient {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &testClient{conn: conn, r: NewReader(conn), w: bufio.NewWriter(conn)}
}

func (c *testClient) do(t *testing.T, args ...string) string {
	t.Helper()
	c.w.Write(AppendCommand(nil, args...))
	if err := c.w.Flush(); err != nil {
		t.Fatal(err)
	}
	v, err := c.r.ReadValue()
	if err != nil || v.Kind == Error {
		t.Fatalf("%v: %v %s", args, err, v.Str)
	}
	return string(v.Str)
}
