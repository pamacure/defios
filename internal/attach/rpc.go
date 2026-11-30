package attach

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Frame is one message of an open Attach, either way.
//
// A call is {id, method, args}; the host answers {id, result} or {id,
// error}. A call that opens a stream is answered {id, result} too, then
// {id, event} for each event and {id, end} once it ends, with an error if
// it failed. The attacher sends {id, cancel} to give up a call or close a
// stream, and {id: 0, detach} before it closes the connection, so the host
// knows the end was meant whatever the connection does as it closes.
// {id: 0, error} from the host ends the Attach, saying why.
type Frame struct {
	ID     uint64            `json:"id"`
	Method string            `json:"method,omitempty"`
	Args   []json.RawMessage `json:"args,omitempty"`
	Cancel bool              `json:"cancel,omitempty"`
	Detach bool              `json:"detach,omitempty"`
	Result []json.RawMessage `json:"result,omitempty"`
	Event  json.RawMessage   `json:"event,omitempty"`
	End    bool              `json:"end,omitempty"`
	Error  *WireError        `json:"error,omitempty"`
}

// Reply is what a Handler answers a call with: its results, and for a call
// that opens a stream, Events, which sends each event until it ends or ctx
// is done, when the attacher closed it or the Attach ended.
type Reply struct {
	Result []json.RawMessage
	Events func(ctx context.Context, send func(json.RawMessage) error) error
}

// Handler answers one call. ctx ends when the attacher gives the call up
// or the Attach ends.
type Handler func(ctx context.Context, method string, args []json.RawMessage) (Reply, error)

// Server is the host's side of an open Attach.
type Server struct {
	conn   net.Conn
	encode func(error) *WireError

	wmu sync.Mutex // serializes writes

	mu    sync.Mutex
	calls map[uint64]context.CancelFunc

	endOnce sync.Once
	endErr  error
	ended   chan struct{}
}

// NewServer serves an Attach on conn, whose handshake is done. encode puts
// a call's error on the wire; nil is EncodeError.
func NewServer(conn net.Conn, encode func(error) *WireError) *Server {
	if encode == nil {
		encode = EncodeError
	}
	return &Server{conn: conn, encode: encode, calls: map[uint64]context.CancelFunc{}, ended: make(chan struct{})}
}

// endWriteTimeout bounds telling the attacher why its Attach ends.
const endWriteTimeout = 5 * time.Second

// End ends the Attach, telling the attacher err. Serve then returns err.
func (s *Server) End(err error) {
	s.endOnce.Do(func() {
		s.endErr = err
		close(s.ended)
		s.conn.SetWriteDeadline(time.Now().Add(endWriteTimeout))
		s.write(Frame{Error: s.encode(err)})
		s.conn.Close()
	})
}

// write sends f, one writer at a time.
func (s *Server) write(f Frame) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return WriteFrame(s.conn, f)
}

// Serve answers calls with h until the Attach ends, and returns how: the
// error End was given, ErrHostStopped once ctx ends (the host stopped
// serving, and says so to the attacher), io.EOF when the attacher closed
// the connection, or the error that broke it. Every call has returned by
// then.
func (s *Server) Serve(ctx context.Context, h Handler) error {
	stop := context.AfterFunc(ctx, func() { s.End(ErrHostStopped) })
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	var why error
	for {
		var f Frame
		if err := ReadFrame(s.conn, &f); err != nil {
			why = err
			break
		}
		if f.Detach {
			why = io.EOF
			break
		}
		if f.Cancel {
			s.mu.Lock()
			if c := s.calls[f.ID]; c != nil {
				c()
			}
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		_, inUse := s.calls[f.ID]
		s.mu.Unlock()
		if f.ID == 0 || inUse {
			why = fmt.Errorf("attach: a call with ID %d, which is 0 or in use", f.ID)
			break
		}
		cctx, ccancel := context.WithCancel(ctx)
		s.mu.Lock()
		s.calls[f.ID] = ccancel
		s.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.calls, f.ID)
				s.mu.Unlock()
				ccancel()
			}()
			s.answer(cctx, h, f)
		}()
	}
	cancel()
	s.conn.Close()
	wg.Wait()
	select {
	case <-s.ended:
		return s.endErr
	default:
	}
	return why
}

