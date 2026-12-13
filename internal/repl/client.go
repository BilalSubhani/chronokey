package repl

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"time"
)

// Client is a minimal request/reply client, used to control the shadow
// Valkey. It is not safe for concurrent use.
type Client struct {
	conn net.Conn
	r    *Reader
	w    *bufio.Writer
}

// DialClient connects to addr and logs in if user or password is set.
func DialClient(ctx context.Context, addr, user, password string) (*Client, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	ic := &idleConn{Conn: conn, idle: 30 * time.Second}
	c := &Client{conn: conn, r: NewReader(ic), w: bufio.NewWriter(ic)}
	switch {
	case user != "":
		_, err = c.Do("AUTH", user, password)
	case password != "":
		_, err = c.Do("AUTH", password)
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("auth: %w", err)
	}
	return c, nil
}

// Do sends a command and returns its reply. "-ERR" replies become errors.
func (c *Client) Do(args ...string) (Value, error) {
	if _, err := c.w.Write(AppendCommand(nil, args...)); err != nil {
		return Value{}, err
	}
	if err := c.w.Flush(); err != nil {
		return Value{}, err
	}
	v, err := c.r.ReadValue()
	if err != nil {
		return Value{}, err
	}
	if v.Kind == Error {
		return v, fmt.Errorf("%w: %s", ErrReply, v.Str)
	}
	return v, nil
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Pipeline sends several commands at once and returns their replies in
// order. Error replies are returned as values of Kind Error, not as errors.
func (c *Client) Pipeline(cmds [][]string) ([]Value, error) {
	for _, args := range cmds {
		if _, err := c.w.Write(AppendCommand(nil, args...)); err != nil {
			return nil, err
		}
	}
	if err := c.w.Flush(); err != nil {
		return nil, err
	}
	out := make([]Value, len(cmds))
	for i := range cmds {
		v, err := c.r.ReadValue()
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}
