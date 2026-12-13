package store

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Key layout. Every Pebble key starts with a one-byte table prefix.
//
//	g | offset                      -> Op (with full command arguments)
//	k | db | esc(key) | offset      -> index entry (time, command name, flags)
//	c | db | esc(key) | offset      -> Checkpoint (DUMP payload and expiry)
//	b | offset                      -> Barrier
//	t | time | offset               -> nothing (time -> offset lookup)
//
// Integers are big-endian so that byte order equals numeric order, which
// makes range scans by offset or time work. Keys are escaped so that one key
// can never be a prefix of another (see escapeKey).
const (
	prefixOp         = 'g'
	prefixIndex      = 'k'
	prefixCheckpoint = 'c'
	prefixBarrier    = 'b'
	prefixTime       = 't'
)

// escapeKey makes a key safe to embed before other fields: 0x00 becomes
// 0x00 0xFF and the key ends with 0x00 0x01. Byte order is preserved and no
// escaped key is a prefix of another, so "a" and "a\x00b" never mix in scans.
func escapeKey(dst []byte, key string) []byte {
	for i := 0; i < len(key); i++ {
		if key[i] == 0 {
			dst = append(dst, 0, 0xFF)
		} else {
			dst = append(dst, key[i])
		}
	}
	return append(dst, 0, 1)
}

func appendU64(dst []byte, v uint64) []byte { return binary.BigEndian.AppendUint64(dst, v) }

// keyPrefix returns prefix | db | esc(key), shared by every entry of one key.
func keyPrefix(prefix byte, db int, key string) []byte {
	b := make([]byte, 0, 1+4+len(key)+2+8)
	b = append(b, prefix)
	b = binary.BigEndian.AppendUint32(b, uint32(db))
	return escapeKey(b, key)
}

func perKey(prefix byte, db int, key string, offset int64) []byte {
	return appendU64(keyPrefix(prefix, db, key), uint64(offset))
}

func global(prefix byte, offset int64) []byte {
	return appendU64([]byte{prefix}, uint64(offset))
}

func timeKey(nanos, offset int64) []byte {
	return appendU64(appendU64([]byte{prefixTime}, uint64(nanos)), uint64(offset))
}

// trailingOffset reads the offset at the end of a per-key or global key.
func trailingOffset(k []byte) int64 {
	return int64(binary.BigEndian.Uint64(k[len(k)-8:]))
}

// prefixEnd returns the smallest key greater than every key with prefix p.
func prefixEnd(p []byte) []byte {
	end := append([]byte(nil), p...)
	for i := len(end) - 1; i >= 0; i-- {
		if end[i] < 0xFF {
			end[i]++
			return end[:i+1]
		}
	}
	return nil // p is all 0xFF: no upper bound
}

// Values are encoded with varints and length-prefixed byte strings.

type encoder struct{ b []byte }

func (e *encoder) varint(v int64)   { e.b = binary.AppendVarint(e.b, v) }
func (e *encoder) uvarint(v uint64) { e.b = binary.AppendUvarint(e.b, v) }
func (e *encoder) bytes(p []byte)   { e.uvarint(uint64(len(p))); e.b = append(e.b, p...) }
func (e *encoder) str(s string)     { e.uvarint(uint64(len(s))); e.b = append(e.b, s...) }

var errCorrupt = errors.New("store: corrupt value")

type decoder struct {
	b   []byte
	err error
}

func (d *decoder) varint() int64 {
	if d.err != nil {
		return 0
	}
	v, n := binary.Varint(d.b)
	if n <= 0 {
		d.err = errCorrupt
		return 0
	}
	d.b = d.b[n:]
	return v
}

func (d *decoder) uvarint() uint64 {
	if d.err != nil {
		return 0
	}
	v, n := binary.Uvarint(d.b)
	if n <= 0 {
		d.err = errCorrupt
		return 0
	}
	d.b = d.b[n:]
	return v
}

func (d *decoder) bytes() []byte {
	n := d.uvarint()
	if d.err != nil {
		return nil
	}
	if n > uint64(len(d.b)) {
		d.err = errCorrupt
		return nil
	}
	p := append([]byte(nil), d.b[:n]...) // copy: Pebble reuses its buffers
	d.b = d.b[n:]
	return p
}

func (d *decoder) str() string { return string(d.bytes()) }

func (d *decoder) done(what string) error {
	if d.err == nil && len(d.b) != 0 {
		d.err = errCorrupt
	}
	if d.err != nil {
		return fmt.Errorf("decoding %s: %w", what, d.err)
	}
	return nil
}
