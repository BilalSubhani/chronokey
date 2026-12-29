// Package capture connects the replica side to the command parser: it
// follows a primary's replication stream and emits every change.
package capture

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/BilalSubhani/chronokey/internal/parse"
	"github.com/BilalSubhani/chronokey/internal/repl"
	"github.com/BilalSubhani/chronokey/internal/store"
)

// Config configures a capture run.
type Config struct {
	Replica repl.ReplicaConfig

	// OnChange, if set, is called for every change, in stream order.
	// Returning an error stops the run.
	OnChange func(parse.Change) error

	// Store, if set, receives every change and the checkpoints values are
	// rebuilt from. It needs Shadow.
	Store *store.Store
	// CheckpointEvery is how many replayable changes a key may collect
	// before a fresh checkpoint. 0 means DefaultCheckpointEvery.
	CheckpointEvery int
	// Record, if set, decides which keys the store keeps history for (see
	// KeyFilter). Other keys are still forwarded to the shadow.
	Record func(key string) bool
	// MaxValue caps the size of what is stored per change and checkpoint,
	// in bytes (0: no cap). A command with larger arguments is stored
	// without them, and a larger value keeps only its size and hash.
	MaxValue int
	// CanReplay, if set, says whether the scratch can run a command (by
	// lower-case name). Changes made with other commands, say ones newer
	// than the scratch, get a checkpoint right after them instead of being
	// replayed on rebuild.
	CanReplay func(cmd string) bool
	// Retention, if set, removes history older than it says, in the
	// background.
	Retention *Retention
	// Paused, if set and returning true, stops storing history (for
	// example when the disk is nearly full). The shadow still gets
	// everything; a barrier marks the gap.
	Paused func() bool

	// OnSync, if set, is called after every successful PSYNC: once at the
	// start and again after each reconnect.
	OnSync func(repl.SyncResult)

	// Shadow, if set, is made a replica of Chronokey and receives the
	// primary's snapshot and stream unchanged.
	Shadow *ShadowConfig

	Logger *slog.Logger
}

// ShadowConfig says how to reach the shadow Valkey and how it reaches us.
type ShadowConfig struct {
	Addr     string // host:port Chronokey uses to control the shadow
	User     string
	Password string

	// Listen is where Chronokey accepts the shadow's replication
	// connection. Default "127.0.0.1:0" (any free port, local only).
	Listen string
	// Advertise is the host:port sent to the shadow in REPLICAOF.
	// Default: the address Listen ended up on.
	Advertise string
}

// Reconnect delays: doubled after each failed attempt, reset after a
// successful sync.
const (
	minBackoff = 500 * time.Millisecond
	maxBackoff = 30 * time.Second
)

// errShadowLost marks a failure of the shadow connection. The shadow can
// only be rebuilt from a fresh snapshot, so the next attempt does a full
// resync.
var errShadowLost = errors.New("shadow connection lost")

// errStop wraps errors that must not be retried, such as an OnChange error.
type errStop struct{ err error }

func (e errStop) Error() string { return e.err.Error() }
func (e errStop) Unwrap() error { return e.err }

// state is what survives a reconnect.
type state struct {
	replID string        // "" forces a full resync
	parser *parse.Parser // holds the safe offset and selected database
	shadow *repl.Downstream
	rec    *recorder // nil without a store
	syncs  int
}

// Run follows the primary until ctx ends or a non-retryable error occurs.
// When the connection drops it reconnects and resumes from the last safe
// offset with a partial resync (+CONTINUE), so no change is missed or
// repeated. If the primary can't resume, it falls back to a full resync.
func Run(ctx context.Context, cfg Config) error {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	log := cfg.Logger
	st := &state{}
	if cfg.Store != nil {
		if cfg.Shadow == nil {
			return errors.New("recording to a store needs a shadow")
		}
		rec, err := newRecorder(cfg.Store, cfg.CheckpointEvery, cfg.Record, cfg.MaxValue)
		if err != nil {
			return err
		}
		rec.paused = cfg.Paused
		rec.canReplay = cfg.CanReplay
		st.rec = rec
		if cfg.Retention != nil {
			sctx, stop := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() {
				defer close(done)
				sweeper(sctx, cfg.Store, rec, cfg.Retention, log)
			}()
			// The caller may close the store once Run returns.
			defer func() { stop(); <-done }()
		}
	}
	defer func() {
		if st.shadow != nil {
			st.shadow.Close()
		}
	}()

	backoff := minBackoff
	for {
		synced, err := runOnce(ctx, cfg, st)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retryable(err) {
			return err
		}
		if errors.Is(err, errShadowLost) {
			// The shadow can only be rebuilt from a new snapshot.
			if st.shadow != nil {
				st.shadow.Close()
			}
			st.shadow, st.replID = nil, ""
		}
		if synced {
			backoff = minBackoff
		}
		log.Warn("lost connection, reconnecting", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, maxBackoff)
	}
}

