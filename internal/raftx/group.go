package raftx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"defios.com/internal/group"
)

// errOtherGroup is a connection to :4632 or :4633 that named another
// Group, or none, before anything else.
var errOtherGroup = errors.New("raftx: connection is for another Group")

// groupTransport opens every connection Raft and the forward gate make
// with the Group ID, and drops every one it accepts that does not begin
// with it. A Node presents one identity in each of its Groups, and Raft
// names voters by Node ID, so without this a Node serving one Group would
// take another Group's votes and entries from a Roster Node it shares the
// two with (ADR 0047).
type groupTransport struct {
	Transport
	gid group.ID
}

func (t groupTransport) Listen(network, addr string) (net.Listener, error) {
	l, err := t.Transport.Listen(network, addr)
	if err != nil {
		return nil, err
	}
	return groupListener{Listener: l, gid: t.gid}, nil
}

func (t groupTransport) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := t.Transport.Dial(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	if d, ok := ctx.Deadline(); ok {
		conn.SetWriteDeadline(d)
	}
	_, err = conn.Write(t.gid[:])
	conn.SetWriteDeadline(time.Time{})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("raftx: naming the Group to %s: %w", addr, err)
	}
	return conn, nil
}

type groupListener struct {
	net.Listener
	gid group.ID
}

// Accept hands the connection on at once: the Group ID is checked on its
// first Read, so one slow peer does not hold up the accept loop.
func (l groupListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &groupConn{Conn: conn, gid: l.gid}, nil
}

// groupConn reads the Group ID its dialer wrote before any Read returns.
type groupConn struct {
	net.Conn
	gid group.ID

	once sync.Once
	err  error
}

func (c *groupConn) Read(p []byte) (int, error) {
	c.once.Do(func() {
		var got group.ID
		if _, err := io.ReadFull(c.Conn, got[:]); err != nil {
			c.err = err
		} else if !bytes.Equal(got[:], c.gid[:]) {
			c.err = errOtherGroup
		}
		if c.err != nil {
			c.Conn.Close()
		}
	})
	if c.err != nil {
		return 0, c.err
	}
	return c.Conn.Read(p)
}
