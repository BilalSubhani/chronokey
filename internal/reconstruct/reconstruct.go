// Package reconstruct rebuilds a key's value at a past moment: it restores
// the nearest earlier checkpoint into a scratch Valkey, replays the key's
// later commands there, and reads the result.
package reconstruct

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BilalSubhani/chronokey/internal/dumpfmt"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

var (
	// ErrNoHistory means there is no checkpoint for the key at or before
	// the requested position: Chronokey wasn't recording it yet.
	ErrNoHistory = errors.New("no history for this key at that time")
	// ErrInterrupted means an unknown barrier (full resync, SWAPDB, an
	// unlisted command) lies between the last checkpoint and the requested
	// position, so the value can't be known.
	ErrInterrupted = errors.New("history interrupted before that time")
	// ErrTooLarge means the value was above the recording size cap at the
	// last checkpoint before the requested position: only its size and
	// hash were kept.
	ErrTooLarge = errors.New("value larger than the recording size cap")
)

// Value is a key's state at one position.
type Value struct {
	Position int64     // store position the value is at (a unit boundary)
	Time     time.Time // when that position was received
	Exists   bool      // false if the key didn't exist (or had expired) then
	Type     string    // string, list, set, zset, hash, stream
	ExpireAt int64     // absolute Unix ms; -1 for no expiry
	Dump     []byte    // DUMP payload, for RESTORE
	Data     any       // readable form: string, []string, map[string]string, ...
	Replayed int       // commands replayed on top of the checkpoint
}

// Rebuilder rebuilds values. It is safe for concurrent use; rebuilds take
// turns on the scratch instance.
type Rebuilder struct {
	st             *store.Store
	addr           string
	user, password string

	mu         sync.Mutex
	c          *repl.Client
	scratchRDB int // RDB version the scratch writes, read on connect
}

// New returns a Rebuilder using the scratch Valkey at addr. The scratch
// must run with import-mode enabled (Valkey 8.1+) and hold nothing else: it
// is flushed on every rebuild.
func New(st *store.Store, addr, user, password string) *Rebuilder {
	return &Rebuilder{st: st, addr: addr, user: user, password: password}
}

// Close closes the scratch connection.
func (r *Rebuilder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.c != nil {
		return r.c.Close()
	}
	return nil
}

// PositionAt returns the position of the state at time t: the last unit
// received at or before t. A transaction counts as one moment.
func (r *Rebuilder) PositionAt(t time.Time) (int64, error) {
	pos, err := r.st.OffsetAt(t)
	if errors.Is(err, store.ErrNotFound) {
		return 0, ErrNoHistory
	}
	if err != nil {
		return 0, err
	}
	return r.unitEnd(pos)
}

// unitEnd moves pos to the end of its unit if it is inside a transaction.
func (r *Rebuilder) unitEnd(pos int64) (int64, error) {
	op, err := r.st.Op(pos)
	if errors.Is(err, store.ErrNotFound) {
		return pos, nil // a barrier, or between ops
	}
	if err != nil {
		return 0, err
	}
	return max(pos, op.UnitEnd), nil
}

