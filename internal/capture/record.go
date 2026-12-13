package capture

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/BilalSubhani/chronokey/internal/parse"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// DefaultCheckpointEvery is how many replayable changes a key may collect
// before it gets a fresh checkpoint, which bounds the work of a rebuild.
const DefaultCheckpointEvery = 100

// shadowWaitTimeout bounds how long we wait for the shadow to apply the
// stream up to a checkpoint point.
const shadowWaitTimeout = 10 * time.Second

type dbKey struct {
	db  int
	key string
}

// recorder writes changes to the store and takes checkpoints.
//
// A checkpoint is a DUMP of a key from the shadow at an exact offset. Because
// Chronokey decides what the shadow receives, it can stop forwarding at any
// unit boundary, wait until the shadow has applied everything up to there
// (ROLE reports its offset) and DUMP: the result is the key's state at that
// offset, with no guesswork. Checkpoints are taken:
//
//   - before a key's first change (since the last barrier), at the offset
//     just before the unit, so every later change can be replayed;
//   - after a unit with a change that isn't replayable on its own (it reads
//     other keys, or names several), for every key it changes;
//   - after every CheckpointEvery replayable changes of a key, to keep
//     rebuilds short.
//
// Positions in the store are primary offsets plus shift. The shift only
// changes at a full resync, so that positions keep increasing even if the
// primary's offsets start over (for example after a primary restart).
type recorder struct {
	st    *store.Store
	every int

	shift   int64
	lastPos int64
	// sinceCheckpoint has an entry for every key with a checkpoint since the
	// last Unknown barrier: the number of changes since that checkpoint.
	// TODO: this grows with the number of distinct keys; bound it with an
	// LRU backed by store lookups.
	sinceCheckpoint map[dbKey]int

	batch      *store.Batch
	batchUnits int
}

func newRecorder(st *store.Store, every int) (*recorder, error) {
	last, err := st.LastPosition()
	if err != nil {
		return nil, err
	}
	if every <= 0 {
		every = DefaultCheckpointEvery
	}
	return &recorder{st: st, every: every, lastPos: last, sinceCheckpoint: map[dbKey]int{}}, nil
}

func (r *recorder) pos(off int64) int64 { return off + r.shift }

// synced is called after every PSYNC. A full resync starts a new stretch of
// history: earlier checkpoints can't be trusted past it.
func (r *recorder) synced(res repl.SyncResult, first bool) error {
	if !res.Full {
		return nil
	}
	r.shift = max(0, r.lastPos+1-res.Offset)
	reason := "full resync after reconnect: changes while disconnected are missing"
	if first {
		reason = "recording started"
	}
	b := r.st.NewBatch()
	b.AddBarrier(store.Barrier{Offset: r.pos(res.Offset), Time: time.Now(), Kind: store.Unknown, Reason: reason})
	if err := b.Commit(true); err != nil {
		return err
	}
	r.lastPos = r.pos(res.Offset)
	clear(r.sinceCheckpoint)
	return nil
}

// unit records one unit (a command, or a whole MULTI/EXEC) that spans the
// stream from prevSafe to off, forwarding its raw bytes to the shadow with
// checkpoints taken before and after as needed.
func (r *recorder) unit(changes []parse.Change, prevSafe, off int64, raw []byte,
	shadow *repl.Downstream, ctl *repl.Client) error {

	var pre, post []dbKey
	preSeen, postSeen := map[dbKey]bool{}, map[dbKey]bool{}
	unknown := false
	for _, c := range changes {
		if c.Unknown || c.Cmd == "SWAPDB" {
			unknown = true
		}
		for _, k := range c.Keys {
			dk := dbKey{c.DB, k}
			if _, ok := r.sinceCheckpoint[dk]; !ok && !preSeen[dk] {
				preSeen[dk] = true
				pre = append(pre, dk)
			}
		}
	}

	// Checkpoints before the unit: the shadow must be exactly at prevSafe.
	if len(pre) > 0 {
		if err := shadow.Flush(); err != nil {
			return fmt.Errorf("%w: %w", errShadowLost, err)
		}
		if err := r.checkpoint(pre, prevSafe, shadow, ctl); err != nil {
			return err
		}
	}

	if _, err := shadow.Write(raw); err != nil {
		return fmt.Errorf("%w: %w", errShadowLost, err)
	}

	for _, c := range changes {
		for _, k := range c.Keys {
			dk := dbKey{c.DB, k}
			n := r.sinceCheckpoint[dk] + 1
			r.sinceCheckpoint[dk] = n
			if (!c.Replayable || unknown || n >= r.every) && !postSeen[dk] {
				postSeen[dk] = true
				post = append(post, dk)
			}
		}
	}
	if unknown {
		// Keys not in this unit may have changed in ways the log can't
		// replay; they get a fresh checkpoint on their next change.
		clear(r.sinceCheckpoint)
	}

	// Checkpoints after the unit: the shadow must be exactly at off.
	if len(post) > 0 {
		if err := shadow.Flush(); err != nil {
			return fmt.Errorf("%w: %w", errShadowLost, err)
		}
		if err := r.checkpoint(post, off, shadow, ctl); err != nil {
			return err
		}
	}

	if r.batch == nil {
		r.batch = r.st.NewBatch()
	}
	for _, c := range changes {
		switch {
		case c.Scope == parse.ScopeDB:
			r.batch.AddBarrier(store.Barrier{Offset: r.pos(c.Offset), Time: c.Time, Kind: store.FlushDB, DB: c.DB, Reason: c.Cmd})
		case c.Scope == parse.ScopeAll && c.Cmd == "FLUSHALL":
			r.batch.AddBarrier(store.Barrier{Offset: r.pos(c.Offset), Time: c.Time, Kind: store.FlushAll, Reason: c.Cmd})
		case unknown && (c.Unknown || c.Cmd == "SWAPDB"):
			r.batch.AddBarrier(store.Barrier{Offset: r.pos(c.Offset), Time: c.Time, Kind: store.Unknown, Reason: c.Cmd})
		}
		if len(c.Keys) > 0 {
			r.batch.AddOp(store.Op{
				Offset: r.pos(c.Offset), Time: c.Time, DB: c.DB, Cmd: c.Cmd, Keys: c.Keys,
				Args: c.Args, TxnID: txnPos(r, c.TxnID), UnitEnd: r.pos(c.UnitEnd),
				Replayable: c.Replayable && !unknown,
			})
		}
	}
	r.lastPos = max(r.lastPos, r.pos(off))
	r.batchUnits++
	return nil
}

