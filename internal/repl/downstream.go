package repl

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Downstream is a replica connected to Chronokey, with Chronokey acting as
// its primary. It is used for the shadow Valkey: Chronokey forwards the
// primary's snapshot and the exact bytes of its stream, so the shadow
// applies every write exactly as the primary did.
//
// The shadow is given the primary's replication ID and offsets, so its
// offsets (and its ACKs) line up byte for byte with the primary's.
type Downstream struct {
	conn net.Conn
	r    *Reader
	w    *bufio.Writer

	mark      []byte       // EOF mark of the snapshot being sent
	ackOffset atomic.Int64 // last offset the replica acknowledged
	ackErr    chan error   // the ACK reader's exit error
}

// errAuth means a peer tried to PSYNC without the right password.
var errAuth = errors.New("replica did not authenticate")

// handshakeTimeout bounds each handshake, so a peer that connects and
// stays silent can't block the real replica.
const handshakeTimeout = 10 * time.Second

// AcceptDownstream waits for a replica on ln, answers its handshake and
// returns once it has sent PSYNC. Call StartFullSync next.
//
// The replica must AUTH with password before PSYNC: whoever completes the
// handshake receives a full copy of the primary's data. Connections that
// fail the handshake are closed and Accept continues until ctx ends.
func AcceptDownstream(ctx context.Context, ln net.Listener, password string) (*Downstream, error) {
	if password == "" {
		return nil, errors.New("downstream password must not be empty")
	}
	stop := context.AfterFunc(ctx, func() { ln.Close() }) // unblocks Accept
	defer stop()

	var lastErr error
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil, errors.Join(ctx.Err(), lastErr)
			}
			return nil, err
		}
		d, err := newDownstream(conn, password)
		if err == nil {
			return d, nil
		}
		conn.Close()
		lastErr = fmt.Errorf("rejected replica %s: %w", conn.RemoteAddr(), err)
	}
}

func newDownstream(conn net.Conn, password string) (*Downstream, error) {
	ic := &idleConn{Conn: conn, idle: 60 * time.Second}
	d := &Downstream{conn: conn, r: NewReader(ic), w: bufio.NewWriter(ic), ackErr: make(chan error, 1)}
	d.ackOffset.Store(-1)

	// The whole handshake must finish in time, however slowly bytes trickle in.
	ic.hard = time.Now().Add(handshakeTimeout)
	err := d.handshake(password)
	ic.hard = time.Time{}
	if err != nil {
		return nil, fmt.Errorf("replica handshake: %w", err)
	}
	return d, nil
}

// handshake answers PING, AUTH and REPLCONF until PSYNC arrives. PSYNC is
// refused unless AUTH with the right password came first.
func (d *Downstream) handshake(password string) error {
	authed := false
	for {
		v, err := d.r.ReadValue()
		if err != nil {
			return err
		}
		args, err := stringArgs(v)
		if err != nil {
			return err
		}
		switch strings.ToUpper(args[0]) {
		case "PING":
			err = d.reply("+PONG\r\n")
		case "AUTH":
			// "AUTH <password>" or "AUTH <user> <password>"; the user is ignored.
			got := args[len(args)-1]
			if len(args) < 2 || subtle.ConstantTimeCompare([]byte(got), []byte(password)) != 1 {
				d.reply("-WRONGPASS invalid username-password pair\r\n")
				return errAuth
			}
			authed = true
			err = d.reply("+OK\r\n")
		case "REPLCONF":
			// The replica's port and capabilities; nothing to act on.
			err = d.reply("+OK\r\n")
		case "PSYNC", "SYNC":
			if !authed {
				d.reply("-NOAUTH Authentication required.\r\n")
				return errAuth
			}
			return nil // always answered with a full resync
		default:
			err = d.reply("-ERR command not supported during replica handshake\r\n")
		}
		if err != nil {
			return err
		}
	}
}

// StartFullSync tells the replica a full resync begins at the given
// replication ID and offset, and returns a writer for the snapshot payload.
// Call EndFullSync when the payload is complete.
//
// The payload is framed with an EOF mark, so its size need not be known in
// advance: it can be streamed straight from the primary.
func (d *Downstream) StartFullSync(replID string, offset int64) (io.Writer, error) {
	mark := make([]byte, 20)
	if _, err := rand.Read(mark); err != nil {
		return nil, err
	}
	d.mark = []byte(hex.EncodeToString(mark)) // 40 bytes
	header := fmt.Sprintf("+FULLRESYNC %s %d\r\n$EOF:%s\r\n", replID, offset, d.mark)
	if _, err := d.w.WriteString(header); err != nil {
		return nil, err
	}
	d.ackOffset.Store(offset)
	return d.w, nil
}

// EndFullSync ends the snapshot and starts reading the replica's ACKs.
// After this, forward the stream with Write.
func (d *Downstream) EndFullSync() error {
	if _, err := d.w.Write(d.mark); err != nil {
		return err
	}
	if err := d.w.Flush(); err != nil {
		return err
	}
	go func() { d.ackErr <- d.readAcks() }()
	return nil
}

// readAcks reads "REPLCONF ACK <offset> [FACK <offset>]" from the replica.
// While a replica loads a large snapshot it sends bare "\n" keepalives
// instead (about once a second); they are skipped.
func (d *Downstream) readAcks() error {
	for {
		if err := d.r.skipNewlines(); err != nil {
			return err
		}
		v, err := d.r.ReadValue()
		if err != nil {
			return err
		}
		args, err := stringArgs(v)
		if err != nil {
			return err
		}
		if len(args) >= 3 && strings.EqualFold(args[0], "REPLCONF") && strings.EqualFold(args[1], "ACK") {
			off, err := strconv.ParseInt(args[2], 10, 64)
			if err != nil {
				return fmt.Errorf("%w: bad ACK offset %q", ErrProtocol, args[2])
			}
			d.ackOffset.Store(off)
		}
	}
}

// Write forwards raw stream bytes. Call Flush when there is nothing more
// to send right away. Only one goroutine may write.
func (d *Downstream) Write(p []byte) (int, error) { return d.w.Write(p) }

// Flush sends buffered stream bytes.
func (d *Downstream) Flush() error { return d.w.Flush() }

// AckOffset returns the last offset the replica acknowledged, or -1 before
// a full resync started. Safe to call from any goroutine.
func (d *Downstream) AckOffset() int64 { return d.ackOffset.Load() }

// Err returns a channel that receives the error that ended the ACK reader,
// which means the replica disconnected or misbehaved.
func (d *Downstream) Err() <-chan error { return d.ackErr }

// Close closes the connection.
func (d *Downstream) Close() error { return d.conn.Close() }

func (d *Downstream) reply(s string) error {
	if _, err := d.w.WriteString(s); err != nil {
		return err
	}
	return d.w.Flush()
}

func stringArgs(v Value) ([]string, error) {
	if v.Kind != Array || len(v.Elems) == 0 {
		return nil, fmt.Errorf("%w: expected a command, got %q value", ErrProtocol, v.Kind)
	}
	args := make([]string, len(v.Elems))
	for i, e := range v.Elems {
		if e.Kind != BulkString || e.Null {
			return nil, fmt.Errorf("%w: command argument %d is not a bulk string", ErrProtocol, i)
		}
		args[i] = string(e.Str)
	}
	return args, nil
}
