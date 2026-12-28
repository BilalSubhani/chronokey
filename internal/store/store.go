// Package store keeps Chronokey's history in an embedded Pebble database:
// an op log of every change, a per-key index, and checkpoints (DUMP
// snapshots) that values are rebuilt from.
package store

import (
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble/v2"
)

// Op is one change to one or more keys.
type Op struct {
	Offset int64     // replication offset just after the command
	Time   time.Time // when Chronokey received it
	DB     int
	Cmd    string   // upper case, with subcommand
	Keys   []string // keys the command may change
	Args   [][]byte // the full command, for replay
	TxnID  int64    // offset after MULTI; 0 outside a transaction
	// UnitEnd is the offset after the command's unit: EXEC for a command in
	// a transaction, the command itself otherwise. Values exist only at
	// unit boundaries, because a transaction is atomic.
	UnitEnd int64
	// Replayable is true when the command touches only its one key, so
	// replaying it alone on that key gives the same result. Other commands
	// are always followed by a checkpoint of the keys they change.
	Replayable bool
}

// Checkpoint is a key's exact state at an offset.
type Checkpoint struct {
	Offset   int64 // the state includes every change up to this offset
	Time     time.Time
	DB       int
	Key      string
	Exists   bool
	ExpireAt int64  // absolute Unix milliseconds; -1 for no expiry
	Dump     []byte // DUMP payload; empty if !Exists or the value was too large
	// Size and Hash describe a value too large to keep (see the recorder's
	// size cap): the DUMP payload's length and SHA-256. Hash is nil otherwise.
	Size int64
	Hash []byte
}

// TooLarge reports whether only the size and hash of the value were kept.
func (cp Checkpoint) TooLarge() bool { return cp.Exists && cp.Hash != nil }

// BarrierKind says what a barrier does to the keys it covers.
type BarrierKind byte

const (
	// FlushDB and FlushAll delete keys. Replay can apply them.
	FlushDB  BarrierKind = 'd'
	FlushAll BarrierKind = 'a'
	// Unknown means keys may have changed in ways the log doesn't hold:
	// SWAPDB, a command not in the command table, or changes missed while
	// disconnected. Values can't be rebuilt across it from older
	// checkpoints; keys get a fresh checkpoint on their next change.
	Unknown BarrierKind = 'u'
)

// Barrier is an event that affects keys not listed in the op log.
type Barrier struct {
	Offset int64
	Time   time.Time
	Kind   BarrierKind
	DB     int // for FlushDB
	Reason string
}

// IndexEntry is one change of one key, as listed by History.
type IndexEntry struct {
	Offset     int64
	UnitEnd    int64
	Time       time.Time
	Cmd        string
	Replayable bool
}

// Store is the history database. It is safe for concurrent use.
type Store struct {
	db *pebble.DB

	mu      sync.Mutex
	changed chan struct{} // closed and replaced after each commit

	trimmed atomic.Int64 // see SetTrimmed
}