func txnPos(r *recorder, txn int64) int64 {
	if txn == 0 {
		return 0
	}
	return r.pos(txn)
}

// commit writes the pending batch.
func (r *recorder) commit() error {
	if r.batch == nil || r.batch.Empty() {
		return nil
	}
	err := r.batch.Commit(false)
	r.batch, r.batchUnits = nil, 0
	return err
}

// checkpoint waits until the shadow has applied exactly up to off, then
// DUMPs keys and adds the checkpoints to the batch.
func (r *recorder) checkpoint(keys []dbKey, off int64, shadow *repl.Downstream, ctl *repl.Client) error {
	if err := waitShadow(ctl, off); err != nil {
		return err
	}
	cmds := make([][]string, 0, 3*len(keys))
	for _, k := range keys {
		cmds = append(cmds,
			[]string{"SELECT", strconv.Itoa(k.db)},
			[]string{"DUMP", k.key},
			[]string{"PEXPIRETIME", k.key})
	}
	replies, err := ctl.Pipeline(cmds)
	if err != nil {
		return fmt.Errorf("%w: dumping from shadow: %w", errShadowLost, err)
	}
	if r.batch == nil {
		r.batch = r.st.NewBatch()
	}
	now := time.Now()
	for i, k := range keys {
		sel, dump, exp := replies[3*i], replies[3*i+1], replies[3*i+2]
		for _, v := range []repl.Value{sel, dump, exp} {
			if v.Kind == repl.Error {
				return errStop{fmt.Errorf("checkpoint of %q: %s", k.key, v.Str)}
			}
		}
		cp := store.Checkpoint{Offset: r.pos(off), Time: now, DB: k.db, Key: k.key, ExpireAt: -1}
		if !dump.Null {
			cp.Exists, cp.Dump = true, dump.Str
			if exp.Int >= 0 {
				cp.ExpireAt = exp.Int
			}
		}
		r.batch.AddCheckpoint(cp)
		r.sinceCheckpoint[k] = 0
	}
	return nil
}

var errShadowBehind = errors.New("shadow did not reach the checkpoint offset in time")

// waitShadow polls ROLE until the shadow has applied the stream up to off.
// Forwarding is paused while we wait, so the shadow can't pass off.
func waitShadow(ctl *repl.Client, off int64) error {
	deadline := time.Now().Add(shadowWaitTimeout)
	delay := 20 * time.Microsecond
	for {
		v, err := ctl.Do("ROLE")
		if err != nil {
			return fmt.Errorf("%w: ROLE: %w", errShadowLost, err)
		}
		// Replica reply: role, primary host, primary port, state, offset.
		if len(v.Elems) >= 5 && string(v.Elems[0].Str) == "slave" {
			got := v.Elems[4].Int
			if got == off {
				return nil
			}
			if got > off {
				return errStop{fmt.Errorf("shadow at offset %d, past checkpoint offset %d", got, off)}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: %w (want %d)", errShadowLost, errShadowBehind, off)
		}
		time.Sleep(delay)
		delay = min(2*delay, time.Millisecond)
	}
}
