package dumpfmt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
)

// reader reads RDB encodings from a payload. The first error sticks:
// later reads return zero values, and callers check err once at the end.
type reader struct {
	b   []byte
	err error
}

var errShort = errors.New("payload ends early")

func (r *reader) fail(err error) {
	if r.err == nil {
		r.err = err
	}
	r.b = nil
}

// n returns the next k bytes.
func (r *reader) n(k int) []byte {
	if r.err != nil {
		return nil
	}
	if k < 0 || k > len(r.b) {
		r.fail(errShort)
		return nil
	}
	out := r.b[:k]
	r.b = r.b[k:]
	return out
}

func (r *reader) rest() []byte {
	out := r.b
	r.b = nil
	return out
}

// lenEnc reads a length. special is true for the 11xxxxxx forms, which
// only appear in front of strings (integer or LZF encoded).
func (r *reader) lenEnc() (v uint64, special bool) {
	b := r.n(1)
	if b == nil {
		return 0, false
	}
	switch b[0] >> 6 {
	case 0:
		return uint64(b[0] & 0x3f), false
	case 1:
		c := r.n(1)
		if c == nil {
			return 0, false
		}
		return uint64(b[0]&0x3f)<<8 | uint64(c[0]), false
	case 2:
		switch b[0] {
		case 0x80:
			if c := r.n(4); c != nil {
				return uint64(binary.BigEndian.Uint32(c)), false
			}
		case 0x81:
			if c := r.n(8); c != nil {
				return binary.BigEndian.Uint64(c), false
			}
		default:
			r.fail(fmt.Errorf("unknown length encoding %#x", b[0]))
		}
		return 0, false
	default:
		return uint64(b[0] & 0x3f), true
	}
}

// len reads a plain length.
func (r *reader) len() uint64 {
	v, special := r.lenEnc()
	if special {
		r.fail(errors.New("string encoding where a length belongs"))
		return 0
	}
	return v
}

// count reads a number of items that follow. Each takes at least a
// byte, so a count above the bytes left is corrupt (and would make the
// caller loop for nothing).
func (r *reader) count() uint64 {
	v := r.len()
	if v > uint64(len(r.b)) {
		r.fail(errShort)
		return 0
	}
	return v
}

// countRaw is count, copying its bytes to w.
func (r *reader) countRaw(w *writer) uint64 {
	start := r.b
	v := r.count()
	if r.err == nil {
		w.raw(start[:len(start)-len(r.b)])
	}
	return v
}

// lenRaw reads a plain length and copies its bytes to w as they are.
func (r *reader) lenRaw(w *writer) uint64 {
	start := r.b
	v := r.len()
	if r.err == nil {
		w.raw(start[:len(start)-len(r.b)])
	}
	return v
}

// str reads a string in any of its encodings and returns its bytes.
func (r *reader) str() []byte {
	v, special := r.lenEnc()
	if r.err != nil {
		return nil
	}
	if !special {
		if v > uint64(len(r.b)) {
			r.fail(errShort)
			return nil
		}
		return r.n(int(v))
	}
	switch v {
	case 0:
		if b := r.n(1); b != nil {
			return strconv.AppendInt(nil, int64(int8(b[0])), 10)
		}
	case 1:
		if b := r.n(2); b != nil {
			return strconv.AppendInt(nil, int64(int16(binary.LittleEndian.Uint16(b))), 10)
		}
	case 2:
		if b := r.n(4); b != nil {
			return strconv.AppendInt(nil, int64(int32(binary.LittleEndian.Uint32(b))), 10)
		}
	case 3:
		clen, ulen := r.len(), r.len()
		if r.err != nil || clen > uint64(len(r.b)) || ulen > 1<<32 {
			r.fail(errShort)
			return nil
		}
		out, err := lzfDecompress(r.n(int(clen)), int(ulen))
		if err != nil {
			r.fail(err)
			return nil
		}
		return out
	default:
		r.fail(fmt.Errorf("unknown string encoding %d", v))
	}
	return nil
}

// strRaw reads a string and copies its encoded bytes to w unchanged.
func (r *reader) strRaw(w *writer) {
	start := r.b
	r.str()
	if r.err == nil {
		w.raw(start[:len(start)-len(r.b)])
	}
}

// writer builds a payload.
type writer struct{ b []byte }

func (w *writer) raw(p []byte) { w.b = append(w.b, p...) }
func (w *writer) byte(c byte)  { w.b = append(w.b, c) }

func (w *writer) len(v uint64) {
	switch {
	case v < 1<<6:
		w.b = append(w.b, byte(v))
	case v < 1<<14:
		w.b = append(w.b, byte(v>>8)|0x40, byte(v))
	case v <= math.MaxUint32:
		w.b = append(w.b, 0x80)
		w.b = binary.BigEndian.AppendUint32(w.b, uint32(v))
	default:
		w.b = append(w.b, 0x81)
		w.b = binary.BigEndian.AppendUint64(w.b, v)
	}
}

// str writes a string uncompressed, which every version reads.
func (w *writer) str(s []byte) {
	w.len(uint64(len(s)))
	w.raw(s)
}

func (w *writer) strings(elems [][]byte) {
	w.len(uint64(len(elems)))
	for _, e := range elems {
		w.str(e)
	}
}