// Open opens or creates the store in dir.
func Open(dir string) (*Store, error) {
	opts := &pebble.Options{
		Logger: quietLogger{},
		// A large memtable absorbs bursts of writes before they reach disk,
		// which cuts flushes and recompaction (write amplification).
		MemTableSize: 64 << 20,
	}
	// Fast compression where data is fresh and rewritten often, zstd on the
	// bottom levels where most history ends up.
	opts.ApplyCompressionSettings(func() pebble.DBCompressionSettings { return pebble.DBCompressionGood })
	db, err := pebble.Open(dir, opts)
	if err != nil {
		return nil, fmt.Errorf("opening store: %w", err)
	}
	s := &Store{db: db, changed: make(chan struct{})}
	if err := s.loadTrimmed(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// DiskUsage returns the bytes the store takes on disk.
func (s *Store) DiskUsage() int64 { return int64(s.db.Metrics().DiskSpaceUsage()) }

// Close flushes and closes the store.
func (s *Store) Close() error { return s.db.Close() }

// Batch collects writes that are committed together.
type Batch struct {
	s   *Store
	b   *pebble.Batch
	err error
}

// NewBatch starts a batch.
func (s *Store) NewBatch() *Batch { return &Batch{s: s, b: s.db.NewBatch()} }

// Changed returns a channel that is closed after the next commit. Readers
// that follow new data (the live tail) wait on it, then read and call
// Changed again.
func (s *Store) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

func (s *Store) notify() {
	s.mu.Lock()
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

// AddOp records a change in the op log, the per-key index of each key and
// the time index.
func (b *Batch) AddOp(op Op) {
	var e encoder
	e.varint(op.Time.UnixNano())
	e.varint(op.UnitEnd)
	e.varint(op.TxnID)
	e.uvarint(uint64(op.DB))
	e.str(op.Cmd)
	e.uvarint(boolU(op.Replayable))
	e.uvarint(uint64(len(op.Keys)))
	for _, k := range op.Keys {
		e.str(k)
	}
	e.uvarint(uint64(len(op.Args)))
	for _, a := range op.Args {
		e.bytes(a)
	}
	b.set(global(prefixOp, op.Offset), e.b)

	var ie encoder
	ie.varint(op.Time.UnixNano())
	ie.varint(op.UnitEnd)
	ie.str(op.Cmd)
	ie.uvarint(boolU(op.Replayable))
	for _, k := range op.Keys {
		b.set(perKey(prefixIndex, op.DB, k, op.Offset), ie.b)
	}
	b.set(timeKey(op.Time.UnixNano(), op.Offset), nil)
}

// AddCheckpoint records a key's state.
func (b *Batch) AddCheckpoint(cp Checkpoint) {
	var e encoder
	e.varint(cp.Time.UnixNano())
	e.uvarint(boolU(cp.Exists))
	e.varint(cp.ExpireAt)
	e.bytes(cp.Dump)
	if cp.Hash != nil {
		// Optional trailing fields: checkpoints written before they existed
		// simply end after the dump.
		e.uvarint(uint64(cp.Size))
		e.bytes(cp.Hash)
	}
	b.set(perKey(prefixCheckpoint, cp.DB, cp.Key, cp.Offset), e.b)
}

// AddBarrier records an event that affects unlisted keys.
func (b *Batch) AddBarrier(br Barrier) {
	var e encoder
	e.varint(br.Time.UnixNano())
	e.uvarint(uint64(br.Kind))
	e.uvarint(uint64(br.DB))
	e.str(br.Reason)
	b.set(global(prefixBarrier, br.Offset), e.b)
	b.set(timeKey(br.Time.UnixNano(), br.Offset), nil)
}

func (b *Batch) set(k, v []byte) {
	if b.err == nil {
		b.err = b.b.Set(k, v, nil)
	}
}

// Empty reports whether nothing was added.
func (b *Batch) Empty() bool { return b.b.Empty() }

// Commit writes the batch. Without sync the write survives a process crash
// but may be lost on power failure, which costs at most a resync.
func (b *Batch) Commit(sync bool) error {
	defer b.b.Close()
	if b.err != nil {
		return b.err
	}
	opt := pebble.NoSync
	if sync {
		opt = pebble.Sync
	}
	if err := b.b.Commit(opt); err != nil {
		return err
	}
	b.s.notify()
	return nil
}

// History lists the changes of a key with offsets in [from, to], oldest
// first, at most limit entries (0 means no limit).
func (s *Store) History(db int, key string, from, to int64, limit int) ([]IndexEntry, error) {
	p := keyPrefix(prefixIndex, db, key)
	it, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: appendU64(append([]byte(nil), p...), uint64(max(from, 0))),
		UpperBound: prefixEnd(p),
	})
	if err != nil {
		return nil, err
	}
	defer it.Close()
	var out []IndexEntry
	for ok := it.First(); ok; ok = it.Next() {
		off := trailingOffset(it.Key())
		if off > to {
			break
		}
		d := decoder{b: it.Value()}
		e := IndexEntry{Offset: off}
		e.Time = time.Unix(0, d.varint())
		e.UnitEnd = d.varint()
		e.Cmd = d.str()
		e.Replayable = d.uvarint() == 1
		if err := d.done("index entry"); err != nil {
			return nil, err
		}
		out = append(out, e)
		if limit > 0 && len(out) == limit {
			break
		}
	}
	return out, it.Error()
}

// HistoryBefore lists the latest changes of a key with offsets at or
// before to, at most limit (> 0) of them, oldest first.
func (s *Store) HistoryBefore(db int, key string, to int64, limit int) ([]IndexEntry, error) {
	p := keyPrefix(prefixIndex, db, key)
	upper := prefixEnd(p)
	if to < 1<<62 {
		upper = appendU64(append([]byte(nil), p...), uint64(max(to+1, 0)))
	}
	it, err := s.db.NewIter(&pebble.IterOptions{LowerBound: p, UpperBound: upper})
	if err != nil {
		return nil, err
	}
	defer it.Close()
	var out []IndexEntry
	for ok := it.Last(); ok && len(out) < limit; ok = it.Prev() {
		d := decoder{b: it.Value()}
		e := IndexEntry{Offset: trailingOffset(it.Key())}
		e.Time = time.Unix(0, d.varint())
		e.UnitEnd = d.varint()
		e.Cmd = d.str()
		e.Replayable = d.uvarint() == 1
		if err := d.done("index entry"); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	slices.Reverse(out)
	return out, it.Error()
}

// ErrNotFound is returned when the requested record doesn't exist.
var ErrNotFound = errors.New("store: not found")

// Op reads one op by offset.
func (s *Store) Op(offset int64) (Op, error) {
	v, closer, err := s.db.Get(global(prefixOp, offset))
	if errors.Is(err, pebble.ErrNotFound) {
		return Op{}, ErrNotFound
	}
	if err != nil {
		return Op{}, err
	}
	defer closer.Close()
	return decodeOp(offset, v, true)
}

// decodeOp decodes an op log value. Without args, the command arguments
// are skipped (they can be large and the change feed doesn't need them).
func decodeOp(offset int64, v []byte, args bool) (Op, error) {
	d := decoder{b: v}
	op := Op{Offset: offset}
	op.Time = time.Unix(0, d.varint())
	op.UnitEnd = d.varint()
	op.TxnID = d.varint()
	op.DB = int(d.uvarint())
	op.Cmd = d.str()
	op.Replayable = d.uvarint() == 1
	n := d.uvarint()
	for i := uint64(0); i < n && d.err == nil; i++ {
		op.Keys = append(op.Keys, d.str())
	}
	if !args {
		return op, d.err
	}
	n = d.uvarint()
	for i := uint64(0); i < n && d.err == nil; i++ {
		op.Args = append(op.Args, d.bytes())
	}
	return op, d.done("op")
}

// CheckpointAtOrBefore returns the key's latest checkpoint with an offset
// at or before offset.
func (s *Store) CheckpointAtOrBefore(db int, key string, offset int64) (Checkpoint, error) {
	p := keyPrefix(prefixCheckpoint, db, key)
	it, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: p,
		UpperBound: appendU64(append([]byte(nil), p...), uint64(offset)+1),
	})
	if err != nil {
		return Checkpoint{}, err
	}
	defer it.Close()
	if !it.Last() {
		if err := it.Error(); err != nil {
			return Checkpoint{}, err
		}
		return Checkpoint{}, ErrNotFound
	}
	return decodeCheckpoint(db, key, it.Key(), it.Value())
}

