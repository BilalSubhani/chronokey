package store

import (
	"encoding/binary"
	"errors"

	"github.com/cockroachdb/pebble/v2"
)

// Retention support: deleting old history while keeping later moments
// rebuildable. See docs/decisions/0021-retention.md.

const prefixMeta = 'm'

var metaTrimmed = []byte{prefixMeta, 't'}

// KeyRef names a key with history.
type KeyRef struct {
	DB  int
	Key string
}

// NextKeys lists up to limit keys with history, in every database, after
// the cursor ("" for the start). It returns the cursor for the next call,
// or "" when there are no more.
func (s *Store) NextKeys(cursor string, limit int) ([]KeyRef, string, error) {
	lower := []byte{prefixIndex}
	if cursor != "" {
		lower = prefixEnd([]byte(cursor))
	}
	it, err := s.db.NewIter(&pebble.IterOptions{LowerBound: lower, UpperBound: []byte{prefixIndex + 1}})
	if err != nil {
		return nil, "", err
	}
	defer it.Close()
	var out []KeyRef
	var last []byte
	for ok := it.First(); ok && len(out) < limit; {
		k := it.Key()
		name, kp := keyName(k, 5)
		out = append(out, KeyRef{DB: int(binary.BigEndian.Uint32(k[1:5])), Key: name})
		last = append(last[:0], kp...)
		ok = it.SeekGE(prefixEnd(kp))
	}
	if err := it.Error(); err != nil {
		return nil, "", err
	}
	if len(out) < limit {
		return out, "", nil
	}
	return out, string(last), nil
}

// TrimResult says what TrimKey did.
type TrimResult struct {
	FirstKept int64 // lowest offset of the key still stored; -1 if none
	Deleted   bool  // the whole key's history was removed
	Removed   int   // changes removed
}

// NewTrimBatch returns a batch for TrimKey: reads through it see its own
// pending deletes.
func (s *Store) NewTrimBatch() *Batch { return &Batch{s: s, b: s.db.NewIndexedBatch()} }

// TrimKey removes a key's history from before cutoff, adding the deletes
// to b (from NewTrimBatch):
//
//   - No change at or after cutoff: the whole key goes.
//   - Otherwise everything up to the last checkpoint before the first
//     change at or after cutoff goes. That checkpoint and the few changes
//     after it stay, so every moment from cutoff on still rebuilds.
//
// An op is deleted with the last index entry that refers to it. cutoff <= 0
// removes nothing.
func (s *Store) TrimKey(b *Batch, db int, key string, cutoff int64) (TrimResult, error) {
	ip, cp := keyPrefix(prefixIndex, db, key), keyPrefix(prefixCheckpoint, db, key)
	firstIdx, err := firstOffset(b, ip, 0)
	if err != nil {
		return TrimResult{}, err
	}
	firstCp, err := firstOffset(b, cp, 0)
	if err != nil {
		return TrimResult{}, err
	}
	first := firstIdx
	if first < 0 || (firstCp >= 0 && firstCp < first) {
		first = firstCp
	}
	res := TrimResult{FirstKept: first}
	if first < 0 || cutoff <= 0 || first >= cutoff {
		return res, nil
	}

	e1, err := firstOffset(b, ip, cutoff)
	if err != nil {
		return res, err
	}
	var idxUpTo, cpBelow int64 // delete index entries <= idxUpTo, checkpoints < cpBelow
	switch {
	case e1 < 0:
		idxUpTo, cpBelow = 1<<62, 1<<62
		res.FirstKept, res.Deleted = -1, true
	default:
		base, err := lastOffsetBelow(b, cp, e1)
		if err != nil {
			return res, err
		}
		if base < 0 {
			// No checkpoint before the first kept change: those moments can't
			// be rebuilt anyway. Keep from cutoff.
			idxUpTo, cpBelow, res.FirstKept = cutoff-1, cutoff, e1
		} else {
			idxUpTo, cpBelow, res.FirstKept = base, base, base
		}
	}

	// Index entries, one by one: each may release its op.
	it, err := b.b.NewIter(&pebble.IterOptions{LowerBound: ip, UpperBound: perKey(prefixIndex, db, key, idxUpTo+1)})
	if err != nil {
		return res, err
	}
	type entry struct {
		off  int64
		time int64
	}
	var gone []entry
	for ok := it.First(); ok; ok = it.Next() {
		d := decoder{b: it.Value()}
		gone = append(gone, entry{trailingOffset(it.Key()), d.varint()})
	}
	if err := it.Close(); err != nil {
		return res, err
	}
	for _, e := range gone {
		if err := b.b.Delete(perKey(prefixIndex, db, key, e.off), nil); err != nil {
			return res, err
		}
		if err := releaseOp(b, e.off, e.time); err != nil {
			return res, err
		}
	}
	res.Removed = len(gone)
	cpEnd := perKey(prefixCheckpoint, db, key, cpBelow)
	if res.Deleted {
		cpEnd = prefixEnd(cp)
	}
	return res, b.b.DeleteRange(cp, cpEnd, nil)
}

