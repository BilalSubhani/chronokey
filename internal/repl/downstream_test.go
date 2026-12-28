package repl

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeReplica connects to addr and sends cmds, returning a reader for replies.
func fakeReplica(t *testing.T, addr string, cmds ...[]string) (net.Conn, *Reader) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	w := bufio.NewWriter(conn)
	for _, c := range cmds {
		w.Write(AppendCommand(nil, c...))
	}
	w.Flush()
	return conn, NewReader(conn)
}

func TestDownstreamAuthAndForwarding(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().String()

	type result struct {
		d   *Downstream
		err error
	}
	done := make(chan result, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		d, err := AcceptDownstream(ctx, ln, "s3cret")
		done <- result{d, err}
	}()

	// No AUTH: PSYNC is refused and the connection closed.
	_, r := fakeReplica(t, addr, []string{"PING"}, []string{"PSYNC", "?", "-1"})
	if v, _ := r.ReadValue(); string(v.Str) != "PONG" {
		t.Fatalf("PING reply %+v", v)
	}
	if v, _ := r.ReadValue(); v.Kind != Error || !strings.HasPrefix(string(v.Str), "NOAUTH") {
		t.Fatalf("PSYNC without AUTH: got %+v, want NOAUTH", v)
	}

	// Wrong password.
	_, r = fakeReplica(t, addr, []string{"AUTH", "nope"})
	if v, _ := r.ReadValue(); v.Kind != Error || !strings.HasPrefix(string(v.Str), "WRONGPASS") {
		t.Fatalf("wrong password: got %+v, want WRONGPASS", v)
	}

	// The real replica.
	conn, r := fakeReplica(t, addr,
		[]string{"PING"},
		[]string{"AUTH", "s3cret"},
		[]string{"REPLCONF", "listening-port", "6380"},
		[]string{"REPLCONF", "capa", "eof", "capa", "psync2"},
		[]string{"PSYNC", "?", "-1"},
	)
	for i := range 4 {
		if v, err := r.ReadValue(); err != nil || v.Kind == Error {
			t.Fatalf("handshake reply %d: %+v %v", i, v, err)
		}
	}
	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	d := res.d
	defer d.Close()

	w, err := d.StartFullSync("replid123", 500)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("REDIS0011snapshot"))
	if err := d.EndFullSync(); err != nil {
		t.Fatal(err)
	}
	set := AppendCommand(nil, "SET", "k", "v")
	d.Write(set)
	d.Flush()

	// What the replica sees: FULLRESYNC, the framed snapshot, the stream.
	v, err := r.ReadValue()
	if err != nil || string(v.Str) != "FULLRESYNC replid123 500" {
		t.Fatalf("got %+v %v, want FULLRESYNC replid123 500", v, err)
	}
	var snap strings.Builder
	if _, err := r.ReadRDB(&snap); err != nil || snap.String() != "REDIS0011snapshot" {
		t.Fatalf("snapshot %q, err %v", snap.String(), err)
	}
	if _, err := r.ReadValue(); err != nil || string(r.Raw()) != string(set) {
		t.Fatalf("stream %q, err %v", r.Raw(), err)
	}

	// ACKs from the replica are tracked. Before them it sends "\n"
	// keepalives, as Valkey does while loading a large snapshot.
	conn.Write([]byte("\n\n"))
	conn.Write(AppendCommand(nil, "REPLCONF", "ACK", "531", "FACK", "531"))
	deadline := time.Now().Add(5 * time.Second)
	for d.AckOffset() != 531 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if d.AckOffset() != 531 {
		t.Errorf("AckOffset() = %d, want 531", d.AckOffset())
	}
}

func TestDownstreamTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := AcceptDownstream(ctx, ln, "pw"); err == nil {
		t.Fatal("no error when nobody connects")
	}
	if _, err := AcceptDownstream(context.Background(), ln, ""); err == nil {
		t.Fatal("empty password accepted")
	}
}