// CheckpointAfter returns the key's first checkpoint with an offset after
// offset, or ErrNotFound.
func (s *Store) CheckpointAfter(db int, key string, offset int64) (Checkpoint, error) {
	p := keyPrefix(prefixCheckpoint, db, key)
	it, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: appendU64(append([]byte(nil), p...), uint64(offset)+1),
		UpperBound: prefixEnd(p),
	})
	if err != nil {
		return Checkpoint{}, err
	}
	defer it.Close()
	if !it.First() {
		if err := it.Error(); err != nil {
			return Checkpoint{}, err
		}
		return Checkpoint{}, ErrNotFound
	}
	return decodeCheckpoint(db, key, it.Key(), it.Value())
}

func decodeCheckpoint(db int, key string, k, v []byte) (Checkpoint, error) {
	d := decoder{b: v}
	cp := Checkpoint{Offset: trailingOffset(k), DB: db, Key: key}
	cp.Time = time.Unix(0, d.varint())
	cp.Exists = d.uvarint() == 1
	cp.ExpireAt = d.varint()
	cp.Dump = d.bytes()
	if d.err == nil && len(d.b) > 0 {
		cp.Size = int64(d.uvarint())
		cp.Hash = d.bytes()
	}
	return cp, d.done("checkpoint")
}