// retryable reports whether err is a network failure worth reconnecting
// for. Refused logins, missing permissions, protocol errors and OnChange
// errors would fail again the same way.
func retryable(err error) bool {
	var stop errStop
	if errors.As(err, &stop) || errors.Is(err, repl.ErrReply) || errors.Is(err, repl.ErrProtocol) {
		return false
	}
	var ne net.Error
	return errors.Is(err, errShadowLost) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &ne)
}

// runOnce connects, syncs and follows the stream until something fails.
// synced reports whether PSYNC succeeded, which resets the backoff.
func runOnce(ctx context.Context, cfg Config, st *state) (synced bool, err error) {
	log := cfg.Logger

	rp, err := repl.Dial(ctx, cfg.Replica)
	if err != nil {
		return false, fmt.Errorf("connecting to primary: %w", err)
	}
	defer rp.Close()

	if cfg.Shadow != nil {
		if err := checkShadow(ctx, *cfg.Shadow, rp); err != nil {
			return false, err
		}
	}
	table, err := loadTable(ctx, cfg, rp)
	if err != nil {
		return false, err
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	// On a full resync the shadow is (re)built from the primary's snapshot,
	// streamed straight into it. This runs after the primary has answered
	// +FULLRESYNC and before the snapshot arrives.
	var snapshot repl.SnapshotFunc
	if cfg.Shadow != nil {
		snapshot = func(res repl.SyncResult) (io.Writer, error) {
			if st.shadow != nil {
				st.shadow.Close()
				st.shadow = nil
			}
			d, err := connectShadow(ctx, *cfg.Shadow, log)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", errShadowLost, err)
			}
			st.shadow = d
			return d.StartFullSync(res.ReplID, res.Offset)
		}
	}

	replID, offset := "", int64(-1)
	if st.replID != "" && st.parser != nil {
		replID, offset = st.replID, st.parser.SafeOffset()
	}
	res, err := rp.PSync(replID, offset, snapshot)
	if err != nil {
		return false, err
	}
	if cfg.OnSync != nil {
		cfg.OnSync(res)
	}
	st.syncs++
	if st.rec != nil {
		defer func() {
			if cerr := st.rec.commit(); cerr != nil && err == nil {
				err = errStop{cerr}
			}
		}()
		if err := st.rec.synced(res, st.syncs == 1); err != nil {
			return true, errStop{err}
		}
	}

	if res.Full {
		if st.parser != nil {
			log.Warn("primary could not resume; did a full resync. "+
				"Changes made while disconnected are not in the log",
				"offset", res.Offset)
		}
		st.parser = parse.NewParser(table, res.Offset)
		if st.shadow != nil {
			if err := st.shadow.EndFullSync(); err != nil {
				return true, fmt.Errorf("%w: %w", errShadowLost, err)
			}
		}
	} else {
		st.parser.Resume(table)
	}
	st.replID = res.ReplID
	log.Info("synced with primary", "full", res.Full, "replid", res.ReplID,
		"offset", res.Offset, "snapshot_bytes", res.RDBBytes)

	shadow := st.shadow
	// The recorder controls the shadow over a normal client connection:
	// ROLE to see how far it has applied the stream, DUMP for checkpoints.
	var ctl *repl.Client
	if st.rec != nil {
		ctl, err = repl.DialClient(ctx, cfg.Shadow.Addr, cfg.Shadow.User, cfg.Shadow.Password)
		if err != nil {
			return true, fmt.Errorf("%w: control connection: %w", errShadowLost, err)
		}
		defer ctl.Close()
	}
	if shadow != nil {
		go func() {
			select {
			case err := <-shadow.Err():
				cancel(fmt.Errorf("%w: %w", errShadowLost, err))
			case <-ctx.Done():
			}
		}()
	}

	ackErr := make(chan error, 1)
	go func() { ackErr <- rp.AckEvery(ctx, time.Second) }()
	// Closing the connection is the only way to interrupt a blocked read.
	go func() { <-ctx.Done(); rp.Close() }()

	return true, follow(ctx, cfg, rp, st.parser, shadow, st.rec, ctl, ackErr)
}

