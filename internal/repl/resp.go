package repl

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// Kind is the type of a RESP2 value.
type Kind byte

const (
	SimpleString Kind = '+'
	Error        Kind = '-'
	Integer      Kind = ':'
	BulkString   Kind = '$'
	Array        Kind = '*'
)

// Limits that stop a broken or hostile stream from using unbounded memory.
// MaxBulkLen matches the server default proto-max-bulk-len (512 MB).
const (
	MaxBulkLen  = 512 << 20
	MaxArrayLen = 1 << 24
	MaxDepth    = 32
	maxLineLen  = 64 << 10
)

// ErrProtocol is wrapped by every error caused by malformed input.
var ErrProtocol = errors.New("resp: protocol error")

// Value is one decoded RESP2 value.
type Value struct {
	Kind  Kind
	Str   []byte  // SimpleString, Error, BulkString
	Int   int64   // Integer
	Elems []Value // Array
	Null  bool    // null bulk string ($-1) or null array (*-1)
}

// Reader decodes RESP2 values. It counts every byte it consumes, which is
// what the replication offset measures, and keeps the raw bytes of the last
// value so they can be forwarded unchanged.
type Reader struct {
	br     *bufio.Reader
	offset int64
	raw    []byte
}

// NewReader returns a Reader reading from r.
func NewReader(r io.Reader) *Reader {
	return &Reader{br: bufio.NewReaderSize(r, 64<<10)}
}

// Offset returns the total number of bytes consumed so far.
func (r *Reader) Offset() int64 { return r.offset }

// Raw returns the exact bytes of the value last returned by ReadValue.
// The slice is only valid until the next call to ReadValue.
func (r *Reader) Raw() []byte { return r.raw }

// ReadValue reads one complete value.
func (r *Reader) ReadValue() (Value, error) {
	r.raw = r.raw[:0]
	v, err := r.readValue(0)
	if err == io.EOF && len(r.raw) > 0 {
		err = io.ErrUnexpectedEOF
	}
	return v, err
}

func (r *Reader) readValue(depth int) (Value, error) {
	line, err := r.readLine()
	if err != nil {
		return Value{}, err
	}
	if len(line) == 0 {
		return Value{}, fmt.Errorf("%w: empty line", ErrProtocol)
	}
	kind, body := Kind(line[0]), line[1:]

	switch kind {
	case SimpleString, Error:
		return Value{Kind: kind, Str: bytes.Clone(body)}, nil

	case Integer:
		n, err := parseInt(body)
		if err != nil {
			return Value{}, err
		}
		return Value{Kind: Integer, Int: n}, nil

	case BulkString:
		n, err := parseLen(body, MaxBulkLen)
		if err != nil || n < 0 {
			return Value{Kind: BulkString, Null: n < 0}, err
		}
		buf := make([]byte, n+2)
		if err := r.readFull(buf); err != nil {
			return Value{}, err
		}
		if buf[n] != '\r' || buf[n+1] != '\n' {
			return Value{}, fmt.Errorf("%w: bulk string not terminated by CRLF", ErrProtocol)
		}
		return Value{Kind: BulkString, Str: buf[:n]}, nil

	case Array:
		if depth >= MaxDepth {
			return Value{}, fmt.Errorf("%w: arrays nested deeper than %d", ErrProtocol, MaxDepth)
		}
		n, err := parseLen(body, MaxArrayLen)
		if err != nil || n < 0 {
			return Value{Kind: Array, Null: n < 0}, err
		}
		// Don't trust n for the allocation; grow as elements arrive.
		elems := make([]Value, 0, min(n, 64))
		for range n {
			e, err := r.readValue(depth + 1)
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			if err != nil {
				return Value{}, err
			}
			elems = append(elems, e)
		}
		return Value{Kind: Array, Elems: elems}, nil
	}
	return Value{}, fmt.Errorf("%w: unknown type byte %q", ErrProtocol, line[0])
}

// readLine reads up to CRLF and returns the line without it.
func (r *Reader) readLine() ([]byte, error) {
	start := len(r.raw)
	for {
		chunk, err := r.br.ReadSlice('\n')
		r.raw = append(r.raw, chunk...)
		r.offset += int64(len(chunk))
		if len(r.raw)-start > maxLineLen {
			return nil, fmt.Errorf("%w: line longer than %d bytes", ErrProtocol, maxLineLen)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			if err == io.EOF && len(r.raw) > start {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		break
	}
	line := r.raw[start:]
	if len(line) < 2 || line[len(line)-2] != '\r' {
		return nil, fmt.Errorf("%w: line not terminated by CRLF", ErrProtocol)
	}
	return line[:len(line)-2], nil
}

func (r *Reader) readFull(buf []byte) error {
	n, err := io.ReadFull(r.br, buf)
	r.raw = append(r.raw, buf[:n]...)
	r.offset += int64(n)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return err
}

func parseInt(b []byte) (int64, error) {
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: bad integer %q", ErrProtocol, b)
	}
	return n, nil
}

// parseLen parses a bulk or array length. -1 means null; other negative
// values and values above limit are errors.
func parseLen(b []byte, limit int) (int, error) {
	n, err := parseInt(b)
	if err != nil {
		return 0, err
	}
	if n < -1 || n > int64(limit) {
		return 0, fmt.Errorf("%w: length %d out of range", ErrProtocol, n)
	}
	return int(n), nil
}

// AppendCommand appends args encoded as a RESP array of bulk strings,
// the form every client command and replicated write takes.
func AppendCommand(dst []byte, args ...string) []byte {
	dst = append(dst, '*')
	dst = strconv.AppendInt(dst, int64(len(args)), 10)
	dst = append(dst, '\r', '\n')
	for _, a := range args {
		dst = append(dst, '$')
		dst = strconv.AppendInt(dst, int64(len(a)), 10)
		dst = append(dst, '\r', '\n')
		dst = append(dst, a...)
		dst = append(dst, '\r', '\n')
	}
	return dst
}

// Buffered returns the number of bytes already received but not yet read.
// Zero means the next read would wait for the network, which makes it a
// good moment to flush anything batched for forwarding.
func (r *Reader) Buffered() int { return r.br.Buffered() }
