// Package capture connects the replica side to the command parser: it
// follows a primary's replication stream and emits every change.
package capture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

	// Snapshot receives the RDB payload of a full resync. nil discards it.
	Snapshot io.Writer

	Logger *slog.Logger
}

// Run follows the primary until ctx ends or the connection fails.
// It always does a full resync; resuming with +CONTINUE comes later.
func Run(ctx context.Context, cfg Config) error {
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	snap := cfg.Snapshot
	if snap == nil {
		snap = io.Discard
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

	res, err := rp.PSync("", -1, snap)
	if err != nil {
		return err
	}
	log.Info("synced with primary", "full", res.Full, "replid", res.ReplID,
		"offset", res.Offset, "snapshot_bytes", res.RDBBytes)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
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
