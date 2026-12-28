package repl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ReplicaConfig says how to reach and log in to the primary.
type ReplicaConfig struct {
	Addr     string // host:port of the primary
	User     string // ACL user; empty means the default user
	Password string // empty means no AUTH

	// ListeningPort is reported with REPLCONF listening-port. The primary
	// only shows it in INFO replication. 0 means don't send it.
	ListeningPort int

	// IdleTimeout closes the connection if the primary sends nothing for
	// this long. The primary pings replicas every 10 s by default.
	IdleTimeout time.Duration
}

// SyncResult describes how the primary answered PSYNC.
type SyncResult struct {
	Full     bool   // true for +FULLRESYNC, false for +CONTINUE
	ReplID   string // the primary's replication ID
	Offset   int64  // replication offset the stream continues from
	RDBBytes int64  // snapshot size; 0 for a partial resync
}

// ErrReply is wrapped by errors the primary returned as "-ERR ..." replies.
var ErrReply = errors.New("primary replied with an error")

// Replica is a connection to a primary, seen from the replica side.
type Replica struct {
	conn net.Conn
	r    *Reader

	wmu sync.Mutex // guards w: ACKs are sent from their own goroutine
	w   *bufio.Writer

	replID string
	// The replication offset is base plus the bytes read since streamStart.
	base        int64
	streamStart int64
	// ackOffset is what ACKs report. The caller sets it once a command is
	// fully processed; it is read by the ACK goroutine.
	ackOffset atomic.Int64
}

// Dial connects to the primary, logs in and announces replica capabilities.
// Call PSync next.
func Dial(ctx context.Context, cfg ReplicaConfig) (*Replica, error) {
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = 60 * time.Second
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", cfg.Addr)
	if err != nil {
		return nil, err
	}
	ic := &idleConn{Conn: conn, idle: cfg.IdleTimeout}
	rp := &Replica{conn: conn, r: NewReader(ic), w: bufio.NewWriter(ic)}

	if err := rp.handshake(cfg); err != nil {
		conn.Close()
		return nil, err
	}
	return rp, nil
}

func (rp *Replica) handshake(cfg ReplicaConfig) error {
	// Log in first: a primary with requirepass answers anything else,
	// PING included, with NOAUTH.
	switch {
	case cfg.User != "":
		if _, err := rp.do("AUTH", cfg.User, cfg.Password); err != nil {
			return fmt.Errorf("auth: %w", err)
		}
	case cfg.Password != "":
		if _, err := rp.do("AUTH", cfg.Password); err != nil {
			return fmt.Errorf("auth: %w", err)
		}
	}
	if _, err := rp.do("PING"); err != nil {
		return fmt.Errorf("ping: %w", err)
	}
	if cfg.ListeningPort > 0 {
		if _, err := rp.do("REPLCONF", "listening-port", strconv.Itoa(cfg.ListeningPort)); err != nil {
			return fmt.Errorf("replconf listening-port: %w", err)
		}
	}
	// eof: we accept diskless "$EOF:<mark>" snapshots.
	// psync2: we understand replication ID changes after failover.
	if _, err := rp.do("REPLCONF", "capa", "eof", "capa", "psync2"); err != nil {
		return fmt.Errorf("replconf capa: %w", err)
	}
	return nil
}

// SnapshotFunc is called on a full resync, after the primary has said
// where the stream starts and before the snapshot arrives. It returns
// where to copy the snapshot payload; nil discards it.
type SnapshotFunc func(SyncResult) (io.Writer, error)

// PSync asks the primary for the stream. replID and offset are the last
// replication ID and offset this replica processed; pass "" and -1 the
// first time. On a full resync, snapshot (which may be nil) chooses where
// the payload goes.
func (rp *Replica) PSync(replID string, offset int64, snapshot SnapshotFunc) (SyncResult, error) {
	if replID == "" {
		replID, offset = "?", -2 // sends "PSYNC ? -1"
	}
	// The primary expects the offset of the next byte we want.
	if err := rp.send("PSYNC", replID, strconv.FormatInt(offset+1, 10)); err != nil {
		return SyncResult{}, fmt.Errorf("psync: %w", err)
	}
	// With diskless sync the primary may wait (repl-diskless-sync-delay)
	// before replying, sending "\n" keepalives meanwhile.
	if err := rp.r.skipNewlines(); err != nil {
		return SyncResult{}, fmt.Errorf("psync: %w", err)
	}
	v, err := rp.r.ReadValue()
	if err != nil {
		return SyncResult{}, fmt.Errorf("psync: %w", err)
	}
	if v.Kind == Error {
		return SyncResult{}, fmt.Errorf("psync: %w: %s", ErrReply, v.Str)
	}
	if v.Kind != SimpleString {
		return SyncResult{}, fmt.Errorf("%w: unexpected PSYNC reply %+v", ErrProtocol, v)
	}
	fields := strings.Fields(string(v.Str))

	var res SyncResult
	switch {
	case len(fields) == 3 && fields[0] == "FULLRESYNC":
		off, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return SyncResult{}, fmt.Errorf("%w: bad FULLRESYNC offset %q", ErrProtocol, fields[2])
		}
		res = SyncResult{Full: true, ReplID: fields[1], Offset: off}
		var w io.Writer = io.Discard
		if snapshot != nil {
			if w, err = snapshot(res); err != nil {
				return SyncResult{}, err
			}
			if w == nil {
				w = io.Discard
			}
		}
		n, err := rp.r.ReadRDB(w)
		if err != nil {
			return SyncResult{}, fmt.Errorf("reading RDB after %d bytes: %w", n, err)
		}
		res.RDBBytes = n

	case len(fields) >= 1 && fields[0] == "CONTINUE":
		// "+CONTINUE <new id>" after a failover, plain "+CONTINUE" otherwise.
		res = SyncResult{ReplID: replID, Offset: offset}
		if len(fields) == 2 {
			res.ReplID = fields[1]
		}

	default:
		return SyncResult{}, fmt.Errorf("%w: unexpected PSYNC reply %q", ErrProtocol, v.Str)
	}

	rp.replID, rp.base, rp.streamStart = res.ReplID, res.Offset, rp.r.Offset()
	rp.ackOffset.Store(res.Offset)
	return res, nil
}

