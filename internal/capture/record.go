package capture

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BilalSubhani/chronokey/internal/glob"
	"github.com/BilalSubhani/chronokey/internal/parse"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// DefaultCheckpointEvery is how many replayable changes a key may collect
// before it gets a fresh checkpoint, which bounds the work of a rebuild.
const DefaultCheckpointEvery = 100

// Large keys get checkpoints less often: a checkpoint copies the whole
// value, so a key whose last checkpoint was bigger than bigKey waits one
// extra stretch of CheckpointEvery changes per bigKey bytes, up to
// maxStretch stretches. A 4.5 MB hash then gets a checkpoint every 7,000
// changes instead of every 100: rebuilds replay more changes (cheap, about
// a microsecond each) and recording copies far fewer bytes.
const (
	bigKey     = 64 << 10
	maxStretch = 100
)

// replaces lists commands that set a key's whole value, so a rebuild
// doesn't need what came before them.
var replaces = map[string]bool{
	"SET": true, "SETEX": true, "PSETEX": true, "GETSET": true, "GETDEL": true,
	"DEL": true, "UNLINK": true, "RESTORE": true,
}

// How long we wait for the shadow to apply the stream up to a checkpoint
// point. shadowWaitTimeout is how long it may go without progress: a shadow
// that is still loading its snapshot, or whose offset keeps moving, is slow
// but working (right after a full sync on a busy machine it can take well
// over 10 s). shadowWaitMax caps the whole wait, because forwarding is
// paused meanwhile and the primary drops a replica whose output buffer stays
// over its soft limit for 60 s. Variables so tests can shorten them.
var (
	shadowWaitTimeout = 10 * time.Second
	shadowWaitMax     = 50 * time.Second
)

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
	keep  func(key string) bool // nil: every key
	// maxValue caps stored arguments and DUMP payloads, in bytes; 0: none.
	maxValue int
	// canReplay, if set, says which commands the scratch can run.
	canReplay func(cmd string) bool
	// paused, if it returns true, stops storing; isPaused remembers that a
	// pause barrier was written.
	paused   func() bool
	isPaused bool

	shift   int64
	lastPos int64
	// sinceCheckpoint has an entry for every key with a checkpoint since the
	// last Unknown barrier: the number of changes since that checkpoint.
	// TODO: this grows with the number of distinct keys; bound it with an
	// LRU backed by store lookups.
	sinceCheckpoint map[dbKey]int
	// big has the size of the last checkpoint of keys bigger than bigKey
	// or than the size cap.
	big map[dbKey]int

	batch *store.Batch

	// mu is held from the start of a flush until its commit, so the
	// retention sweep never sees (or deletes under) half-recorded units.
	// held is only touched by the capture goroutine.
	mu   sync.Mutex
	held bool

	queue []queuedUnit // units waiting to be forwarded and recorded
	raw   []byte       // their bytes
}

func newRecorder(st *store.Store, every int, keep func(string) bool, maxValue int) (*recorder, error) {
	last, err := st.LastPosition()
	if err != nil {
		return nil, err
	}
	if every <= 0 {
		every = DefaultCheckpointEvery
	}
	return &recorder{st: st, every: every, keep: keep, maxValue: maxValue, lastPos: last, sinceCheckpoint: map[dbKey]int{}, big: map[dbKey]int{}}, nil
}

func (r *recorder) pos(off int64) int64 { return off + r.shift }