// follow reads the stream, forwards it to the shadow, records it and emits
// changes.
func follow(ctx context.Context, cfg Config, rp *repl.Replica, p *parse.Parser,
	shadow *repl.Downstream, rec *recorder, ctl *repl.Client, ackErr <-chan error) error {

	// Bytes for the shadow are held until the safe offset reaches them, so
	// the shadow never sees part of a transaction that a reconnect would
	// send again. See decision 0008.
	var pending []byte
	prevSafe := p.SafeOffset()
	var lastTime time.Time

	for {
		v, err := rp.ReadCommand()
		if err != nil {
			// Units already read must reach the shadow and the store before
			// we resume from the safe offset, or a reconnect would skip them.
			if rec != nil {
				if ferr := rec.flush(shadow, ctl); ferr != nil {
					return errors.Join(err, ferr)
				}
				if ferr := rec.commit(); ferr != nil {
					return errors.Join(err, errStop{ferr})
				}
			}
			select {
			case <-ctx.Done():
				// A cancel with a cause (shadow lost) is retryable; a plain
				// cancel means the caller is stopping.
				if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
					return cause
				}
				return ctx.Err()
			case aerr := <-ackErr:
				return errors.Join(err, aerr)
			default:
				return fmt.Errorf("reading stream at offset %d: %w", rp.StreamOffset(), err)
			}
		}
		args, err := commandArgs(v)
		if err != nil {
			return fmt.Errorf("at offset %d: %w", rp.StreamOffset(), err)
		}
		off := rp.StreamOffset()
		if shadow != nil {
			pending = append(pending, rp.Raw()...)
		}

		// Receive times never go backwards, even if the clock does.
		now := time.Now()
		if now.Before(lastTime) {
			now = lastTime
		}
		lastTime = now

		changes, err := p.Feed(args, off, now)
		if err != nil {
			return errStop{err}
		}
		if cfg.OnChange != nil {
			for _, c := range changes {
				if err := cfg.OnChange(c); err != nil {
					return errStop{err}
				}
			}
		}
		safe := p.SafeOffset()

		if shadow != nil && safe == off && len(pending) > 0 {
			// Batch while more input is already waiting: units are queued and
			// processed together, so checkpoints need few pauses.
			flushNow := rp.Buffered() == 0
			if rec != nil {
				if rec.add(changes, prevSafe, off, pending) {
					flushNow = true
				}
				if flushNow {
					if err := rec.flush(shadow, ctl); err != nil {
						return err
					}
				}
			} else if _, err := shadow.Write(pending); err != nil {
				return fmt.Errorf("%w: %w", errShadowLost, err)
			}
			pending = pending[:0]
			if flushNow {
				if err := shadow.Flush(); err != nil {
					return fmt.Errorf("%w: %w", errShadowLost, err)
				}
				if rec != nil {
					if err := rec.commit(); err != nil {
						return errStop{err}
					}
				}
			}
		}
		if safe == off {
			prevSafe = off
		}
		// Acknowledge only what is forwarded and (if recording) stored.
		rp.SetAckOffset(safe)

		// The primary asks for an immediate ACK with REPLCONF GETACK
		// (for example for the WAIT command). Answer after counting the
		// GETACK itself, as real replicas do.
		if isGetAck(args) {
			if err := rp.Ack(); err != nil {
				return err
			}
		}
	}
}