// releaseOp deletes the op at off (and its time index entry) unless another
// key's index entry still refers to it.
func releaseOp(b *Batch, off, nanos int64) error {
	v, closer, err := b.b.Get(global(prefixOp, off))
	if errors.Is(err, pebble.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	op, err := decodeOp(off, v, false)
	closer.Close()
	if err != nil {
		return err
	}
	for _, k := range op.Keys {
		_, closer, err := b.b.Get(perKey(prefixIndex, op.DB, k, off))
		if err == nil {
			closer.Close()
			return nil // still referenced
		}
		if !errors.Is(err, pebble.ErrNotFound) {
			return err
		}
	}
	if err := b.b.Delete(global(prefixOp, off), nil); err != nil {
		return err
	}
	return b.b.Delete(timeKey(nanos, off), nil)
}

// firstOffset returns the lowest offset >= from among entries with prefix
// p (per-key tables), or -1.
func firstOffset(b *Batch, p []byte, from int64) (int64, error) {
	it, err := b.b.NewIter(&pebble.IterOptions{
		LowerBound: appendU64(append([]byte(nil), p...), uint64(max(from, 0))),
		UpperBound: prefixEnd(p),
	})
	if err != nil {
		return 0, err
	}
	defer it.Close()
	if !it.First() {
		return -1, it.Error()
	}
	return trailingOffset(it.Key()), nil
}

// lastOffsetBelow returns the highest offset < below among entries with
// prefix p, or -1.
func lastOffsetBelow(b *Batch, p []byte, below int64) (int64, error) {
	it, err := b.b.NewIter(&pebble.IterOptions{
		LowerBound: p,
		UpperBound: appendU64(append([]byte(nil), p...), uint64(max(below, 0))),
	})
	if err != nil {
		return 0, err
	}
	defer it.Close()
	if !it.Last() {
		return -1, it.Error()
	}
	return trailingOffset(it.Key()), nil
}

// TrimBelow deletes ops, barriers and time index entries below offset
// pos: after a full pass of TrimKey, no key's kept history reaches below
// the lowest FirstKept.
func (s *Store) TrimBelow(pos int64) error {
	if pos <= 0 {
		return nil
	}
	b := s.db.NewBatch()
	defer b.Close()
	for _, p := range []byte{prefixOp, prefixBarrier} {
		if err := b.DeleteRange(global(p, 0), global(p, pos), nil); err != nil {
			return err
		}
	}
	// The time index is ordered by time; its offsets grow with it.
	it, err := s.db.NewIter(&pebble.IterOptions{LowerBound: []byte{prefixTime}, UpperBound: []byte{prefixTime + 1}})
	if err != nil {
		return err
	}
	end := []byte{prefixTime + 1}
	for ok := it.First(); ok; ok = it.Next() {
		if trailingOffset(it.Key()) >= pos {
			end = append([]byte(nil), it.Key()...)
			break
		}
	}
	if err := it.Close(); err != nil {
		return err
	}
	if err := b.DeleteRange([]byte{prefixTime}, end, nil); err != nil {
		return err
	}
	return b.Commit(pebble.NoSync)
}

// SetTrimmed records that history before pos may have been removed for
// some keys. Rebuilds then refuse to assume a key was unchanged across
// that range.
func (s *Store) SetTrimmed(pos int64) error {
	if pos <= s.trimmed.Load() {
		return nil
	}
	if err := s.db.Set(metaTrimmed, binary.BigEndian.AppendUint64(nil, uint64(pos)), pebble.Sync); err != nil {
		return err
	}
	s.trimmed.Store(pos)
	return nil
}

// Trimmed returns the position set by SetTrimmed, or 0.
func (s *Store) Trimmed() int64 { return s.trimmed.Load() }

func (s *Store) loadTrimmed() error {
	v, closer, err := s.db.Get(metaTrimmed)
	if errors.Is(err, pebble.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closer.Close()
	if len(v) == 8 {
		s.trimmed.Store(int64(binary.BigEndian.Uint64(v)))
	}
	return nil
}