// At rebuilds the key's value at position pos. The time used to decide
// whether the key had expired is the receive time of pos.
func (r *Rebuilder) At(ctx context.Context, db int, key string, pos int64) (Value, error) {
	pos, err := r.unitEnd(pos)
	if err != nil {
		return Value{}, err
	}
	cp, err := r.st.CheckpointAtOrBefore(db, key, pos)
	if errors.Is(err, store.ErrNotFound) {
		cp, err = r.unchangedUntil(db, key, pos)
	}
	if err != nil {
		return Value{}, err
	}
	if cp.TooLarge() {
		return Value{}, fmt.Errorf("%w: only its size (%d bytes) and a hash were kept", ErrTooLarge, cp.Size)
	}

	// Steps to replay after the checkpoint, in position order: the key's
	// own commands, and flushes of its database.
	type step struct {
		pos  int64
		args []string
	}
	var steps []step
	barriers, err := r.st.Barriers(cp.Offset, pos)
	if err != nil {
		return Value{}, err
	}
	for _, b := range barriers {
		switch {
		case b.Kind == store.Unknown:
			return Value{}, fmt.Errorf("%w (%s at position %d)", ErrInterrupted, b.Reason, b.Offset)
		case b.Kind == store.FlushAll, b.Kind == store.FlushDB && b.DB == db:
			steps = append(steps, step{b.Offset, []string{"FLUSHALL"}})
		}
	}
	entries, err := r.st.History(db, key, cp.Offset+1, pos, 0)
	if err != nil {
		return Value{}, err
	}
	for _, e := range entries {
		op, err := r.st.Op(e.Offset)
		if err != nil {
			return Value{}, err
		}
		if !op.Replayable {
			// Every non-replayable change is followed by a checkpoint at its
			// unit end, so this only happens if the store is inconsistent.
			return Value{}, fmt.Errorf("change at position %d (%s) can't be replayed and has no checkpoint", op.Offset, op.Cmd)
		}
		args := make([]string, len(op.Args))
		for i, a := range op.Args {
			args[i] = string(a)
		}
		steps = append(steps, step{op.Offset, absoluteExpiry(args, op.Time)})
	}
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].pos < steps[j].pos })

	at, err := r.timeOf(pos, cp)
	if err != nil {
		return Value{}, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	c, err := r.client(ctx)
	if err != nil {
		return Value{}, err
	}

	cmds := [][]string{{"FLUSHALL", "SYNC"}}
	if cp.Exists {
		dump, err := r.forScratch(cp.Dump)
		if err != nil {
			return Value{}, err
		}
		if cp.ExpireAt > 0 {
			cmds = append(cmds, []string{"RESTORE", key, strconv.FormatInt(cp.ExpireAt, 10), string(dump), "ABSTTL"})
		} else {
			cmds = append(cmds, []string{"RESTORE", key, "0", string(dump)})
		}
	}
	for _, s := range steps {
		cmds = append(cmds, s.args)
	}
	cmds = append(cmds,
		[]string{"DUMP", key},
		[]string{"PEXPIRETIME", key},
		[]string{"TYPE", key})

	replies, err := c.Pipeline(cmds)
	if err != nil {
		r.dropClient()
		return Value{}, fmt.Errorf("scratch: %w", err)
	}
	for i, v := range replies {
		if v.Kind == repl.Error {
			// The primary replicates only commands that succeeded, so an
			// error here means the replay diverged.
			return Value{}, fmt.Errorf("replaying %q on scratch: %s", cmds[i][0], v.Str)
		}
	}
	n := len(replies)
	dump, exp, typ := replies[n-3], replies[n-2], replies[n-1]

	v := Value{Position: pos, Time: at, ExpireAt: -1, Replayed: len(steps)}
	if dump.Null {
		return v, nil
	}
	v.Exists, v.Dump, v.Type = true, dump.Str, string(typ.Str)
	if exp.Int >= 0 {
		v.ExpireAt = exp.Int
	}
	// A key past its expiry time no longer existed at that moment, even
	// if the primary hadn't deleted it yet.
	if v.ExpireAt >= 0 && v.ExpireAt <= at.UnixMilli() {
		return Value{Position: pos, Time: at, ExpireAt: v.ExpireAt, Replayed: len(steps)}, nil
	}
	if v.Data, err = render(c, key, v.Type); err != nil {
		r.dropClient()
		return Value{}, err
	}
	return v, nil
}

// unchangedUntil handles a position before the key's first checkpoint. The
// recorder checkpoints every key just before its first change, so if
// nothing touched the key between pos and that checkpoint (no change of
// its own, no flush, no gap in recording), the key already had the
// checkpoint's value at pos. A key first created after pos rebuilds as
// absent this way.
func (r *Rebuilder) unchangedUntil(db int, key string, pos int64) (store.Checkpoint, error) {
	if pos < r.st.Trimmed() {
		// Retention may have removed changes from there on.
		return store.Checkpoint{}, ErrNoHistory
	}
	cp, err := r.st.CheckpointAfter(db, key, pos)
	if errors.Is(err, store.ErrNotFound) {
		return cp, ErrNoHistory
	}
	if err != nil {
		return cp, err
	}
	// A barrier in between ends it: a flush of the key's database changed
	// it, and an unknown one (such as "recording started") may have.
	brs, err := r.st.Barriers(pos, cp.Offset)
	if err != nil {
		return cp, err
	}
	for _, b := range brs {
		if b.Kind == store.Unknown || b.Kind == store.FlushAll || b.Kind == store.FlushDB && b.DB == db {
			return cp, ErrNoHistory
		}
	}
	ops, err := r.st.History(db, key, pos+1, cp.Offset, 1)
	if err != nil {
		return cp, err
	}
	if len(ops) > 0 {
		return cp, ErrNoHistory
	}
	return cp, nil
}

// timeOf returns the receive time of position pos.
func (r *Rebuilder) timeOf(pos int64, cp store.Checkpoint) (time.Time, error) {
	op, err := r.st.Op(pos)
	if err == nil {
		return op.Time, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return time.Time{}, err
	}
	brs, err := r.st.Barriers(pos-1, pos)
	if err != nil {
		return time.Time{}, err
	}
	if len(brs) == 1 {
		return brs[0].Time, nil
	}
	return cp.Time, nil
}