// connectShadow listens for the shadow, tells it to replicate from us with
// REPLICAOF and waits for its PSYNC.
func connectShadow(ctx context.Context, cfg ShadowConfig, log *slog.Logger) (*repl.Downstream, error) {
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, err
	}
	defer ln.Close() // one shadow per sync; it stays connected after Accept
	adv := cfg.Advertise
	if adv == "" {
		adv = ln.Addr().String()
	}
	host, port, err := net.SplitHostPort(adv)
	if err != nil {
		return nil, errStop{fmt.Errorf("advertise address %q: %w", adv, err)}
	}

	ctl, err := repl.DialClient(ctx, cfg.Addr, cfg.User, cfg.Password)
	if err != nil {
		return nil, err
	}
	defer ctl.Close()

	// Whoever completes the replication handshake gets a full copy of the
	// primary's data, so the shadow must log in with a fresh random
	// password. It is never stored or logged. See decision 0009.
	pw := make([]byte, 32)
	if _, err := rand.Read(pw); err != nil {
		return nil, err
	}
	password := hex.EncodeToString(pw)
	if _, err := ctl.Do("CONFIG", "SET", "masterauth", password); err != nil {
		return nil, errStop{fmt.Errorf("setting masterauth: %w", err)}
	}
	if _, err := ctl.Do("REPLICAOF", host, port); err != nil {
		return nil, errStop{fmt.Errorf("REPLICAOF %s %s: %w", host, port, err)}
	}
	log.Info("shadow told to replicate from chronokey", "shadow", cfg.Addr, "advertise", adv)

	actx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return repl.AcceptDownstream(actx, ln, password)
}

// commandArgs checks that v is an array of bulk strings, the only form the
// replication stream uses, and returns the arguments.
func commandArgs(v repl.Value) ([][]byte, error) {
	if v.Kind != repl.Array || len(v.Elems) == 0 {
		return nil, fmt.Errorf("%w: expected a command, got %q value", repl.ErrProtocol, v.Kind)
	}
	args := make([][]byte, len(v.Elems))
	for i, e := range v.Elems {
		if e.Kind != repl.BulkString || e.Null {
			return nil, fmt.Errorf("%w: command argument %d is not a bulk string", repl.ErrProtocol, i)
		}
		args[i] = e.Str
	}
	return args, nil
}

func isGetAck(args [][]byte) bool {
	return len(args) >= 2 && bytes.EqualFold(args[0], []byte("REPLCONF")) &&
		bytes.EqualFold(args[1], []byte("GETACK"))
}

// loadTable loads the command table that says which arguments are keys.
// The key specs come from the primary itself, so they match its version
// and modules. Reloaded on every connect: the primary may have been
// upgraded. Needs the "command|info" permission.
//
// Before Redis 7.0 the primary has no key specs; the shadow (Valkey 8.1+)
// knows every command those versions have, so its table is used instead.
func loadTable(ctx context.Context, cfg Config, rp *repl.Replica) (*parse.Table, error) {
	info, err := rp.Do("COMMAND", "INFO")
	if err != nil {
		return nil, fmt.Errorf("loading command table: %w", err)
	}
	table, err := parse.NewTable(info)
	if !errors.Is(err, parse.ErrNoKeySpecs) {
		if err != nil {
			return nil, errStop{err}
		}
		return table, nil
	}
	if cfg.Shadow == nil {
		return nil, errStop{fmt.Errorf("%w: Chronokey needs a shadow to read its commands", err)}
	}
	c, err := repl.DialClient(ctx, cfg.Shadow.Addr, cfg.Shadow.User, cfg.Shadow.Password)
	if err != nil {
		return nil, fmt.Errorf("%w: loading command table from the shadow: %w", errShadowLost, err)
	}
	defer c.Close()
	if info, err = c.Do("COMMAND", "INFO"); err != nil {
		return nil, fmt.Errorf("%w: loading command table from the shadow: %w", errShadowLost, err)
	}
	if table, err = parse.NewTable(info); err != nil {
		return nil, errStop{fmt.Errorf("command table from the shadow: %w", err)}
	}
	cfg.Logger.Info("the primary has no key specs (Redis before 7.0): using the shadow's command table")
	return table, nil
}