// answer runs one call with h and sends its answer, then any stream's
// events and end.
func (s *Server) answer(ctx context.Context, h Handler, f Frame) {
	rep, err := h(ctx, f.Method, f.Args)
	if err != nil {
		s.write(Frame{ID: f.ID, Error: s.encode(err)})
		return
	}
	if err := s.write(Frame{ID: f.ID, Result: rep.Result}); err != nil || rep.Events == nil {
		return
	}
	err = rep.Events(ctx, func(ev json.RawMessage) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.write(Frame{ID: f.ID, Event: ev})
	})
	end := Frame{ID: f.ID, End: true}
	if err != nil && ctx.Err() == nil {
		end.Error = s.encode(err)
	}
	s.write(end)
}

// Client is the attacher's side of an open Attach.
type Client struct {
	conn   net.Conn
	decode func(*WireError) error

	wmu sync.Mutex

	mu      sync.Mutex
	next    uint64
	pending map[uint64]*inbox

	failOnce sync.Once
	err      error
	done     chan struct{}
}

// NewClient calls over conn, whose handshake is done. decode maps an error
// from the wire back to the typed error it stands for; nil is
// (*WireError).Err.
func NewClient(conn net.Conn, decode func(*WireError) error) *Client {
	if decode == nil {
		decode = (*WireError).Err
	}
	c := &Client{conn: conn, decode: decode, pending: map[uint64]*inbox{}, done: make(chan struct{})}
	go c.read()
	return c
}

// ErrClosed: the attacher closed the Attach, or the stream.
var ErrClosed = errors.New("attach: closed")

// detachTimeout bounds telling the host this end is meant.
const detachTimeout = 2 * time.Second

// Close detaches.
func (c *Client) Close() error {
	if c.Err() == nil {
		c.conn.SetWriteDeadline(time.Now().Add(detachTimeout))
		c.write(Frame{Detach: true})
	}
	c.fail(ErrClosed)
	return nil
}

// Done is closed once the Attach has ended; Err then says why.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err is why the Attach ended: the host's word for it when it gave one,
// ErrClosed after Close, else what broke the connection. nil while open.
func (c *Client) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

// fail ends the Attach with err, once: every call and stream waiting
// on it fails with err.
func (c *Client) fail(err error) {
	c.failOnce.Do(func() {
		c.err = err
		close(c.done)
		c.conn.Close()
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, in := range c.pending {
			in.close(err)
		}
	})
}

// read hands each frame to the call it answers, until the Attach ends.
func (c *Client) read() {
	for {
		var f Frame
		if err := ReadFrame(c.conn, &f); err != nil {
			c.fail(err)
			return
		}
		if f.ID == 0 {
			if f.Error != nil {
				c.fail(c.decode(f.Error))
				return
			}
			continue
		}
		c.mu.Lock()
		in := c.pending[f.ID]
		c.mu.Unlock()
		if in != nil {
			in.push(f)
		}
	}
}

// write sends f, one writer at a time.
func (c *Client) write(f Frame) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return WriteFrame(c.conn, f)
}

// start sends a call and returns its ID and where its frames arrive.
func (c *Client) start(method string, args []any) (uint64, *inbox, error) {
	raw := make([]json.RawMessage, len(args))
	for i, a := range args {
		b, err := json.Marshal(a)
		if err != nil {
			return 0, nil, fmt.Errorf("attach: %s argument %d: %w", method, i, err)
		}
		raw[i] = b
	}
	in := &inbox{wake: make(chan struct{}, 1)}
	c.mu.Lock()
	if c.Err() != nil {
		c.mu.Unlock()
		return 0, nil, c.err
	}
	c.next++
	id := c.next
	c.pending[id] = in
	c.mu.Unlock()
	if err := c.write(Frame{ID: id, Method: method, Args: raw}); err != nil {
		c.forget(id)
		if e := c.Err(); e != nil {
			return 0, nil, e
		}
		return 0, nil, err
	}
	return id, in, nil
}

