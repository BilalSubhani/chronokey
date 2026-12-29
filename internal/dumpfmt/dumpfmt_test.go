package dumpfmt

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/BilalSubhani/chronokey/internal/repl"
)

// "123456789" is the standard CRC check input; the server's CRC-64
// (Jones) gives 0xe9c6d914c4b8d9ca for it (crc64.c in the server).
func TestCRC(t *testing.T) {
	if got := crc64([]byte("123456789")); got != 0xe9c6d914c4b8d9ca {
		t.Fatalf("crc64(123456789) = %#x, want 0xe9c6d914c4b8d9ca", got)
	}
}

func TestListpackIntegers(t *testing.T) {
	// One entry of each integer encoding, then the end marker.
	entries := [][]byte{
		{0x05},             // 7-bit: 5
		{0xdf, 0xff},       // 13-bit: -1
		{0xf1, 0x00, 0x80}, // 16-bit: -32768
		{0xf2, 0xff, 0xff, 0x7f},
		{0xf3, 0x00, 0x00, 0x00, 0x80},
		{0xf4, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		{0x82, 'h', 'i'}, // 6-bit string
	}
	lp := []byte{0, 0, 0, 0, byte(len(entries)), 0}
	for _, e := range entries {
		lp = append(lp, e...)
		lp = append(lp, byte(len(e)))
	}
	lp = append(lp, 0xff)
	binary.LittleEndian.PutUint32(lp, uint32(len(lp)))
	got, err := listpackStrings(lp)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"5", "-1", "-32768", "8388607", "-2147483648", "-1", "hi"}
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d", len(got), len(want))
	}
	for i := range want {
		if string(got[i]) != want[i] {
			t.Errorf("entry %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestLZF(t *testing.T) {
	// A literal "a", then a back reference: length 9 (7 plus an extra
	// length byte of 0, plus 2), distance 1.
	got, err := lzfDecompress([]byte{0x00, 'a', 0xe0, 0x00, 0x00}, 10)
	if err != nil || string(got) != "aaaaaaaaaa" {
		t.Fatalf("lzf = %q, %v", got, err)
	}
}

// The same stream (two entries, groups g1 and g2, consumers alice and
// bob with one pending entry each) dumped by Redis 8.0 (type 21) and
// Redis 8.12 (type 27, RDB 17): converted, the second must match the
// first, apart from the times the entries were read.
func TestRedis8Stream(t *testing.T) {
	r80 := mustHex(t, "15011000000000000000010000000000000001c3252b102b00000011000201000101018161020001400a400c0004600540090781620202010601ff0202010101000002020267310201020200000000000000010000000000000001582512bfa20100000100000000000000020000000000000001592512bfa2010000010205616c696365582512bfa2010000582512bfa2010000010000000000000001000000000000000103626f62592512bfa2010000592512bfa20100000100000000000000020000000000000001026732020181ffffffffffffffff00000c008b398b0c6cf1da7e")
	r812 := mustHex(t, "1b011000000000000000010000000000000001c3252b102b00000011000201000101018161020001400a400c0004600540090781620202010601ff0202010101000002020267310201020200000000000000010000000000000001d62e12bfa20100000100000000000000020000000000000001d72e12bfa2010000010205616c696365d62e12bfa2010000d62e12bfa2010000010000000000000001000000000000000103626f62d72e12bfa2010000d72e12bfa2010000010000000000000002000000000000000100026732020181ffffffffffffffff0000004064406400000011005f3f8b828ae2e8c8")
	got, err := Downgrade(r812, 11)
	if err != nil {
		t.Fatal(err)
	}
	// Times differ between the two runs: compare with them blanked.
	blank := func(p []byte) string {
		h := hex.EncodeToString(p[:len(p)-10])
		for _, ts := range []string{"582512bfa2010000", "592512bfa2010000", "d62e12bfa2010000", "d72e12bfa2010000"} {
			h = strings.ReplaceAll(h, ts, "TTTTTTTTTTTTTTTT")
		}
		return h
	}
	if blank(got) != blank(r80) {
		t.Errorf("converted:\n%s\nwant:\n%s", blank(got), blank(r80))
	}
	if Version(got) != 11 {
		t.Errorf("version %d", Version(got))
	}
	// A non-zero count at the end: refused, not guessed at.
	bad := append([]byte(nil), r812[:len(r812)-11]...)
	bad = append(bad, 1)
	bad = binary.LittleEndian.AppendUint16(bad, 17)
	bad = binary.LittleEndian.AppendUint64(bad, crc64(bad))
	if _, err := Downgrade(bad, 11); !errors.Is(err, ErrUnsupported) {
		t.Errorf("non-zero Redis 8 count: %v, want ErrUnsupported", err)
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRejects(t *testing.T) {
	if _, err := Downgrade([]byte("short"), 9); err == nil {
		t.Error("a short payload was accepted")
	}
	mod := append([]byte{typeModule2, 0}, 11, 0)
	mod = binary.LittleEndian.AppendUint64(mod, crc64(mod))
	if _, err := Downgrade(mod, 9); !errors.Is(err, ErrUnsupported) {
		t.Errorf("module type: %v, want ErrUnsupported", err)
	}
	bad := append([]byte{typeString, 1, 'x'}, 11, 0)
	bad = binary.LittleEndian.AppendUint64(bad, 12345)
	if _, err := Downgrade(bad, 9); err == nil {
		t.Error("a payload with a wrong checksum was accepted")
	}
}

// TestAgainstServers writes values of every type on a Valkey 8.1 server
// (the test scratch), converts their DUMPs to the primary's version,
// RESTOREs them on the primary, and compares what both servers return.
func TestAgainstServers(t *testing.T) {
	src, dst := os.Getenv("CHRONOKEY_TEST_SCRATCH"), os.Getenv("CHRONOKEY_TEST_PRIMARY")
	if src == "" || dst == "" {
		t.Skip("CHRONOKEY_TEST_SCRATCH or CHRONOKEY_TEST_PRIMARY not set")
	}
	ctx := context.Background()
	from, err := repl.DialClient(ctx, src, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	to, err := repl.DialClient(ctx, dst, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer to.Close()
	target := serverRDB(t, to)
	t.Logf("primary writes RDB %d", target)

	p := fmt.Sprintf("dumpfmt-test:%d:", os.Getpid())
	big := strings.Repeat("0123456789", 30)
	many := func(n int, f func(i int) []string) []string {
		var out []string
		for i := range n {
			out = append(out, f(i)...)
		}
		return out
	}
	setups := map[string][]string{
		"str":       {"SET", p + "str", "hello"},
		"int":       {"SET", p + "int", "12345"},
		"lzf":       {"SET", p + "lzf", strings.Repeat("abc", 200)},
		"list":      {"RPUSH", p + "list", "a", "-7", "300", "70000", "c"},
		"list-big":  append([]string{"RPUSH", p + "list-big", strings.Repeat("x", 9000)}, many(300, func(i int) []string { return []string{big[:i%40] + strconv.Itoa(i)} })...),
		"set":       {"SADD", p + "set", "a", "b", "c"},
		"set-ints":  {"SADD", p + "set-ints", "1", "2", "-3"},
		"set-big":   append([]string{"SADD", p + "set-big"}, many(200, func(i int) []string { return []string{"m" + strconv.Itoa(i)} })...),
		"hash":      {"HSET", p + "hash", "f", "v", "n", "42", "neg", "-5000"},
		"hash-big":  append([]string{"HSET", p + "hash-big"}, many(200, func(i int) []string { return []string{"f" + strconv.Itoa(i), big} })...),
		"zset":      {"ZADD", p + "zset", "1", "a", "2.5", "b", "-inf", "lo", "inf", "hi", "-17", "neg"},
		"zset-big":  append([]string{"ZADD", p + "zset-big"}, many(200, func(i int) []string { return []string{strconv.Itoa(i) + ".25", "m" + strconv.Itoa(i)} })...),
		"stream":    {"XADD", p + "stream", "1-1", "f", "v", "n", "1"},
		"stream-cg": {"XADD", p + "stream-cg", "1-1", "a", "1"},
	}
	for _, args := range setups {
		mustDo(t, from, "DEL", args[1])
		mustDo(t, to, "DEL", args[1])
		mustDo(t, from, args...)
	}
	// A stream with deleted entries, groups, consumers and pending entries.
	sk := p + "stream-cg"
	mustDo(t, from, "XADD", sk, "2-1", "b", "2")
	mustDo(t, from, "XADD", sk, "3-1", "c", "3")
	mustDo(t, from, "XDEL", sk, "2-1")
	mustDo(t, from, "XGROUP", "CREATE", sk, "g1", "0")
	mustDo(t, from, "XGROUP", "CREATE", sk, "g2", "$")
	mustDo(t, from, "XREADGROUP", "GROUP", "g1", "alice", "COUNT", "1", "STREAMS", sk, ">")
	mustDo(t, from, "XREADGROUP", "GROUP", "g1", "bob", "STREAMS", sk, ">")
	mustDo(t, from, "XACK", sk, "g1", "1-1")

	for name, args := range setups {
		key := args[1]
		t.Run(name, func(t *testing.T) {
			dump := mustDo(t, from, "DUMP", key).Str
			out, err := Downgrade(dump, target)
			if err != nil {
				t.Fatalf("Downgrade from %d to %d: %v", Version(dump), target, err)
			}
			if v := Version(out); v > target {
				t.Fatalf("version %d after converting to %d", v, target)
			}
			if r := mustDo(t, to, "RESTORE", key, "0", string(out), "REPLACE"); r.Kind == repl.Error {
				t.Fatalf("primary refused the payload: %s", r.Str)
			}
			if a, b := contents(t, from, key), contents(t, to, key); !reflect.DeepEqual(a, b) {
				t.Errorf("after the round trip:\nsource  %q\nprimary %q", a, b)
			}
			mustDo(t, from, "DEL", key)
			mustDo(t, to, "DEL", key)
		})
	}
}

func mustDo(t *testing.T, c *repl.Client, args ...string) repl.Value {
	t.Helper()
	v, err := c.Do(args...)
	if err != nil {
		t.Fatalf("%s: %v", args[0], err)
	}
	if v.Kind == repl.Error && args[0] != "RESTORE" {
		t.Fatalf("%s: %s", strings.Join(args[:min(len(args), 3)], " "), v.Str)
	}
	return v
}

// contents reads a key back with plain commands, in a form that doesn't
// depend on the server's encoding.
func contents(t *testing.T, c *repl.Client, key string) []string {
	t.Helper()
	typ := string(mustDo(t, c, "TYPE", key).Str)
	var reply repl.Value
	sorted := false
	switch typ {
	case "string":
		reply = mustDo(t, c, "GET", key)
		return []string{typ, string(reply.Str)}
	case "list":
		reply = mustDo(t, c, "LRANGE", key, "0", "-1")
	case "set":
		reply, sorted = mustDo(t, c, "SMEMBERS", key), true
	case "hash":
		reply, sorted = mustDo(t, c, "HGETALL", key), true
	case "zset":
		reply = mustDo(t, c, "ZRANGE", key, "0", "-1", "WITHSCORES")
	case "stream":
		out := append([]string{typ}, flatten(mustDo(t, c, "XRANGE", key, "-", "+"))...)
		// Only the fields every version reports (7.0 added entries-read
		// and lag, which an older target can't hold).
		for _, g := range mustDo(t, c, "XINFO", "GROUPS", key).Elems {
			f := flatten(g)
			for i := 0; i+1 < len(f); i += 2 {
				switch f[i] {
				case "name", "consumers", "pending", "last-delivered-id":
					out = append(out, f[i], f[i+1])
				}
			}
		}
		for _, g := range []string{"g1", "g2"} {
			if r, _ := c.Do("XPENDING", key, g, "-", "+", "10"); r.Kind == repl.Array {
				// Drop idle times, which move.
				for _, e := range r.Elems {
					out = append(out, string(e.Elems[0].Str), string(e.Elems[1].Str), strconv.FormatInt(e.Elems[3].Int, 10))
				}
			}
		}
		return out
	default:
		t.Fatalf("type %q", typ)
	}
	out := flatten(reply)
	if sorted {
		slices.Sort(out)
	}
	return append([]string{typ}, out...)
}

func flatten(v repl.Value) []string {
	switch v.Kind {
	case repl.Array:
		var out []string
		for _, e := range v.Elems {
			out = append(out, flatten(e)...)
		}
		return out
	case repl.Integer:
		return []string{strconv.FormatInt(v.Int, 10)}
	}
	if v.Null {
		return []string{"(nil)"}
	}
	return []string{string(v.Str)}
}

// serverRDB is the RDB version the server writes, from a DUMP of a
// throwaway key.
func serverRDB(t *testing.T, c *repl.Client) int {
	k := fmt.Sprintf("dumpfmt-test:%d:probe", os.Getpid())
	mustDo(t, c, "SET", k, "x")
	defer c.Do("DEL", k)
	return Version(mustDo(t, c, "DUMP", k).Str)
}