// synced is called after every PSYNC. A full resync starts a new stretch of
// history: earlier checkpoints can't be trusted past it.
func (r *recorder) synced(res repl.SyncResult, first bool) error {
	if !res.Full {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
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

// queuedUnit is one unit (a command, or a whole MULTI/EXEC) waiting to be
// forwarded and recorded.
type queuedUnit struct {
	changes        []parse.Change
	prevSafe, off  int64 // the unit spans the stream from prevSafe to off
	rawStart, rawN int   // its bytes in recorder.raw
	unknown        bool  // contains SWAPDB or an unlisted command
}

// filter drops keys that aren't recorded. A change left with no keys is
// still kept for its barrier (FLUSHDB, SWAPDB, ...), and nothing is stored
// for it otherwise. Arguments stay whole: replay needs them.
func (r *recorder) filter(changes []parse.Change) []parse.Change {
	out := changes[:0:0]
	for _, c := range changes {
		var keys []string
		for _, k := range c.Keys {
			if r.keep(k) {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 && len(c.Keys) > 0 && c.Scope == parse.ScopeKeys && !c.Unknown && c.Cmd != "SWAPDB" {
			continue
		}
		c.Keys = keys
		out = append(out, c)
	}
	return out
}

// capArgs drops the arguments of commands larger than the size cap,
// keeping the command name. Such a change can't be replayed, so the key
// gets a checkpoint right after it (which the cap may also reduce to a
// size and hash).
func (r *recorder) capArgs(changes []parse.Change) []parse.Change {
	var out []parse.Change
	for i, c := range changes {
		n := 0
		for _, a := range c.Args {
			n += len(a)
		}
		if n <= r.maxValue || len(c.Keys) == 0 {
			continue
		}
		if out == nil {
			out = append([]parse.Change(nil), changes...) // don't change the caller's
		}
		out[i].Args = c.Args[:1]
		out[i].Replayable = false
	}
	if out == nil {
		return changes
	}
	return out
}

// markUnreplayable marks changes made with commands the scratch can't run
// as not replayable, so the key gets a checkpoint right after them.
func (r *recorder) markUnreplayable(changes []parse.Change) []parse.Change {
	var out []parse.Change
	for i, c := range changes {
		name, _, _ := strings.Cut(c.Cmd, " ")
		if !c.Replayable || r.canReplay(strings.ToLower(name)) {
			continue
		}
		if out == nil {
			out = append([]parse.Change(nil), changes...) // don't change the caller's
		}
		out[i].Replayable = false
	}
	if out == nil {
		return changes
	}
	return out
}

// maxQueue bounds how many units are batched before they are processed.
const maxQueue = 1000

// add queues a unit. raw is copied. Call flush when no more input is
// waiting (or full reports true).
func (r *recorder) add(changes []parse.Change, prevSafe, off int64, raw []byte) (full bool) {
	if r.keep != nil {
		changes = r.filter(changes)
	}
	if r.maxValue > 0 {
		changes = r.capArgs(changes)
	}
	if r.canReplay != nil {
		changes = r.markUnreplayable(changes)
	}
	u := queuedUnit{changes: changes, prevSafe: prevSafe, off: off, rawStart: len(r.raw), rawN: len(raw)}
	for _, c := range changes {
		if c.Unknown || c.Cmd == "SWAPDB" {
			u.unknown = true
		}
	}
	r.raw = append(r.raw, raw...)
	r.queue = append(r.queue, u)
	return len(r.queue) >= maxQueue
}

// flush forwards and records the queued units in segments: a run of
// ordinary units is one segment, and a unit with an unknown barrier is a
// segment of its own (it invalidates every key's checkpoint, which changes
// which keys need one).
func (r *recorder) flush(shadow *repl.Downstream, ctl *repl.Client) error {
	r.hold()
	defer func() { r.queue, r.raw = r.queue[:0], r.raw[:0] }()
	for i := 0; i < len(r.queue); {
		j := i + 1
		if !r.queue[i].unknown {
			for j < len(r.queue) && !r.queue[j].unknown {
				j++
			}
		}
		if err := r.segment(r.queue[i:j], shadow, ctl); err != nil {
			return err
		}
		i = j
	}
	return nil
}

// segment forwards and records consecutive units, pausing the shadow as
// few times as exactness allows:
//
//   - one pause before the segment for every key changed in it that has no
//     checkpoint yet: such a key has no earlier change in the segment, so
//     its state at the segment start is its state before its first change;
//   - a pause right after any unit with a change that isn't replayable;
//   - one pause after the segment for keys due a periodic checkpoint
//     (checkpoints are exact at any boundary, so they can wait).
func (r *recorder) segment(units []queuedUnit, shadow *repl.Downstream, ctl *repl.Client) error {
	if r.paused != nil && r.paused() {
		return r.skip(units, shadow)
	}
	r.isPaused = false
	var pre []dbKey
	seen := map[dbKey]bool{}
	for _, u := range units {
		for _, c := range u.changes {
			for _, k := range c.Keys {
				dk := dbKey{c.DB, k}
				if _, ok := r.sinceCheckpoint[dk]; !ok && !seen[dk] {
					seen[dk] = true
					pre = append(pre, dk)
				}
			}
		}
	}
	if len(pre) > 0 {
		if err := shadow.Flush(); err != nil {
			return fmt.Errorf("%w: %w", errShadowLost, err)
		}
		if err := r.checkpoint(pre, units[0].prevSafe, ctl); err != nil {
			return err
		}
	}

	var periodic []dbKey
	periodicSeen := map[dbKey]bool{}
	for _, u := range units {
		if _, err := shadow.Write(r.raw[u.rawStart : u.rawStart+u.rawN]); err != nil {
			return fmt.Errorf("%w: %w", errShadowLost, err)
		}
		var now []dbKey
		nowSeen := map[dbKey]bool{}
		for _, c := range u.changes {
			for _, k := range c.Keys {
				dk := dbKey{c.DB, k}
				n := r.sinceCheckpoint[dk] + 1
				r.sinceCheckpoint[dk] = n
				due := n >= r.interval(dk)
				if size, ok := r.big[dk]; ok && replaces[c.Cmd] {
					// The old value no longer matters. If it was over the
					// cap, there is nothing to replay from: checkpoint soon.
					delete(r.big, dk)
					due = due || (r.maxValue > 0 && size > r.maxValue)
				}
				switch {
				case (!c.Replayable || u.unknown) && !nowSeen[dk]:
					nowSeen[dk] = true
					now = append(now, dk)
				case due && !periodicSeen[dk]:
					periodicSeen[dk] = true
					periodic = append(periodic, dk)
				}
			}
		}
		if u.unknown {
			// Keys not in this unit may have changed in ways the log can't
			// replay; they get a fresh checkpoint on their next change.
			clear(r.sinceCheckpoint)
		}
		if len(now) > 0 {
			if err := shadow.Flush(); err != nil {
				return fmt.Errorf("%w: %w", errShadowLost, err)
			}
			if err := r.checkpoint(now, u.off, ctl); err != nil {
				return err
			}
		}
		r.record(u)
	}

	// Periodic checkpoints at the segment end, unless the key got one since.
	due := periodic[:0]
	for _, k := range periodic {
		if n, ok := r.sinceCheckpoint[k]; ok && n > 0 {
			due = append(due, k)
		}
	}
	if len(due) > 0 {
		if err := shadow.Flush(); err != nil {
			return fmt.Errorf("%w: %w", errShadowLost, err)
		}
		if err := r.checkpoint(due, units[len(units)-1].off, ctl); err != nil {
			return err
		}
	}
	return nil
}

// skip forwards units to the shadow without storing them. The first
// skipped unit gets an Unknown barrier, so no rebuild crosses the gap, and
// every key needs a fresh checkpoint once storing resumes.
func (r *recorder) skip(units []queuedUnit, shadow *repl.Downstream) error {
	if !r.isPaused {
		r.isPaused = true
		if r.batch == nil {
			r.batch = r.st.NewBatch()
		}
		// Inside the first skipped unit: no op is stored at that position.
		r.batch.AddBarrier(store.Barrier{Offset: r.pos(units[0].prevSafe) + 1, Time: time.Now(), Kind: store.Unknown,
			Reason: "recording paused (disk nearly full)"})
		clear(r.sinceCheckpoint)
	}
	for _, u := range units {
		if _, err := shadow.Write(r.raw[u.rawStart : u.rawStart+u.rawN]); err != nil {
			return fmt.Errorf("%w: %w", errShadowLost, err)
		}
		r.lastPos = max(r.lastPos, r.pos(u.off))
	}
	return nil
}

// record adds a unit's ops and barriers to the batch.
func (r *recorder) record(u queuedUnit) {
	if r.batch == nil {
		r.batch = r.st.NewBatch()
	}
	for _, c := range u.changes {
		switch {
		case c.Scope == parse.ScopeDB:
			r.batch.AddBarrier(store.Barrier{Offset: r.pos(c.Offset), Time: c.Time, Kind: store.FlushDB, DB: c.DB, Reason: c.Cmd})
		case c.Scope == parse.ScopeAll && c.Cmd == "FLUSHALL":
			r.batch.AddBarrier(store.Barrier{Offset: r.pos(c.Offset), Time: c.Time, Kind: store.FlushAll, Reason: c.Cmd})
		case c.Unknown || c.Cmd == "SWAPDB":
			r.batch.AddBarrier(store.Barrier{Offset: r.pos(c.Offset), Time: c.Time, Kind: store.Unknown, Reason: c.Cmd})
		}
		if len(c.Keys) > 0 {
			r.batch.AddOp(store.Op{
				Offset: r.pos(c.Offset), Time: c.Time, DB: c.DB, Cmd: c.Cmd, Keys: c.Keys,
				Args: c.Args, TxnID: txnPos(r, c.TxnID), UnitEnd: r.pos(c.UnitEnd),
				Replayable: c.Replayable && !u.unknown,
			})
		}
	}
	r.lastPos = max(r.lastPos, r.pos(u.off))
}

func txnPos(r *recorder, txn int64) int64 {
	if txn == 0 {
		return 0
	}
	return r.pos(txn)
}

func (r *recorder) hold() {
	if !r.held {
		r.mu.Lock()
		r.held = true
	}
}

func (r *recorder) release() {
	if r.held {
		r.held = false
		r.mu.Unlock()
	}
}

// forget drops what the recorder knows about a key whose history the
// retention sweep removed: its next change needs a new checkpoint. The
// caller holds mu.
func (r *recorder) forget(k store.KeyRef) {
	delete(r.sinceCheckpoint, dbKey{k.DB, k.Key})
	delete(r.big, dbKey{k.DB, k.Key})
}

// commit writes the pending batch and ends the flush.
func (r *recorder) commit() error {
	defer r.release()
	if r.batch == nil || r.batch.Empty() {
		return nil
	}
	err := r.batch.Commit(false)
	r.batch = nil
	return err
}

// checkpoint waits until the shadow has applied exactly up to off, then
// DUMPs keys and adds the checkpoints to the batch.
func (r *recorder) checkpoint(keys []dbKey, off int64, ctl *repl.Client) error {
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
		r.sinceCheckpoint[k] = 0
		if len(cp.Dump) > bigKey || (r.maxValue > 0 && len(cp.Dump) > r.maxValue) {
			r.big[k] = len(cp.Dump)
		} else {
			delete(r.big, k)
		}
		if r.maxValue > 0 && len(cp.Dump) > r.maxValue {
			h := sha256.Sum256(cp.Dump)
			cp.Size, cp.Hash, cp.Dump = int64(len(cp.Dump)), h[:], nil
		}
		r.batch.AddCheckpoint(cp)
	}
	return nil
}

// interval is how many changes key k may collect before a checkpoint.
func (r *recorder) interval(k dbKey) int {
	return r.every * min(1+r.big[k]/bigKey, maxStretch)
}

var errShadowBehind = errors.New("shadow did not reach the checkpoint offset in time")

// waitShadow polls ROLE until the shadow has applied the stream up to off.
// Forwarding is paused while we wait, so the shadow can't pass off.
func waitShadow(ctl *repl.Client, off int64) error {
	start := time.Now()
	lastMove := start
	last := int64(-2)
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
			// Still syncing (loading the snapshot) or moving: it is working.
			if string(v.Elems[3].Str) != "connected" || got != last {
				lastMove = time.Now()
				last = got
			}
		}
		now := time.Now()
		if now.Sub(lastMove) > shadowWaitTimeout || now.Sub(start) > shadowWaitMax {
			return fmt.Errorf("%w: %w (want %d, at %d after %v)", errShadowLost, errShadowBehind, off, last, now.Sub(start).Round(time.Millisecond))
		}
		time.Sleep(delay)
		delay = min(2*delay, time.Millisecond)
	}
}

// KeyFilter returns a Config.Record function: a key is recorded if it
// matches one of track (or track is empty) and none of skip. Patterns use
// Redis glob syntax (session:*, user:?:cart). It returns nil, meaning
// every key, if both are empty.
func KeyFilter(track, skip []string) func(key string) bool {
	if len(track) == 0 && len(skip) == 0 {
		return nil
	}
	return func(key string) bool {
		for _, p := range skip {
			if glob.Match(p, key) {
				return false
			}
		}
		if len(track) == 0 {
			return true
		}
		for _, p := range track {
			if glob.Match(p, key) {
				return true
			}
		}
		return false
	}
}