// forget stops routing frames to call id.
func (c *Client) forget(id uint64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// first waits for a call's answer, giving the call up when ctx ends first.
func (c *Client) first(ctx context.Context, id uint64, in *inbox) (Frame, error) {
	f, err := in.next(ctx)
	if err != nil {
		if ctx.Err() != nil {
			c.write(Frame{ID: id, Cancel: true})
		}
		return Frame{}, err
	}
	if f.Error != nil {
		return Frame{}, c.decode(f.Error)
	}
	return f, nil
}

// Call calls method with args and decodes its results into results, in
// order.
func (c *Client) Call(ctx context.Context, method string, args []any, results ...any) error {
	id, in, err := c.start(method, args)
	if err != nil {
		return err
	}
	defer c.forget(id)
	f, err := c.first(ctx, id, in)
	if err != nil {
		return err
	}
	if len(f.Result) < len(results) {
		return fmt.Errorf("attach: %s returned %d results, want %d", method, len(f.Result), len(results))
	}
	for i, r := range results {
		if err := json.Unmarshal(f.Result[i], r); err != nil {
			return fmt.Errorf("attach: %s result %d: %w", method, i, err)
		}
	}
	return nil
}

// Stream calls method, which opens a stream, and returns its events. The
// stream is closed when ctx ends.
func (c *Client) Stream(ctx context.Context, method string, args []any) (*Events, error) {
	id, in, err := c.start(method, args)
	if err != nil {
		return nil, err
	}
	if _, err := c.first(ctx, id, in); err != nil {
		c.forget(id)
		return nil, err
	}
	e := &Events{c: c, id: id, in: in}
	context.AfterFunc(ctx, e.Close)
	return e, nil
}

// Events are a stream's events as they arrive.
type Events struct {
	c    *Client
	id   uint64
	in   *inbox
	once sync.Once
}

// Next is the next event. It blocks until one arrives, and fails once the
// stream ended: with its error, ErrClosed after Close, io.EOF when the
// host ended it cleanly, or why the Attach ended.
func (e *Events) Next() (json.RawMessage, error) {
	f, err := e.in.next(context.Background())
	if err != nil {
		return nil, err
	}
	if f.End {
		err := error(io.EOF)
		if f.Error != nil {
			err = e.c.decode(f.Error)
		}
		e.in.close(err)
		e.c.forget(e.id)
		return nil, err
	}
	return f.Event, nil
}

// Close closes the stream.
func (e *Events) Close() {
	e.once.Do(func() {
		e.c.forget(e.id)
		e.in.close(ErrClosed)
		e.c.write(Frame{ID: e.id, Cancel: true})
	})
}

// inbox queues one call's frames, so a slow reader of one stream never
// holds up another.
type inbox struct {
	mu     sync.Mutex
	frames []Frame
	err    error // set once closed; frames still queued are read first
	wake   chan struct{}
}

// push queues f, unless the inbox is closed.
func (in *inbox) push(f Frame) {
	in.mu.Lock()
	if in.err == nil {
		in.frames = append(in.frames, f)
	}
	in.mu.Unlock()
	in.poke()
}

// close ends the inbox with err, once what it queued is read.
func (in *inbox) close(err error) {
	in.mu.Lock()
	if in.err == nil {
		in.err = err
	}
	in.mu.Unlock()
	in.poke()
}

// poke wakes a reader waiting in next.
func (in *inbox) poke() {
	select {
	case in.wake <- struct{}{}:
	default:
	}
}

// next is the next frame queued, waiting for one until ctx ends.
func (in *inbox) next(ctx context.Context) (Frame, error) {
	for {
		in.mu.Lock()
		if len(in.frames) > 0 {
			f := in.frames[0]
			in.frames = in.frames[1:]
			in.mu.Unlock()
			return f, nil
		}
		err := in.err
		in.mu.Unlock()
		if err != nil {
			return Frame{}, err
		}
		select {
		case <-in.wake:
		case <-ctx.Done():
			return Frame{}, ctx.Err()
		}
	}
}