// ReplID returns the primary's replication ID from the last PSync.
func (rp *Replica) ReplID() string { return rp.replID }

// StreamOffset returns the replication offset just after the last command
// read. Only the reading goroutine may call it.
func (rp *Replica) StreamOffset() int64 { return rp.base + rp.r.Offset() - rp.streamStart }

// SetAckOffset sets the offset that ACKs report. Set it only to offsets
// that are fully processed and safe to resume from (not inside MULTI/EXEC).
// Safe to call from any goroutine.
func (rp *Replica) SetAckOffset(off int64) { rp.ackOffset.Store(off) }

// AckOffset returns the offset that ACKs report.
func (rp *Replica) AckOffset() int64 { return rp.ackOffset.Load() }

// ReadCommand reads the next command from the replication stream.
// Raw returns its exact bytes until the next call. Only one goroutine
// may read.
func (rp *Replica) ReadCommand() (Value, error) { return rp.r.ReadValue() }

// Buffered returns how many stream bytes have arrived but are not read yet.
func (rp *Replica) Buffered() int { return rp.r.Buffered() }

// Raw returns the exact bytes of the command last returned by ReadCommand.
func (rp *Replica) Raw() []byte { return rp.r.Raw() }

// Ack tells the primary how far we have processed the stream.
func (rp *Replica) Ack() error {
	return rp.send("REPLCONF", "ACK", strconv.FormatInt(rp.AckOffset(), 10))
}

// AckEvery sends an ACK every interval until ctx ends or a send fails.
// Run it in its own goroutine after PSync.
//
// This is required, not optional: after a diskless snapshot the primary
// starts the stream only on an ACK it receives once it has finished the
// transfer, so a single early ACK can be ignored. The primary also uses
// ACKs to tell whether the replica is alive and how far behind it is.
//
// For the first second or two the ACKs go out every 50 ms: an ACK sent
// before the primary has noticed the transfer ended is ignored, and every
// write made until the next one is held back, then arrives late in one
// burst (with one receive time).
func (rp *Replica) AckEvery(ctx context.Context, interval time.Duration) error {
	fast := time.NewTicker(ackFast)
	defer fast.Stop()
	fastUntil := time.Now().Add(ackFastFor)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := rp.Ack(); err != nil {
			return err
		}
		var fastC <-chan time.Time
		if time.Now().Before(fastUntil) {
			fastC = fast.C
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-fastC:
		case <-t.C:
		}
	}
}

const (
	ackFast    = 50 * time.Millisecond
	ackFastFor = 2 * time.Second
)

// Close closes the connection.
func (rp *Replica) Close() error { return rp.conn.Close() }

// Do sends a command and returns its reply. Use it only before PSync, while
// the connection is still request/reply. "-ERR" replies become errors.
func (rp *Replica) Do(args ...string) (Value, error) { return rp.do(args...) }

// do sends a command and reads one reply. "-ERR" replies become errors.
func (rp *Replica) do(args ...string) (Value, error) {
	if err := rp.send(args...); err != nil {
		return Value{}, err
	}
	v, err := rp.r.ReadValue()
	if err != nil {
		return Value{}, err
	}
	if v.Kind == Error {
		return v, fmt.Errorf("%w: %s", ErrReply, v.Str)
	}
	return v, nil
}

func (rp *Replica) send(args ...string) error {
	rp.wmu.Lock()
	defer rp.wmu.Unlock()
	if _, err := rp.w.Write(AppendCommand(nil, args...)); err != nil {
		return err
	}
	return rp.w.Flush()
}

// idleConn sets a fresh deadline before every read and write, so a silent
// peer is detected without limiting how long a large snapshot may take.
// If hard is set, deadlines never go past it.
type idleConn struct {
	net.Conn
	idle time.Duration
	hard time.Time
}

func (c *idleConn) deadline() time.Time {
	d := time.Now().Add(c.idle)
	if !c.hard.IsZero() && c.hard.Before(d) {
		return c.hard
	}
	return d
}

func (c *idleConn) Read(p []byte) (int, error) {
	c.Conn.SetReadDeadline(c.deadline())
	return c.Conn.Read(p)
}

func (c *idleConn) Write(p []byte) (int, error) {
	c.Conn.SetWriteDeadline(c.deadline())
	return c.Conn.Write(p)
}
