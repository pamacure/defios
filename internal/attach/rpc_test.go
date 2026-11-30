package attach_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"defios.com/internal/attach"
)

var errNope = errors.New("nope")

// served is a Server answering h on one end of a pipe and a Client on the
// other; why the Server stopped arrives on stopped.
func served(t *testing.T, h attach.Handler) (*attach.Server, *attach.Client, <-chan error) {
	t.Helper()
	sc, cc := net.Pipe()
	srv := attach.NewServer(sc, nil)
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Serve(context.Background(), h) }()
	c := attach.NewClient(cc, nil)
	t.Cleanup(func() { c.Close() })
	return srv, c, stopped
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func handler(ctx context.Context, method string, args []json.RawMessage) (attach.Reply, error) {
	switch method {
	case "Echo":
		var s string
		json.Unmarshal(args[0], &s)
		return attach.Reply{Result: []json.RawMessage{raw(s), raw(len(s))}}, nil
	case "Fail":
		return attach.Reply{}, attach.ErrNotOverAttach
	case "Opaque":
		return attach.Reply{}, errNope
	case "Block":
		<-ctx.Done()
		return attach.Reply{}, ctx.Err()
	case "Count":
		return attach.Reply{Events: func(ctx context.Context, send func(json.RawMessage) error) error {
			for i := 0; ; i++ {
				if err := send(raw(i)); err != nil {
					return err
				}
				if i == 2 {
					<-ctx.Done() // stays open until closed
					return nil
				}
			}
		}}, nil
	}
	return attach.Reply{}, errors.New("no such method")
}

func TestACallCarriesItsArgumentsAndResults(t *testing.T) {
	_, c, _ := served(t, handler)
	var s string
	var n int
	if err := c.Call(context.Background(), "Echo", []any{"hello"}, &s, &n); err != nil || s != "hello" || n != 5 {
		t.Fatalf("Echo = %q, %d, %v", s, n, err)
	}
}

func TestACallsErrorComesBackTyped(t *testing.T) {
	_, c, _ := served(t, handler)
	if err := c.Call(context.Background(), "Fail", nil); !errors.Is(err, attach.ErrNotOverAttach) {
		t.Fatalf("Fail = %v; want ErrNotOverAttach", err)
	}
	err := c.Call(context.Background(), "Opaque", nil)
	var w *attach.WireError
	if !errors.As(err, &w) || w.Message != "nope" {
		t.Fatalf("Opaque = %v; want a WireError saying nope", err)
	}
}

func TestCancellingACallStopsItOnTheHost(t *testing.T) {
	_, c, _ := served(t, handler)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Call(ctx, "Block", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Block = %v", err)
	}
	// The connection still serves.
	var s string
	if err := c.Call(context.Background(), "Echo", []any{"after"}, &s); err != nil || s != "after" {
		t.Fatalf("Echo after = %q, %v", s, err)
	}
}

func TestAStreamDeliversItsEventsUntilClosed(t *testing.T) {
	_, c, _ := served(t, handler)
	ev, err := c.Stream(context.Background(), "Count", nil)
	if err != nil {
		t.Fatal(err)
	}
	for want := 0; want < 3; want++ {
		var n int
		got, err := ev.Next()
		if err != nil || json.Unmarshal(got, &n) != nil || n != want {
			t.Fatalf("event %d = %s, %v", want, got, err)
		}
	}
	ev.Close()
	if _, err := ev.Next(); err == nil {
		t.Fatal("Next after Close succeeded")
	}
	var s string
	if err := c.Call(context.Background(), "Echo", []any{"still"}, &s); err != nil || s != "still" {
		t.Fatalf("Echo after a stream = %q, %v", s, err)
	}
}

func TestEndingAnAttachTellsTheAttacherWhy(t *testing.T) {
	srv, c, stopped := served(t, handler)
	ev, err := c.Stream(context.Background(), "Count", nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.End(attach.ErrRevoked)
	if err := <-stopped; !errors.Is(err, attach.ErrRevoked) {
		t.Fatalf("Serve = %v; want ErrRevoked", err)
	}
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the client never saw the Attach end")
	}
	if !errors.Is(c.Err(), attach.ErrRevoked) {
		t.Fatalf("client Err = %v", c.Err())
	}
	for {
		if _, err := ev.Next(); err != nil {
			if !errors.Is(err, attach.ErrRevoked) {
				t.Fatalf("stream ended with %v", err)
			}
			break
		}
	}
	if err := c.Call(context.Background(), "Echo", []any{"x"}); !errors.Is(err, attach.ErrRevoked) {
		t.Fatalf("a call after the end = %v", err)
	}
}

func TestDetachingEndsTheServe(t *testing.T) {
	_, c, stopped := served(t, handler)
	c.Close()
	if err := <-stopped; !errors.Is(err, io.EOF) {
		t.Fatalf("Serve = %v; want EOF", err)
	}
}

// A call the attacher numbers 0, or by an ID still in use, is not a call
// the host can answer apart from the rest: it ends the Attach.
func TestACallWithABadIDDropsTheAttach(t *testing.T) {
	for _, ids := range [][]uint64{{0}, {1, 1}} {
		sc, cc := net.Pipe()
		srv := attach.NewServer(sc, nil)
		stopped := make(chan error, 1)
		go func() { stopped <- srv.Serve(context.Background(), handler) }()
		go func() {
			for {
				var f attach.Frame
				if attach.ReadFrame(cc, &f) != nil {
					return
				}
			}
		}()
		for _, id := range ids {
			attach.WriteFrame(cc, attach.Frame{ID: id, Method: "Block"})
		}
		select {
		case err := <-stopped:
			if err == nil || errors.Is(err, io.EOF) {
				t.Fatalf("IDs %v: Serve = %v; want a protocol error", ids, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("IDs %v: the Attach went on", ids)
		}
		cc.Close()
	}
}
