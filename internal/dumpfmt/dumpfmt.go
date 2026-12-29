// Package dumpfmt converts DUMP payloads to an older RDB version, so a
// value DUMPed from a newer server (the shadow, Valkey 8.1) can be
// RESTOREd on an older primary (Redis 6.x or 7.0).
//
// A payload is: one type byte, the value, the RDB version (two bytes,
// little endian) and a CRC-64 (Jones) over everything before it. A server
// refuses payloads with a version above its own. Most types are written
// the same way in every version, so only the type bytes added after the
// target version are rewritten, into the plain encodings every version
// reads:
//
//	RDB 11 (Redis 7.2, Valkey 7.2+): set listpack, stream v3
//	RDB 10 (Redis 7.0):              hash/zset listpack, quicklist 2, stream v2
//	RDB 9  (Redis 5 and 6):          the target floor
package dumpfmt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
)

// RDB types (rdb.h). Only the ones this package reads or writes.
const (
	typeString        = 0
	typeList          = 1
	typeSet           = 2
	typeZSet          = 3
	typeHash          = 4
	typeZSet2         = 5
	typeModule        = 6
	typeModule2       = 7
	typeSetIntset     = 11
	typeZSetZiplist   = 12
	typeHashZiplist   = 13
	typeListQuicklist = 14
	typeStream        = 15
	typeHashListpack  = 16
	typeZSetListpack  = 17
	typeQuicklist2    = 18
	typeStream2       = 19
	typeSetListpack   = 20
	typeStream3       = 21
	// Redis 8.x (seen from 8.12, RDB 17): type 21 plus one field at the
	// end of each consumer group and five at the end of the stream (two
	// settings, then three counts).
	typeStreamRedis8 = 27
)

// Oldest is the oldest RDB version Downgrade writes.
const Oldest = 9

// ErrUnsupported is wrapped by errors for payloads that can't be written
// in the target version (a module type, or a type newer than this
// package knows).
var ErrUnsupported = errors.New("can't convert this value")

// Version reads the RDB version from a payload's trailer, or -1 if the
// payload is too short to have one.
func Version(dump []byte) int {
	if len(dump) < 11 {
		return -1
	}
	return int(binary.LittleEndian.Uint16(dump[len(dump)-10:]))
}

// Downgrade returns dump rewritten for RDB version target (Oldest or
// later). A payload already at or below target is returned unchanged.
func Downgrade(dump []byte, target int) ([]byte, error) {
	v := Version(dump)
	if v < 0 {
		return nil, errors.New("not a DUMP payload")
	}
	if v <= target {
		return dump, nil
	}
	if target < Oldest {
		return nil, fmt.Errorf("%w: RDB version %d is older than %d", ErrUnsupported, target, Oldest)
	}
	body := dump[:len(dump)-10]
	// The CRC covers type, value and version. Zero means the server ran
	// with checksums off.
	if c := binary.LittleEndian.Uint64(dump[len(dump)-8:]); c != 0 && c != crc64(dump[:len(dump)-8]) {
		return nil, errors.New("DUMP payload checksum mismatch")
	}
	r := &reader{b: body[1:]}
	w := &writer{}
	if err := convert(body[0], r, w, target); err != nil {
		return nil, err
	}
	if r.err != nil {
		return nil, fmt.Errorf("reading the value: %w", r.err)
	}
	if len(r.b) != 0 {
		return nil, fmt.Errorf("reading the value: %d bytes left over", len(r.b))
	}
	out := w.b
	out = binary.LittleEndian.AppendUint16(out, uint16(target))
	return binary.LittleEndian.AppendUint64(out, crc64(out)), nil
}

// convert reads one value of type t from r and writes its type byte and
// value to w, in a form RDB version target can load.
func convert(t byte, r *reader, w *writer, target int) error {
	switch t {
	case typeString, typeList, typeSet, typeZSet, typeHash, typeZSet2,
		typeSetIntset, typeZSetZiplist, typeHashZiplist, typeListQuicklist:
		// Written the same way in every version from 9 on.
		w.byte(t)
		w.raw(r.rest())
	case typeHashListpack, typeZSetListpack, typeQuicklist2:
		if target >= 10 {
			w.byte(t)
			w.raw(r.rest())
			return nil
		}
		return plainFromListpacks(t, r, w)
	case typeSetListpack:
		if target >= 11 {
			w.byte(t)
			w.raw(r.rest())
			return nil
		}
		elems, err := listpackStrings(r.str())
		if err != nil {
			return err
		}
		w.byte(typeSet)
		w.strings(elems)
	case typeStream, typeStream2, typeStream3, typeStreamRedis8:
		return convertStream(t, r, w, target)
	case typeModule, typeModule2:
		return fmt.Errorf("%w: module types are written by the module itself", ErrUnsupported)
	default:
		return fmt.Errorf("%w: RDB type %d", ErrUnsupported, t)
	}
	return nil
}

