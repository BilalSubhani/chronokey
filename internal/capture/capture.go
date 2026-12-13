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
)

// Config configures a capture run.
type Config struct {
	Replica repl.ReplicaConfig

	// OnChange is called for every change, in stream order. Returning an
	// error stops the run.
	OnChange func(parse.Change) error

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

// Run follows the primary until ctx ends or the connection fails.
// It always does a full resync; resuming with +CONTINUE comes later.
func Run(ctx context.Context, cfg Config) error {
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	rp, err := repl.Dial(ctx, cfg.Replica)
	if err != nil {
		return fmt.Errorf("connecting to primary: %w", err)
	}
	defer rp.Close()

	// The key specs come from the primary itself, so they match its version
	// and modules. Needs the "command|info" permission.
	info, err := rp.Do("COMMAND", "INFO")
	if err != nil {
		return fmt.Errorf("loading command table: %w", err)
	}
	table, err := parse.NewTable(info)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	// The shadow connects before we PSYNC, so the primary's snapshot can be
	// streamed straight into it without being stored.
	var shadow *repl.Downstream
	var snapshot repl.SnapshotFunc
	if cfg.Shadow != nil {
		shadow, err = connectShadow(ctx, *cfg.Shadow, log)
		if err != nil {
			return fmt.Errorf("shadow: %w", err)
		}
		defer shadow.Close()
		snapshot = func(res repl.SyncResult) (io.Writer, error) {
			return shadow.StartFullSync(res.ReplID, res.Offset)
		}
	}

	res, err := rp.PSync("", -1, snapshot)
	if err != nil {
		return err
	}
	log.Info("synced with primary", "full", res.Full, "replid", res.ReplID,
		"offset", res.Offset, "snapshot_bytes", res.RDBBytes)
	if shadow != nil {
		if err := shadow.EndFullSync(); err != nil {
			return fmt.Errorf("shadow: %w", err)
		}
		go func() { cancel(fmt.Errorf("shadow disconnected: %w", <-shadow.Err())) }()
	}
	ackErr := make(chan error, 1)
	go func() { ackErr <- rp.AckEvery(ctx, time.Second) }()
	// Closing the connection is the only way to interrupt a blocked read.
	go func() { <-ctx.Done(); rp.Close() }()

	p := parse.NewParser(table, res.Offset)
	for {
		v, err := rp.ReadCommand()
		if err != nil {
			select {
			case <-ctx.Done():
				return context.Cause(ctx)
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

		// Forward the exact bytes, batching while more input is waiting.
		if shadow != nil {
			if _, err := shadow.Write(rp.Raw()); err != nil {
				return fmt.Errorf("shadow: %w", err)
			}
			if rp.Buffered() == 0 {
				if err := shadow.Flush(); err != nil {
					return fmt.Errorf("shadow: %w", err)
				}
			}
		}

		changes, err := p.Feed(args, off, time.Now())
		if err != nil {
			return err
		}
		for _, c := range changes {
			if err := cfg.OnChange(c); err != nil {
				return err
			}
		}
		rp.SetAckOffset(p.SafeOffset())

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
	defer ln.Close() // one shadow per run; it stays connected after Accept
	adv := cfg.Advertise
	if adv == "" {
		adv = ln.Addr().String()
	}
	host, port, err := net.SplitHostPort(adv)
	if err != nil {
		return nil, fmt.Errorf("advertise address %q: %w", adv, err)
	}

	ctl, err := repl.DialClient(ctx, cfg.Addr, cfg.User, cfg.Password)
	if err != nil {
		return nil, err
	}
	defer ctl.Close()

	// Whoever completes the replication handshake gets a full copy of the
	// primary's data, so the shadow must log in with a fresh random
	// password. It is never stored or logged.
	pw := make([]byte, 32)
	if _, err := rand.Read(pw); err != nil {
		return nil, err
	}
	password := hex.EncodeToString(pw)
	if _, err := ctl.Do("CONFIG", "SET", "masterauth", password); err != nil {
		return nil, fmt.Errorf("setting masterauth: %w", err)
	}
	if _, err := ctl.Do("REPLICAOF", host, port); err != nil {
		return nil, fmt.Errorf("REPLICAOF %s %s: %w", host, port, err)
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
		return nil, fmt.Errorf("expected a command, got %q value", v.Kind)
	}
	args := make([][]byte, len(v.Elems))
	for i, e := range v.Elems {
		if e.Kind != repl.BulkString || e.Null {
			return nil, fmt.Errorf("command argument %d is not a bulk string", i)
		}
		args[i] = e.Str
	}
	return args, nil
}

func isGetAck(args [][]byte) bool {
	return len(args) >= 2 && bytes.EqualFold(args[0], []byte("REPLCONF")) &&
		bytes.EqualFold(args[1], []byte("GETACK"))
}
