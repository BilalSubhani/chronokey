package repl

import (
	"bytes"
	"fmt"
	"io"
)

// eofMarkLen is the length of the random marker that ends a diskless
// RDB transfer ("$EOF:<40 bytes>\r\n").
const eofMarkLen = 40

// ReadRDB reads the RDB snapshot a primary sends after +FULLRESYNC and
// copies its payload to w. It returns the payload size.
//
// Two framings exist:
//   - "$<len>\r\n" followed by exactly len bytes (disk-based sync).
//   - "$EOF:<mark>\r\n" followed by bytes until <mark> appears again
//     (diskless sync; only sent to replicas that announced "capa eof").
//
// Neither framing ends with CRLF. While the snapshot is being prepared the
// primary sends bare "\n" bytes as keepalives; they are skipped.
//
// Bytes read here are not counted in Offset: the snapshot is not part of
// the replication stream.
func (r *Reader) ReadRDB(w io.Writer) (int64, error) {
	if err := r.skipNewlines(); err != nil {
		return 0, err
	}
	r.raw = r.raw[:0]
	start := r.offset
	line, err := r.readLine()
	r.offset = start
	if err != nil {
		return 0, err
	}
	if len(line) == 0 || line[0] != '$' {
		return 0, fmt.Errorf("%w: expected RDB bulk header, got %q", ErrProtocol, line)
	}
	if mark, ok := bytes.CutPrefix(line[1:], []byte("EOF:")); ok {
		if len(mark) != eofMarkLen {
			return 0, fmt.Errorf("%w: EOF mark is %d bytes, want %d", ErrProtocol, len(mark), eofMarkLen)
		}
		return r.copyUntilMark(w, bytes.Clone(mark))
	}
	n, err := parseInt(line[1:])
	if err != nil {
		return 0, err
	}
	if n < 0 {
		return 0, fmt.Errorf("%w: negative RDB length %d", ErrProtocol, n)
	}
	copied, err := io.CopyN(w, r.br, n)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return copied, err
}

// skipNewlines discards bare '\n' keepalive bytes.
func (r *Reader) skipNewlines() error {
	for {
		b, err := r.br.Peek(1)
		if err != nil {
			return err
		}
		if b[0] != '\n' {
			return nil
		}
		r.br.Discard(1)
	}
}

// copyUntilMark copies bytes to w until mark is found, and consumes the
// mark. It never reads past the mark, so the command stream that follows
// stays in the buffer.
//
// The last len(mark)-1 bytes seen are held back, because they could be the
// start of a mark split across two reads.
func (r *Reader) copyUntilMark(w io.Writer, mark []byte) (int64, error) {
	var (
		held    []byte // bytes seen but not yet written
		written int64
	)
	for {
		// Look at whatever is buffered (at least one byte) without consuming it.
		chunk, err := r.br.Peek(max(1, r.br.Buffered()))
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return written, err
		}
		window := append(held, chunk...)

		if i := bytes.Index(window, mark); i >= 0 {
			n, err := w.Write(window[:i])
			written += int64(n)
			if err != nil {
				return written, err
			}
			// Consume the chunk only up to the end of the mark.
			r.br.Discard(i + len(mark) - len(held))
			return written, nil
		}

		keep := min(len(window), len(mark)-1)
		n, err := w.Write(window[:len(window)-keep])
		written += int64(n)
		if err != nil {
			return written, err
		}
		held = append(held[:0:0], window[len(window)-keep:]...)
		r.br.Discard(len(chunk))
	}
}
