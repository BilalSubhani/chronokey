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
	"sync"
	"time"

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

	mu sync.Mutex
	c  *repl.Client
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
		return Value{}, ErrNoHistory
	}
	if err != nil {
		return Value{}, err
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
		steps = append(steps, step{op.Offset, args})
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
		if cp.ExpireAt > 0 {
			cmds = append(cmds, []string{"RESTORE", key, strconv.FormatInt(cp.ExpireAt, 10), string(cp.Dump), "ABSTTL"})
		} else {
			cmds = append(cmds, []string{"RESTORE", key, "0", string(cp.Dump)})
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
	r.c = c
	return c, nil
}

func (r *Rebuilder) dropClient() {
	if r.c != nil {
		r.c.Close()
		r.c = nil
	}
}