// plainFromListpacks rewrites a hash, zset or list stored as listpacks
// into the plain encoding RDB 9 reads.
func plainFromListpacks(t byte, r *reader, w *writer) error {
	switch t {
	case typeHashListpack:
		elems, err := listpackStrings(r.str())
		if err != nil {
			return err
		}
		if len(elems)%2 != 0 {
			return errors.New("hash listpack with an odd number of entries")
		}
		w.byte(typeHash)
		w.len(uint64(len(elems) / 2))
		for _, e := range elems {
			w.str(e)
		}
	case typeZSetListpack:
		elems, err := listpackStrings(r.str())
		if err != nil {
			return err
		}
		if len(elems)%2 != 0 {
			return errors.New("zset listpack with an odd number of entries")
		}
		w.byte(typeZSet2)
		w.len(uint64(len(elems) / 2))
		for i := 0; i < len(elems); i += 2 {
			score, err := strconv.ParseFloat(string(elems[i+1]), 64)
			if err != nil {
				return fmt.Errorf("zset score %q: %w", elems[i+1], err)
			}
			w.str(elems[i])
			w.double(score)
		}
	case typeQuicklist2:
		nodes := r.count()
		var elems [][]byte
		for range nodes {
			if r.err != nil {
				break
			}
			switch container := r.len(); container {
			case 1: // plain: one big element
				elems = append(elems, r.str())
			case 2: // packed: a listpack
				e, err := listpackStrings(r.str())
				if err != nil {
					return err
				}
				elems = append(elems, e...)
			default:
				return fmt.Errorf("quicklist node container %d", container)
			}
		}
		w.byte(typeList)
		w.strings(elems)
	}
	return nil
}

// convertStream copies a stream, dropping the fields its target version
// doesn't have. The entries themselves are listpacks in every version and
// are copied as they are.
//
//	v2 (RDB 10) adds: first ID, max deleted ID, entries added, and each
//	                  group's entries read
//	v3 (RDB 11) adds: each consumer's active time
//	v4 (Redis 8.x, type 27) adds: a field after each group's consumers and
//	                  five at the end; converted only while the counts
//	                  among them are zero, which is all this package can
//	                  check (their layout otherwise isn't known here)
func convertStream(t byte, r *reader, w *writer, target int) error {
	from := map[byte]int{typeStream: 1, typeStream2: 2, typeStream3: 3, typeStreamRedis8: 4}[t]
	to := 1
	if target >= 10 {
		to = 2
	}
	if target >= 11 {
		to = 3
	}
	to = min(to, from)
	w.byte(map[int]byte{1: typeStream, 2: typeStream2, 3: typeStream3}[to])

	nodes := r.countRaw(w)
	for range nodes {
		r.strRaw(w) // master ID
		r.strRaw(w) // listpack
	}
	r.lenRaw(w) // number of entries
	r.lenRaw(w) // last ID ms
	r.lenRaw(w) // last ID seq
	if from >= 2 {
		keep := to >= 2
		for range 5 { // first ID ms/seq, max deleted ID ms/seq, entries added
			if keep {
				r.lenRaw(w)
			} else {
				r.len()
			}
		}
	}
	groups := r.countRaw(w)
	for range groups {
		if r.err != nil {
			break
		}
		r.strRaw(w) // name
		r.lenRaw(w) // last ID ms
		r.lenRaw(w) // last ID seq
		if from >= 2 {
			if to >= 2 {
				r.lenRaw(w) // entries read
			} else {
				r.len()
			}
		}
		pel := r.countRaw(w)
		for range pel {
			w.raw(r.n(16)) // entry ID
			w.raw(r.n(8))  // delivery time
			r.lenRaw(w)    // delivery count
		}
		consumers := r.countRaw(w)
		for range consumers {
			if r.err != nil {
				break
			}
			r.strRaw(w)    // name
			w.raw(r.n(8))  // seen time
			if from >= 3 { // active time
				if to >= 3 {
					w.raw(r.n(8))
				} else {
					r.n(8)
				}
			}
			own := r.countRaw(w)
			for range own {
				w.raw(r.n(16)) // entry ID
			}
		}
		if from >= 4 && r.len() != 0 && r.err == nil {
			return fmt.Errorf("%w: a Redis 8 stream group with data this package can't read", ErrUnsupported)
		}
	}
	if from >= 4 {
		r.len() // two stream settings, dropped
		r.len()
		for range 3 {
			if r.len() != 0 && r.err == nil {
				return fmt.Errorf("%w: a Redis 8 stream with data this package can't read", ErrUnsupported)
			}
		}
	}
	return r.err
}
