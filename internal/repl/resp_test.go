package repl

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestReadValue(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want Value
	}{
		{"simple string", "+OK\r\n", Value{Kind: SimpleString, Str: []byte("OK")}},
		{"error", "-ERR bad\r\n", Value{Kind: Error, Str: []byte("ERR bad")}},
		{"integer", ":42\r\n", Value{Kind: Integer, Int: 42}},
		{"negative integer", ":-7\r\n", Value{Kind: Integer, Int: -7}},
		{"bulk string", "$5\r\nhello\r\n", Value{Kind: BulkString, Str: []byte("hello")}},
		{"empty bulk string", "$0\r\n\r\n", Value{Kind: BulkString, Str: []byte{}}},
		{"bulk with CRLF inside", "$4\r\na\r\nb\r\n", Value{Kind: BulkString, Str: []byte("a\r\nb")}},
		{"null bulk", "$-1\r\n", Value{Kind: BulkString, Null: true}},
		{"null array", "*-1\r\n", Value{Kind: Array, Null: true}},
		{"empty array", "*0\r\n", Value{Kind: Array, Elems: []Value{}}},
		{"command", "*3\r\n$3\r\nSET\r\n$1\r\nk\r\n$1\r\nv\r\n", Value{Kind: Array, Elems: []Value{
			{Kind: BulkString, Str: []byte("SET")},
			{Kind: BulkString, Str: []byte("k")},
			{Kind: BulkString, Str: []byte("v")},
		}}},
		{"nested array", "*2\r\n:1\r\n*1\r\n+x\r\n", Value{Kind: Array, Elems: []Value{
			{Kind: Integer, Int: 1},
			{Kind: Array, Elems: []Value{{Kind: SimpleString, Str: []byte("x")}}},
		}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewReader(strings.NewReader(tt.in))
			got, err := r.ReadValue()
			if err != nil {
				t.Fatalf("ReadValue: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
			if string(r.Raw()) != tt.in {
				t.Errorf("Raw() = %q, want %q", r.Raw(), tt.in)
			}
			if r.Offset() != int64(len(tt.in)) {
				t.Errorf("Offset() = %d, want %d", r.Offset(), len(tt.in))
			}
		})
	}
}

func TestReadValueErrors(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want error
	}{
		{"unknown type", "?x\r\n", ErrProtocol},
		{"empty line", "\r\n", ErrProtocol},
		{"LF without CR", "+OK\n", ErrProtocol},
		{"bad integer", ":12a\r\n", ErrProtocol},
		{"negative length", "$-2\r\n", ErrProtocol},
		{"bulk too long", "$536870913\r\n", ErrProtocol},
		{"array too long", "*16777217\r\n", ErrProtocol},
		{"bulk missing CRLF", "$3\r\nabcXY", ErrProtocol},
		{"line too long", "+" + strings.Repeat("a", maxLineLen+1) + "\r\n", ErrProtocol},
		{"too deep", strings.Repeat("*1\r\n", MaxDepth+1) + ":1\r\n", ErrProtocol},
		{"truncated line", "+OK", io.ErrUnexpectedEOF},
		{"truncated bulk", "$5\r\nhel", io.ErrUnexpectedEOF},
		{"truncated array", "*2\r\n:1\r\n", io.ErrUnexpectedEOF},
		{"clean EOF", "", io.EOF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewReader(strings.NewReader(tt.in)).ReadValue()
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

// The replication offset is a byte count across many commands, so Offset
// must keep growing while Raw resets for each value.
func TestOffsetAcrossValues(t *testing.T) {
	cmds := []string{
		"*1\r\n$4\r\nPING\r\n",
		"*2\r\n$6\r\nSELECT\r\n$1\r\n0\r\n",
		"*3\r\n$3\r\nSET\r\n$3\r\nkey\r\n$5\r\nvalue\r\n",
	}
	r := NewReader(strings.NewReader(strings.Join(cmds, "")))
	var total int64
	for i, c := range cmds {
		if _, err := r.ReadValue(); err != nil {
			t.Fatalf("command %d: %v", i, err)
		}
		total += int64(len(c))
		if string(r.Raw()) != c {
			t.Errorf("command %d: Raw() = %q, want %q", i, r.Raw(), c)
		}
		if r.Offset() != total {
			t.Errorf("command %d: Offset() = %d, want %d", i, r.Offset(), total)
		}
	}
	if _, err := r.ReadValue(); err != io.EOF {
		t.Errorf("after last command: err = %v, want io.EOF", err)
	}
}

// Values bigger than the bufio buffer must still decode and count correctly.
func TestLargeBulkString(t *testing.T) {
	val := strings.Repeat("x", 200<<10)
	in := string(AppendCommand(nil, "SET", "big", val))
	r := NewReader(strings.NewReader(in))
	v, err := r.ReadValue()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(v.Elems[2].Str); got != val {
		t.Errorf("value length %d, want %d", len(got), len(val))
	}
	if r.Offset() != int64(len(in)) || !bytes.Equal(r.Raw(), []byte(in)) {
		t.Errorf("Offset() = %d, raw length %d, want %d", r.Offset(), len(r.Raw()), len(in))
	}
}

func TestAppendCommand(t *testing.T) {
	got := string(AppendCommand(nil, "REPLCONF", "capa", "eof"))
	want := "*3\r\n$8\r\nREPLCONF\r\n$4\r\ncapa\r\n$3\r\neof\r\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func FuzzReadValue(f *testing.F) {
	for _, s := range []string{
		"+OK\r\n", ":1\r\n", "$3\r\nabc\r\n", "$-1\r\n", "*-1\r\n",
		"*2\r\n$3\r\nGET\r\n$1\r\nk\r\n", "*1\r\n*1\r\n:5\r\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		r := NewReader(bytes.NewReader(in))
		for {
			before := r.Offset()
			_, err := r.ReadValue()
			if err != nil {
				return
			}
			// Raw must be exactly the bytes consumed for this value.
			if int64(len(r.Raw())) != r.Offset()-before {
				t.Fatalf("raw length %d, consumed %d", len(r.Raw()), r.Offset()-before)
			}
			if !bytes.Equal(r.Raw(), in[before:r.Offset()]) {
				t.Fatalf("raw %q does not match input", r.Raw())
			}
		}
	})
}
