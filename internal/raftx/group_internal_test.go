package raftx

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"

	"defios.com/internal/group"
)

// loopback listens on loopback and dials whatever address it is given.
type loopback struct{}

func (loopback) Listen(string, string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }
func (loopback) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}

// A connection carries on only between two ends of one Group.
func TestGroupTransportDropsAnotherGroupsConnection(t *testing.T) {
	ours, theirs := group.ID{1}, group.ID{2}
	l, err := groupTransport{Transport: loopback{}, gid: ours}.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	addr := l.Addr().String()

	for _, tc := range []struct {
		name string
		dial func() (net.Conn, error)
		ok   bool
	}{
		{"same Group", func() (net.Conn, error) {
			return groupTransport{Transport: loopback{}, gid: ours}.Dial(context.Background(), "tcp", addr)
		}, true},
		{"another Group", func() (net.Conn, error) {
			return groupTransport{Transport: loopback{}, gid: theirs}.Dial(context.Background(), "tcp", addr)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := tc.dial()
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err := c.Write([]byte("hi")); err != nil {
				t.Fatal(err)
			}
			in, err := l.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			buf := make([]byte, 2)
			_, err = io.ReadFull(in, buf)
			switch {
			case tc.ok && (err != nil || string(buf) != "hi"):
				t.Fatalf("read %q, %v; want hi", buf, err)
			case !tc.ok && !errors.Is(err, errOtherGroup):
				t.Fatalf("read %q, %v; want errOtherGroup", buf, err)
			}
		})
	}
}