// double writes a binary double (ZSET_2 scores), little endian.
func (w *writer) double(f float64) {
	w.b = binary.LittleEndian.AppendUint64(w.b, math.Float64bits(f))
}

// listpackStrings returns a listpack's entries as strings; integers come
// back in decimal, as the server would return them.
func listpackStrings(lp []byte) ([][]byte, error) {
	if len(lp) < 7 {
		return nil, errors.New("listpack too short")
	}
	if int(binary.LittleEndian.Uint32(lp)) != len(lp) {
		return nil, errors.New("listpack size doesn't match")
	}
	p := lp[6:]
	var out [][]byte
	for {
		if len(p) == 0 {
			return nil, errors.New("listpack without an end marker")
		}
		b := p[0]
		if b == 0xff {
			if len(p) != 1 {
				return nil, errors.New("bytes after the listpack end")
			}
			return out, nil
		}
		var hdr, size int
		var val []byte
		var num int64
		isNum := true
		switch {
		case b&0x80 == 0: // 7-bit unsigned
			hdr, num = 1, int64(b&0x7f)
		case b&0xc0 == 0x80: // 6-bit length string
			hdr, size, isNum = 1, int(b&0x3f), false
		case b&0xe0 == 0xc0: // 13-bit signed
			if len(p) < 2 {
				return nil, errShort
			}
			hdr, num = 2, int64(b&0x1f)<<8|int64(p[1])
			if num >= 1<<12 {
				num -= 1 << 13
			}
		case b&0xf0 == 0xe0: // 12-bit length string
			if len(p) < 2 {
				return nil, errShort
			}
			hdr, size, isNum = 2, int(b&0x0f)<<8|int(p[1]), false
		case b == 0xf0: // 32-bit length string
			if len(p) < 5 {
				return nil, errShort
			}
			hdr, size, isNum = 5, int(binary.LittleEndian.Uint32(p[1:])), false
		case b == 0xf1:
			if len(p) < 3 {
				return nil, errShort
			}
			hdr, num = 3, int64(int16(binary.LittleEndian.Uint16(p[1:])))
		case b == 0xf2:
			if len(p) < 4 {
				return nil, errShort
			}
			hdr, num = 4, int64(int32(uint32(p[1])<<8|uint32(p[2])<<16|uint32(p[3])<<24)>>8)
		case b == 0xf3:
			if len(p) < 5 {
				return nil, errShort
			}
			hdr, num = 5, int64(int32(binary.LittleEndian.Uint32(p[1:])))
		case b == 0xf4:
			if len(p) < 9 {
				return nil, errShort
			}
			hdr, num = 9, int64(binary.LittleEndian.Uint64(p[1:]))
		default:
			return nil, fmt.Errorf("unknown listpack encoding %#x", b)
		}
		entry := hdr + size
		if size < 0 || entry > len(p) {
			return nil, errShort
		}
		if isNum {
			val = strconv.AppendInt(nil, num, 10)
		} else {
			val = p[hdr:entry]
		}
		out = append(out, val)
		back := backlenSize(entry)
		if entry+back > len(p) {
			return nil, errShort
		}
		p = p[entry+back:]
	}
}

// backlenSize is the size of the back-length that follows an entry of
// entry bytes (encoding plus data).
func backlenSize(entry int) int {
	switch {
	case entry < 128:
		return 1
	case entry < 16384:
		return 2
	case entry < 2097152:
		return 3
	case entry < 268435456:
		return 4
	}
	return 5
}

// lzfDecompress expands LZF data (liblzf, as the server writes it).
func lzfDecompress(in []byte, size int) ([]byte, error) {
	out := make([]byte, 0, size)
	for i := 0; i < len(in); {
		ctrl := int(in[i])
		i++
		if ctrl < 32 { // literal run of ctrl+1 bytes
			n := ctrl + 1
			if i+n > len(in) || len(out)+n > size {
				return nil, errors.New("bad LZF literal")
			}
			out = append(out, in[i:i+n]...)
			i += n
			continue
		}
		n := ctrl >> 5 // back reference
		if n == 7 {
			if i >= len(in) {
				return nil, errors.New("bad LZF length")
			}
			n += int(in[i])
			i++
		}
		if i >= len(in) {
			return nil, errors.New("bad LZF reference")
		}
		ref := len(out) - (ctrl&0x1f)<<8 - int(in[i]) - 1
		i++
		n += 2
		if ref < 0 || len(out)+n > size {
			return nil, errors.New("bad LZF reference")
		}
		for k := range n { // may overlap what it's writing
			out = append(out, out[ref+k])
		}
	}
	if len(out) != size {
		return nil, errors.New("LZF data is the wrong size")
	}
	return out, nil
}

// crc64 is the server's CRC-64 (Jones polynomial, reflected, no initial
// or final XOR), which Go's hash/crc64 can't express.
func crc64(p []byte) uint64 {
	var c uint64
	for _, b := range p {
		c = crcTable[byte(c)^b] ^ c>>8
	}
	return c
}

var crcTable = func() (t [256]uint64) {
	const poly = 0x95ac9329ac4bc9b5 // 0xad93d23594c935a9, reflected
	for i := range t {
		c := uint64(i)
		for range 8 {
			if c&1 == 1 {
				c = c>>1 ^ poly
			} else {
				c >>= 1
			}
		}
		t[i] = c
	}
	return t
}()
