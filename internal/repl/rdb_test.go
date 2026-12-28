package repl

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
)

const testMark = "0123456789abcdef0123456789abcdef01234567" // 40 bytes

func TestReadRDB(t *testing.T) {
	payload := "REDIS0011" + strings.Repeat("\x00\xffdata", 50000)
	next := "*1\r\n$4\r\nPING\r\n" // first command after the snapshot

	tests := []struct {
		name string
		in   string
	}{
		{"length framing", "$" + strconv.Itoa(len(payload)) + "\r\n" + payload + next},
		{"EOF framing", "$EOF:" + testMark + "\r\n" + payload + testMark + next},
		{"keepalives first", "\n\n\n$EOF:" + testMark + "\r\n" + payload + testMark + next},
		{"empty payload", "$EOF:" + testMark + "\r\n" + testMark + next},
	}
	for _, tt := range tests {
		for _, oneByte := range []bool{false, true} {
			name := tt.name
			var src io.Reader = strings.NewReader(tt.in)
			if oneByte {
				// One byte per read splits the mark across every possible boundary.
				name += "/one byte per read"
				src = iotest.OneByteReader(src)
			}
			t.Run(name, func(t *testing.T) {
				want := payload
				if tt.name == "empty payload" {
					want = ""
				}
				r := NewReader(src)
				var got bytes.Buffer
				n, err := r.ReadRDB(&got)
				if err != nil {
					t.Fatalf("ReadRDB: %v", err)
				}
				if n != int64(len(want)) || got.String() != want {
					t.Fatalf("got %d bytes, want %d", n, len(want))
				}
				if r.Offset() != 0 {
					t.Errorf("Offset() = %d after snapshot, want 0", r.Offset())
				}
				// The command after the snapshot must still be readable.
				if _, err := r.ReadValue(); err != nil {
					t.Fatalf("reading command after snapshot: %v", err)
				}
				if string(r.Raw()) != next {
					t.Errorf("next command = %q, want %q", r.Raw(), next)
				}
			})
		}
	}
}

func TestReadRDBErrors(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want error
	}{
		{"not a bulk", "+OK\r\n", ErrProtocol},
		{"short mark", "$EOF:abc\r\n", ErrProtocol},
		{"negative length", "$-1\r\n", ErrProtocol},
		{"truncated length payload", "$10\r\nabc", io.ErrUnexpectedEOF},
		{"mark never arrives", "$EOF:" + testMark + "\r\nabc", io.ErrUnexpectedEOF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewReader(strings.NewReader(tt.in)).ReadRDB(io.Discard)
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}