// client returns the scratch connection, marked as an import source so it
// can read and change keys whose expiry time has passed.
func (r *Rebuilder) client(ctx context.Context) (*repl.Client, error) {
	if r.c != nil {
		return r.c, nil
	}
	c, err := repl.DialClient(ctx, r.addr, r.user, r.password)
	if err != nil {
		return nil, fmt.Errorf("scratch: %w", err)
	}
	if _, err := c.Do("CLIENT", "IMPORT-SOURCE", "ON"); err != nil {
		c.Close()
		return nil, fmt.Errorf("scratch needs Valkey 8.1+ with import-mode yes: %w", err)
	}
	// The scratch's own RDB version, from a DUMP of a throwaway key (it is
	// flushed before every rebuild anyway).
	replies, err := c.Pipeline([][]string{{"SET", "chronokey:probe", "x"}, {"DUMP", "chronokey:probe"}, {"DEL", "chronokey:probe"}})
	if err != nil || replies[1].Kind == repl.Error {
		c.Close()
		return nil, fmt.Errorf("scratch: reading its RDB version: %v %s", err, replies[1].Str)
	}
	r.scratchRDB = dumpfmt.Version(replies[1].Str)
	r.c = c
	return c, nil
}

// Commands returns a test for whether the scratch knows a command (by
// lower-case name), from its COMMAND LIST.
func (r *Rebuilder) Commands(ctx context.Context) (func(string) bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, err := r.client(ctx)
	if err != nil {
		return nil, err
	}
	v, err := c.Do("COMMAND", "LIST")
	if err != nil {
		r.dropClient()
		return nil, fmt.Errorf("scratch: %w", err)
	}
	if v.Kind != repl.Array || len(v.Elems) == 0 {
		return nil, fmt.Errorf("scratch: COMMAND LIST returned %q", v.Kind)
	}
	known := make(map[string]bool, len(v.Elems))
	for _, e := range v.Elems {
		known[strings.ToLower(string(e.Str))] = true
	}
	return func(cmd string) bool { return known[cmd] }, nil
}

// ErrNewerType is wrapped by errors for values the scratch can't hold:
// encodings newer than any Valkey reads, such as hashes with per-field
// expiry from Redis 7.4+ or Valkey 9 on a Valkey 8.1 scratch.
var ErrNewerType = errors.New("the scratch can't load this value")

// forScratch returns dump in a form the scratch accepts. Payloads from a
// newer primary (through a shadow on its version) carry an RDB version
// the scratch refuses; RDB 12 to 79 are Redis 7.4+ formats no Valkey
// reads. Most types are written the same way in all of them, so those
// payloads are rewritten as RDB 11, the last version both share.
func (r *Rebuilder) forScratch(dump []byte) ([]byte, error) {
	v := dumpfmt.Version(dump)
	if v <= r.scratchRDB && (v < 12 || v >= 80) {
		return dump, nil
	}
	out, err := dumpfmt.Downgrade(dump, 11)
	if err != nil {
		return nil, fmt.Errorf("%w (RDB %d, scratch writes %d): %w", ErrNewerType, v, r.scratchRDB, err)
	}
	return out, nil
}

func (r *Rebuilder) dropClient() {
	if r.c != nil {
		r.c.Close()
		r.c = nil
	}
}

// Render turns a DUMP payload into a readable value by restoring it on the
// scratch instance. expireAt is absolute Unix ms, or -1 for no expiry.
func (r *Rebuilder) Render(ctx context.Context, key string, dump []byte, expireAt int64) (Value, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, err := r.client(ctx)
	if err != nil {
		return Value{}, err
	}
	ttl, abs := "0", []string{}
	if expireAt >= 0 {
		ttl, abs = strconv.FormatInt(expireAt, 10), []string{"ABSTTL"}
	}
	payload, err := r.forScratch(dump)
	if err != nil {
		return Value{}, err
	}
	replies, err := c.Pipeline([][]string{
		{"FLUSHALL", "SYNC"},
		append([]string{"RESTORE", key, ttl, string(payload)}, abs...),
		{"TYPE", key},
	})
	if err != nil {
		r.dropClient()
		return Value{}, fmt.Errorf("scratch: %w", err)
	}
	for _, v := range replies {
		if v.Kind == repl.Error {
			return Value{}, fmt.Errorf("scratch: %s", v.Str)
		}
	}
	v := Value{Exists: true, Type: string(replies[2].Str), ExpireAt: expireAt, Dump: dump}
	if v.Data, err = render(c, key, v.Type); err != nil {
		r.dropClient()
		return Value{}, err
	}
	return v, nil
}