// Barriers returns barriers with offsets in (after, upTo], oldest first.
func (s *Store) Barriers(after, upTo int64) ([]Barrier, error) {
	if upTo <= after {
		return nil, nil
	}
	it, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: global(prefixBarrier, after+1),
		UpperBound: global(prefixBarrier, upTo+1),
	})
	if err != nil {
		return nil, err
	}
	defer it.Close()
	var out []Barrier
	for ok := it.First(); ok; ok = it.Next() {
		d := decoder{b: it.Value()}
		br := Barrier{Offset: trailingOffset(it.Key())}
		br.Time = time.Unix(0, d.varint())
		br.Kind = BarrierKind(d.uvarint())
		br.DB = int(d.uvarint())
		br.Reason = d.str()
		if err := d.done("barrier"); err != nil {
			return nil, err
		}
		out = append(out, br)
	}
	return out, it.Error()
}

// OffsetAt returns the offset of the last op or barrier received at or
// before t.
func (s *Store) OffsetAt(t time.Time) (int64, error) {
	it, err := s.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte{prefixTime},
		UpperBound: appendU64([]byte{prefixTime}, uint64(t.UnixNano())+1),
	})
	if err != nil {
		return 0, err
	}
	defer it.Close()
	if !it.Last() {
		if err := it.Error(); err != nil {
			return 0, err
		}
		return 0, ErrNotFound
	}
	return trailingOffset(it.Key()), nil
}

func boolU(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// LastPosition returns the highest op or barrier position stored, or -1
// for an empty store. New positions must be greater.
func (s *Store) LastPosition() (int64, error) {
	last := int64(-1)
	for _, p := range []byte{prefixOp, prefixBarrier} {
		it, err := s.db.NewIter(&pebble.IterOptions{LowerBound: []byte{p}, UpperBound: []byte{p + 1}})
		if err != nil {
			return 0, err
		}
		if it.Last() {
			last = max(last, trailingOffset(it.Key()))
		}
		err = it.Error()
		it.Close()
		if err != nil {
			return 0, err
		}
	}
	// Retention may have removed everything; positions must still never
	// go back below what was trimmed.
	return max(last, s.trimmed.Load()-1), nil
}

// quietLogger drops Pebble's informational messages, which would otherwise
// go to stdout and mix with command output, and keeps errors on stderr.
type quietLogger struct{}

var stderr = log.New(os.Stderr, "pebble: ", log.LstdFlags)

func (quietLogger) Infof(string, ...any)              {}
func (quietLogger) Errorf(format string, args ...any) { stderr.Printf(format, args...) }
func (quietLogger) Fatalf(format string, args ...any) { stderr.Fatalf(format, args...) }
