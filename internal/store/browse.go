package store

import (
	"encoding/binary"
	"time"

	"github.com/cockroachdb/pebble/v2"

	"github.com/BilalSubhani/chronokey/internal/glob"
)

// KeyInfo describes a key that has history.
type KeyInfo struct {
	DB         int
	Key        string
	LastOffset int64
	LastTime   time.Time
	LastCmd    string
}

// Keys lists keys in db with history whose names match a Redis-style
// pattern, in byte order, starting after the key named after ("" for the
// start). It returns at most limit keys and looks at no more than maxScan
// distinct keys, so a pattern that matches little can't scan forever. more
// reports whether the scan stopped early; continue from the last key
// returned, or from scanned when nothing was returned.
func (s *Store) Keys(db int, pattern, after string, limit, maxScan int) (keys []KeyInfo, scanned string, more bool, err error) {
	dbp := binary.BigEndian.AppendUint32([]byte{prefixIndex}, uint32(db))
	lower := keyPrefix(prefixIndex, db, glob.Prefix(pattern))
	lower = lower[:len(lower)-2] // the literal prefix, not the whole key
	if after != "" {
		if a := prefixEnd(keyPrefix(prefixIndex, db, after)); string(a) > string(lower) {
			lower = a
		}
	}
	upper := prefixEnd(dbp)
	if p := glob.Prefix(pattern); p != "" {
		pe := keyPrefix(prefixIndex, db, p)
		upper = prefixEnd(pe[:len(pe)-2])
	}
	it, err := s.db.NewIter(&pebble.IterOptions{LowerBound: lower, UpperBound: upper})
	if err != nil {
		return nil, "", false, err
	}
	defer it.Close()

	n := 0
	for ok := it.First(); ok; {
		key, kp := keyName(it.Key(), len(dbp))
		n++
		scanned = key
		end := prefixEnd(kp)
		if glob.Match(pattern, key) {
			// The last entry of this key is just before the next key.
			if !it.SeekLT(end) {
				break
			}
			d := decoder{b: it.Value()}
			ki := KeyInfo{DB: db, Key: key, LastOffset: trailingOffset(it.Key())}
			ki.LastTime = time.Unix(0, d.varint())
			d.varint()
			ki.LastCmd = d.str()
			if d.err != nil {
				return nil, "", false, d.err
			}
			keys = append(keys, ki)
			if len(keys) == limit {
				more = true
				break
			}
		}
		if n == maxScan {
			more = true
			break
		}
		ok = it.SeekGE(end)
	}
	if more && len(keys) > 0 && len(keys) == limit {
		// Check whether anything follows, so callers don't page into nothing.
		more = it.SeekGE(prefixEnd(keyPrefix(prefixIndex, db, keys[len(keys)-1].Key)))
	}
	return keys, scanned, more, it.Error()
}

// keyName decodes the escaped key that starts at k[start] in an index key.
// It also returns the full key prefix (table | db | esc(key)).
func keyName(k []byte, start int) (string, []byte) {
	name := make([]byte, 0, len(k)-start-10)
	i := start
	for i+1 < len(k) {
		if k[i] == 0 {
			if k[i+1] == 1 {
				return string(name), k[:i+2]
			}
			name = append(name, 0) // 0x00 0xFF
			i += 2
			continue
		}
		name = append(name, k[i])
		i++
	}
	return string(name), k
}

// OpsAfter returns up to limit ops with offsets greater than after, oldest
// first, without their arguments.
func (s *Store) OpsAfter(after int64, limit int) ([]Op, error) {
	it, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: global(prefixOp, max(after+1, 0)),
		UpperBound: []byte{prefixOp + 1},
	})
	if err != nil {
		return nil, err
	}
	defer it.Close()
	var out []Op
	for ok := it.First(); ok && len(out) < limit; ok = it.Next() {
		op, err := decodeOp(trailingOffset(it.Key()), it.Value(), false)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, it.Error()
}

// OpsBefore returns up to limit ops with offsets less than before, newest
// first, without their arguments. It stops at ops received before since
// (zero means no limit).
func (s *Store) OpsBefore(before int64, since time.Time, limit int) ([]Op, error) {
	it, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte{prefixOp},
		UpperBound: global(prefixOp, max(before, 0)),
	})
	if err != nil {
		return nil, err
	}
	defer it.Close()
	var out []Op
	for ok := it.Last(); ok && len(out) < limit; ok = it.Prev() {
		op, err := decodeOp(trailingOffset(it.Key()), it.Value(), false)
		if err != nil {
			return nil, err
		}
		if !since.IsZero() && op.Time.Before(since) {
			break
		}
		out = append(out, op)
	}
	return out, it.Error()
}
