package node

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"defios.com/internal/attach"
	"defios.com/internal/backup"
	"defios.com/internal/config"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/serve"
	"defios.com/internal/trigger"
	"defios.com/internal/vault"
)

// The attaching side of an Attach (ADR 0050): a Node another machine
// hosts, driven over the control port of the Group this Host serves.

// Errors of an Attach this Node opened, besides the host's refusals
// (attach.ErrNotGranted, *attach.VersionError, ErrNotOverAttach, …).
var (
	// ErrNotAttachable: the Node named is not another Roster Node of the
	// valid Group this Node serves.
	ErrNotAttachable = errors.New("node: not a Roster Node of the Group served that can be attached to")
	// ErrUnreachable: the attached Node cannot be reached now; it is not
	// serving the Group where this Node can reach it, or the Attach
	// dropped. The Attach keeps trying; calls fail until it is back.
	ErrUnreachable = errors.New("node: the attached Node is unreachable")
	// ErrSuspended: this Node does not serve the Attach's Group now, as
	// after a Lock or a Switch. The Attach resumes once it does.
	ErrSuspended = errors.New("node: the Attach is suspended until this Node serves its Group again")
	// ErrDetached: the Attach was detached.
	ErrDetached = errors.New("node: detached")
)

// AttachState is where an Attach stands.
type AttachState string

const (
	// AttachUp: connected; calls go to the attached Node.
	AttachUp AttachState = "attached"
	// AttachUnreachable: lost or not yet reached; it redials with backoff.
	AttachUnreachable AttachState = "unreachable"
	// AttachSuspended: this Node does not serve the Attach's Group now.
	AttachSuspended AttachState = "suspended"
	// AttachDetached: ended for good by Detach.
	AttachDetached AttachState = "detached"
)

// AttachEvent is an Attach's new state, on its own Subscribe.
type AttachEvent struct {
	NodeID string // the attached Node
	State  AttachState
	// Err is why it is unreachable: it Is ErrUnreachable, and what the
	// connection or the host said besides. nil in any other state.
	Err error
}

// attachDialTimeout bounds reaching the attached Node and the handshake.
const attachDialTimeout = 15 * time.Second

// Attached is a Node another machine hosts, attached to from this Host
// (ADR 0050): every call acts as that Node. It is a Node, save that the
// lifecycle and the passphrase stay on the attached Node's own machine,
// so those calls fail with ErrNotOverAttach without crossing the wire.
//
// A dropped connection shows as AttachUnreachable on Subscribe and is
// redialled with backoff; calls made meanwhile fail and nothing queues.
// Follow streams end when it drops. A Lock or Switch of this Host
// suspends it, and serving its Group again resumes it.
type Attached struct {
	h      *Host
	target identity.ID
	key    ed25519.PublicKey // the target's auth key, as the Roster pins it
	gid    group.ID
	wake   chan struct{} // cap 1: the state changed
	done   chan struct{} // closed on Detach

	mu        sync.Mutex
	state     AttachState
	announced AttachState // the last state subscribers were told
	why       error       // while AttachUnreachable
	cl        *attach.Client
	status    Status // the attached Node's, as last told
	subs      map[*subscriber]struct{}
}

var _ Node = (*Attached)(nil)

// Attach attaches to nodeID, a Roster Node of the valid Group this Host
// serves, which serves that Group too and holds an Attach grant for this
// Node (ADR 0050). The handshake signs with this Node's auth key, so this
// Host must be unlocked. A refusal comes back as the host's typed error;
// a Node that cannot be reached as ErrUnreachable.
func (h *Host) Attach(ctx context.Context, nodeID string) (*Attached, error) {
	h.mu.Lock()
	sv := h.cur
	h.mu.Unlock()
	if sv == nil {
		return nil, ErrLocked
	}
	target, err := identity.ParseID(nodeID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotAttachable, err)
	}
	rec, err := group.LoadAlias(h.p.GroupsDir(), sv.group)
	if err != nil {
		return nil, err
	}
	if rec.Status() != group.Valid {
		return nil, fmt.Errorf("%w: Group %s is not formed", ErrNotAttachable, sv.group)
	}
	n, ok := rec.Roster().Lookup(target)
	if !ok || target == sv.self.NodeID {
		return nil, fmt.Errorf("%w: %s", ErrNotAttachable, nodeID)
	}
	a := &Attached{h: h, target: target, key: n.AuthPublicKey, gid: rec.GroupID(),
		wake: make(chan struct{}, 1), done: make(chan struct{}), state: AttachUnreachable,
		subs: map[*subscriber]struct{}{}}
	cl, events, st, err := a.connect(ctx)
	if err != nil {
		return nil, err
	}
	a.up(cl, events, st)
	h.mu.Lock()
	h.attaches[a] = struct{}{}
	h.mu.Unlock()
	if _, _, err := h.servingIn(a.gid); err != nil {
		a.suspend() // this Host stopped serving the Group meanwhile
	}
	go a.run()
	return a, nil
}

// servingIn is what this Host serves gid with: its serve and its keys,
// or ErrSuspended when it does not serve gid now.
func (h *Host) servingIn(gid group.ID) (*serve.Running, *identity.Node, error) {
	h.mu.Lock()
	sv := h.cur
	h.mu.Unlock()
	if sv == nil {
		return nil, nil, ErrSuspended
	}
	rec, err := group.LoadAlias(h.p.GroupsDir(), sv.group)
	if err != nil || rec.Status() != group.Valid || rec.GroupID() != gid {
		return nil, nil, ErrSuspended
	}
	return sv.run, sv.self, nil
}

// suspendAttaches suspends every Attach this Host opened.
func (h *Host) suspendAttaches() {
	h.mu.Lock()
	var all []*Attached
	for a := range h.attaches {
		all = append(all, a)
	}
	h.mu.Unlock()
	for _, a := range all {
		a.suspend()
	}
}

// resumeAttaches resumes the Attaches in alias, just served.
func (h *Host) resumeAttaches(alias string) {
	rec, err := group.LoadAlias(h.p.GroupsDir(), alias)
	if err != nil || rec.Status() != group.Valid {
		return
	}
	h.mu.Lock()
	var in []*Attached
	for a := range h.attaches {
		if a.gid == rec.GroupID() {
			in = append(in, a)
		}
	}
	h.mu.Unlock()
	for _, a := range in {
		a.resume()
	}
}

// connect dials the target where it serves the Group, runs the handshake
// and opens the subscription the Attach's events come over, returning the
// target's status now.
func (a *Attached) connect(ctx context.Context) (*attach.Client, *attach.Events, Status, error) {
	cl, events, st, _, err := a.dial(ctx)
	return cl, events, st, err
}

// dial is connect, returning too the serve the connection rides.
func (a *Attached) dial(ctx context.Context) (*attach.Client, *attach.Events, Status, *serve.Running, error) {
	run, self, err := a.h.servingIn(a.gid)
	if err != nil {
		return nil, nil, Status{}, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, attachDialTimeout)
	defer cancel()
	conn, err := run.DialServing(ctx, a.target, serve.AttachPort)
	if err != nil {
		return nil, nil, Status{}, nil, unreachable(err)
	}
	att := attach.Attacher{Group: a.gid, Self: self, Host: a.target, HostKey: a.key}
	if _, err := att.Open(conn); err != nil {
		conn.Close()
		if refused(err) {
			return nil, nil, Status{}, nil, err
		}
		return nil, nil, Status{}, nil, unreachable(err)
	}
	cl := attach.NewClient(conn, DecodeAttachError)
	stop := context.AfterFunc(ctx, func() { cl.Close() })
	defer stop()
	events, err := cl.Stream(context.Background(), "Subscribe", nil)
	if err != nil {
		cl.Close()
		return nil, nil, Status{}, nil, unreachable(err)
	}
	var first Event
	raw, err := events.Next()
	if err == nil {
		err = json.Unmarshal(raw, &first)
	}
	if err == nil && first.Status == nil {
		err = errors.New("attach: the subscription did not open with a status")
	}
	if err != nil {
		cl.Close()
		return nil, nil, Status{}, nil, unreachable(err)
	}
	return cl, events, *first.Status, run, nil
}

// refused: err is the host turning the Attach away, not the network.
func refused(err error) bool {
	var v *attach.VersionError
	return errors.As(err, &v) || errors.Is(err, attach.ErrNotGranted) || errors.Is(err, attach.ErrUnauthenticated) ||
		errors.Is(err, attach.ErrHostUnauthenticated) || errors.Is(err, attach.ErrRevoked)
}

// unreachable is err as ErrUnreachable, keeping what it says.
func unreachable(err error) error {
	if errors.Is(err, ErrUnreachable) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnreachable, err)
}

// up makes cl the Attach's connection, if it still wants one, and starts
// carrying its events. It reports whether it did.
func (a *Attached) up(cl *attach.Client, events *attach.Events, st Status) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state != AttachUnreachable {
		return false
	}
	a.state, a.why, a.cl, a.status = AttachUp, nil, cl, st.clone()
	a.announce()
	c := st.clone()
	a.publish(Event{Status: &c})
	go a.pump(cl, events)
	return true
}

// pump carries cl's subscription to the Attach's subscribers until it ends.
func (a *Attached) pump(cl *attach.Client, events *attach.Events) {
	for {
		raw, err := events.Next()
		if err != nil {
			return
		}
		var ev Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			a.h.o.Logf("node: an event from %s: %v", a.target, err)
			continue
		}
		a.mu.Lock()
		if a.cl != cl {
			a.mu.Unlock()
			return
		}
		if ev.Status != nil {
			a.status = ev.Status.clone()
		}
		a.publish(ev)
		a.mu.Unlock()
	}
}

// run keeps the Attach up until Detach: it notices a drop, and redials
// with backoff while this Host serves the Attach's Group.
func (a *Attached) run() {
	maxWait := 32 * a.h.o.AttachRetry
	wait := a.h.o.AttachRetry
	for {
		a.mu.Lock()
		state, cl := a.state, a.cl
		a.mu.Unlock()
		switch state {
		case AttachDetached:
			return
		case AttachSuspended:
			wait = a.h.o.AttachRetry
			select {
			case <-a.wake:
			case <-a.done:
			}
		case AttachUp:
			select {
			case <-cl.Done():
				a.dropped(cl, cl.Err())
			case <-a.wake:
			case <-a.done:
			}
		case AttachUnreachable:
			cl, events, st, run, err := a.dial(context.Background())
			if err == nil {
				// A Lock and Unlock while it dialled leave cl on a
				// tailnet that is gone.
				if cur, _, _ := a.h.servingIn(a.gid); cur != run || !a.up(cl, events, st) {
					cl.Close()
				}
				wait = a.h.o.AttachRetry
				continue
			}
			if errors.Is(err, ErrSuspended) {
				a.suspend()
				continue
			}
			a.lost(unreachable(err))
			select {
			case <-time.After(wait):
			case <-a.wake:
			case <-a.done:
			}
			wait = min(2*wait, maxWait)
		}
	}
}

// dropped marks the Attach unreachable once cl, its connection, ended.
func (a *Attached) dropped(cl *attach.Client, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cl != cl || a.state != AttachUp {
		return
	}
	a.cl, a.state, a.why = nil, AttachUnreachable, unreachable(err)
	a.announce()
}

// lost records why a redial failed, telling subscribers when it newly is
// unreachable.
func (a *Attached) lost(why error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state != AttachUnreachable {
		return
	}
	changed := a.why == nil || a.why.Error() != why.Error()
	a.why = why
	if changed {
		a.tell()
	}
}

// suspend closes the connection, keeping the Attach to resume.
func (a *Attached) suspend() {
	a.mu.Lock()
	if a.state == AttachDetached || a.state == AttachSuspended {
		a.mu.Unlock()
		return
	}
	cl := a.cl
	a.cl, a.state, a.why = nil, AttachSuspended, nil
	a.announce()
	a.mu.Unlock()
	a.poke()
	if cl != nil {
		cl.Close()
	}
}

// resume redials a suspended Attach.
func (a *Attached) resume() {
	a.mu.Lock()
	if a.state == AttachSuspended {
		a.state = AttachUnreachable
	}
	a.mu.Unlock()
	a.poke()
}

func (a *Attached) poke() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// Detach ends the Attach for good.
func (a *Attached) Detach() error {
	a.mu.Lock()
	if a.state == AttachDetached {
		a.mu.Unlock()
		return nil
	}
	cl := a.cl
	a.cl, a.state, a.why = nil, AttachDetached, nil
	a.announce()
	close(a.done)
	a.mu.Unlock()
	a.h.mu.Lock()
	delete(a.h.attaches, a)
	a.h.mu.Unlock()
	if cl != nil {
		cl.Close()
	}
	return nil
}

// State is where the Attach stands now.
func (a *Attached) State() AttachEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.event()
}

// event is the Attach's state as an event. a.mu is held.
func (a *Attached) event() AttachEvent {
	ev := AttachEvent{NodeID: a.target.String(), State: a.state}
	if a.state == AttachUnreachable {
		ev.Err = a.why
		if ev.Err == nil {
			ev.Err = ErrUnreachable
		}
	}
	return ev
}

// announce tells subscribers the state, when it is not what they were
// last told. a.mu is held.
func (a *Attached) announce() {
	if a.state != a.announced {
		a.tell()
	}
}

// tell tells subscribers the state, and the status that goes with it
// while the Attach is not up. a.mu is held.
func (a *Attached) tell() {
	a.announced = a.state
	ev := a.event()
	if a.state != AttachUp {
		st := Status{Err: a.stateErr()}
		a.publish(Event{Status: &st})
	}
	a.publish(Event{Attach: &ev})
}

// publish tells every subscriber ev. a.mu is held.
func (a *Attached) publish(ev Event) {
	for s := range a.subs {
		s.push(ev)
	}
}

// stateErr is why a call cannot go through now. a.mu is held.
func (a *Attached) stateErr() error {
	switch a.state {
	case AttachDetached:
		return ErrDetached
	case AttachSuspended:
		return ErrSuspended
	}
	return a.event().Err
}

// client is the connection a call goes over, or why there is none.
func (a *Attached) client() (*attach.Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state != AttachUp {
		return nil, a.stateErr()
	}
	return a.cl, nil
}

// callErr is err, from a call over cl, as the Attach's own error when it
// is the connection ending rather than the call failing.
func (a *Attached) callErr(cl *attach.Client, err error) error {
	end := cl.Err()
	if err == nil || end == nil || !errors.Is(err, end) {
		return err
	}
	if errors.Is(end, attach.ErrClosed) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.state != AttachUp {
			return a.stateErr()
		}
	}
	return unreachable(err)
}

// call calls method on the attached Node and decodes its results.
func (a *Attached) call(ctx context.Context, method string, args []any, results ...any) error {
	cl, err := a.client()
	if err != nil {
		return err
	}
	return a.callErr(cl, cl.Call(ctx, method, args, results...))
}

// get is call with one result.
func get[T any](a *Attached, ctx context.Context, method string, args ...any) (T, error) {
	var v T
	err := a.call(ctx, method, args, &v)
	return v, err
}

// notOverAttach refuses method on this side, before anything crosses.
func notOverAttach(method string) error {
	return fmt.Errorf("%w: %s", ErrNotOverAttach, method)
}

// NodeID implements Node: the attached Node's.
func (a *Attached) NodeID() string { return a.target.String() }

// DisplayName implements Node.
func (a *Attached) DisplayName() (string, error) {
	return get[string](a, context.Background(), "DisplayName")
}

// Check implements Node; refused.
func (a *Attached) Check(string) error { return notOverAttach("Check") }

// Unlock implements Node; refused, so no passphrase crosses.
func (a *Attached) Unlock(string, string) error { return notOverAttach("Unlock") }

// Lock implements Node; refused.
func (a *Attached) Lock() error { return notOverAttach("Lock") }

// Switch implements Node; refused.
func (a *Attached) Switch(string) error { return notOverAttach("Switch") }

// Status implements Node: the attached Node's as last told, or, while
// the Attach is not up, none, with why in Err.
func (a *Attached) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state != AttachUp {
		return Status{Err: a.stateErr()}
	}
	return a.status.clone()
}

// Subscribe implements Node. It starts with the status now and the
// Attach's state, then carries the attached Node's events and each change
// of the Attach's state, until ctx is done or the Attach is detached.
func (a *Attached) Subscribe(ctx context.Context) <-chan Event {
	s := &subscriber{wake: make(chan struct{}, 1)}
	a.mu.Lock()
	st := a.status.clone()
	if a.state != AttachUp {
		st = Status{Err: a.stateErr()}
	}
	ev := a.event()
	s.push(Event{Status: &st})
	s.push(Event{Attach: &ev})
	a.subs[s] = struct{}{}
	a.mu.Unlock()
	return s.deliver(ctx, a.done, func() {
		a.mu.Lock()
		delete(a.subs, s)
		a.mu.Unlock()
	})
}

// NewGroup implements Node; refused.
func (a *Attached) NewGroup(GroupSpec) (GroupConfig, error) {
	return GroupConfig{}, notOverAttach("NewGroup")
}

// Groups implements Node: the Group of the Attach alone.
func (a *Attached) Groups(ctx context.Context) ([]GroupSummary, error) {
	return get[[]GroupSummary](a, ctx, "Groups")
}

// GroupByID implements Node.
func (a *Attached) GroupByID(groupID string) (string, error) {
	return get[string](a, context.Background(), "GroupByID", groupID)
}

// InspectGroup implements Node.
func (a *Attached) InspectGroup(ctx context.Context, group string) (GroupDetail, error) {
	return get[GroupDetail](a, ctx, "InspectGroup", group)
}

// Discover implements Node; refused.
func (a *Attached) Discover(context.Context, string) ([]DiscoveredNode, error) {
	return nil, notOverAttach("Discover")
}

// Propose implements Node; refused.
func (a *Attached) Propose(context.Context, string, []string) (Formation, error) {
	return Formation{}, notOverAttach("Propose")
}

// Accept implements Node; refused.
func (a *Attached) Accept(context.Context, string, string) (Formation, error) {
	return Formation{}, notOverAttach("Accept")
}

// Decline implements Node; refused.
func (a *Attached) Decline(context.Context, string, string, string) (Formation, error) {
	return Formation{}, notOverAttach("Decline")
}

// Conversations implements Node.
func (a *Attached) Conversations(ctx context.Context, group string) (Conversations, error) {
	return get[Conversations](a, ctx, "Conversations", group)
}

// ResolveConversation implements Node.
func (a *Attached) ResolveConversation(ctx context.Context, group, keyQuery string) (string, error) {
	return get[string](a, ctx, "ResolveConversation", group, keyQuery)
}

// Messages implements Node.
func (a *Attached) Messages(ctx context.Context, group, conv string) ([]Message, error) {
	return get[[]Message](a, ctx, "Messages", group, conv)
}

// Lean implements Node.
func (a *Attached) Lean(ctx context.Context, group, conv string) (Lean, error) {
	return get[Lean](a, ctx, "Lean", group, conv)
}

// Chat implements Node.
func (a *Attached) Chat(ctx context.Context, group, conv string, limit int, transcripts bool) ([]ChatMessage, error) {
	return get[[]ChatMessage](a, ctx, "Chat", group, conv, limit, transcripts)
}

// Handles implements Node.
func (a *Attached) Handles(ctx context.Context, group, conv string) ([]string, error) {
	return get[[]string](a, ctx, "Handles", group, conv)
}

// Send implements Node.
func (a *Attached) Send(ctx context.Context, group, conv string, m Outgoing) (Sent, error) {
	return get[Sent](a, ctx, "Send", group, conv, m)
}

// Cancel implements Node.
func (a *Attached) Cancel(ctx context.Context, group, conv, chain string) (Cancelled, error) {
	return get[Cancelled](a, ctx, "Cancel", group, conv, chain)
}

// Follow implements Node. The stream ends when the Attach drops, failing
// with ErrUnreachable; follow again once it is back.
func (a *Attached) Follow(ctx context.Context, group, conv string) (*ChainStream, error) {
	cl, err := a.client()
	if err != nil {
		return nil, err
	}
	events, err := cl.Stream(ctx, "Follow", []any{group, conv})
	if err != nil {
		return nil, a.callErr(cl, err)
	}
	next := func() (ChainEvent, error) {
		raw, err := events.Next()
		if errors.Is(err, io.EOF) || errors.Is(err, attach.ErrClosed) && cl.Err() == nil {
			return ChainEvent{}, serve.ErrStreamEnded
		} else if err != nil {
			return ChainEvent{}, a.callErr(cl, err)
		}
		var ev ChainEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return ChainEvent{}, err
		}
		return ev, nil
	}
	return serve.NewChainStream(next, func() error { events.Close(); return nil }), nil
}

// Transcript implements Node.
func (a *Attached) Transcript(ctx context.Context, group, conv, chain string) (Transcript, error) {
	return get[Transcript](a, ctx, "Transcript", group, conv, chain)
}

// LiveTranscripts implements Node.
func (a *Attached) LiveTranscripts(ctx context.Context, group, conv string) ([]LiveTranscript, error) {
	return get[[]LiveTranscript](a, ctx, "LiveTranscripts", group, conv)
}

// LiveRuns implements Node.
func (a *Attached) LiveRuns(ctx context.Context, group, conv, handle string) ([]Run, error) {
	return get[[]Run](a, ctx, "LiveRuns", group, conv, handle)
}

// UnpostedRuns implements Node.
func (a *Attached) UnpostedRuns(ctx context.Context, group, conv string) ([]Run, error) {
	return get[[]Run](a, ctx, "UnpostedRuns", group, conv)
}

// ClearTranscripts implements Node.
func (a *Attached) ClearTranscripts(ctx context.Context, group, conv, handle string) ([]string, error) {
	return get[[]string](a, ctx, "ClearTranscripts", group, conv, handle)
}

// Outbox implements Node.
func (a *Attached) Outbox(ctx context.Context, group string) ([]Queued, error) {
	return get[[]Queued](a, ctx, "Outbox", group)
}

// DropQueued implements Node.
func (a *Attached) DropQueued(ctx context.Context, group, msgID string) (string, error) {
	return get[string](a, ctx, "DropQueued", group, msgID)
}

// Keys implements Node. The attached Node reads its shares with the
// passphrase it holds; passphrase is never asked.
func (a *Attached) Keys(ctx context.Context, group string, _ Passphrase) ([]Key, error) {
	return get[[]Key](a, ctx, "Keys", group, "")
}

// InspectKey implements Node, as Keys does.
func (a *Attached) InspectKey(ctx context.Context, group, query string, _ Passphrase) (Key, error) {
	return get[Key](a, ctx, "InspectKey", group, query, "")
}

// SetKeyAlias implements Node.
func (a *Attached) SetKeyAlias(ctx context.Context, group, query, alias string) (Key, error) {
	return get[Key](a, ctx, "SetKeyAlias", group, query, alias)
}

// SetKeyNetworkType implements Node.
func (a *Attached) SetKeyNetworkType(ctx context.Context, group, query, typ string) (Key, error) {
	return get[Key](a, ctx, "SetKeyNetworkType", group, query, typ)
}

// StartKeygen implements Node.
func (a *Attached) StartKeygen(ctx context.Context, group string, k Keygen) (Session, error) {
	return get[Session](a, ctx, "StartKeygen", group, k)
}

// AcceptSession implements Node.
func (a *Attached) AcceptSession(ctx context.Context, group, id, alias, jobRun string) error {
	return a.call(ctx, "AcceptSession", []any{group, id, alias, jobRun})
}

// AbortSession implements Node.
func (a *Attached) AbortSession(ctx context.Context, group, id, reason, jobRun string) error {
	return a.call(ctx, "AbortSession", []any{group, id, reason, jobRun})
}

// Sessions implements Node.
func (a *Attached) Sessions(ctx context.Context, group string) ([]Session, error) {
	return get[[]Session](a, ctx, "Sessions", group)
}

// InspectSession implements Node.
func (a *Attached) InspectSession(ctx context.Context, group, id string) (SessionDetail, error) {
	return get[SessionDetail](a, ctx, "InspectSession", group, id)
}

// SignRequests implements Node.
func (a *Attached) SignRequests(ctx context.Context, group string) ([]SignRequest, error) {
	return get[[]SignRequest](a, ctx, "SignRequests", group)
}

// InspectSignRequest implements Node.
func (a *Attached) InspectSignRequest(ctx context.Context, group, msgID string) (SignRequestDetail, error) {
	return get[SignRequestDetail](a, ctx, "InspectSignRequest", group, msgID)
}

// FillTransactions implements Node.
func (a *Attached) FillTransactions(ctx context.Context, group, keyQuery string, txs []TxSpec) (Filled, error) {
	return get[Filled](a, ctx, "FillTransactions", group, keyQuery, txs)
}

// ProposeSignRequest implements Node.
func (a *Attached) ProposeSignRequest(ctx context.Context, group, keyQuery string, spec SignSpec, jobRun string) (Sent, error) {
	return get[Sent](a, ctx, "ProposeSignRequest", group, keyQuery, spec, jobRun)
}

// AcceptSignRequest implements Node: the attached Node's share signs.
func (a *Attached) AcceptSignRequest(ctx context.Context, group, msgID, jobRun string) (Answered, error) {
	return get[Answered](a, ctx, "AcceptSignRequest", group, msgID, jobRun)
}

// RefuseSignRequest implements Node.
func (a *Attached) RefuseSignRequest(ctx context.Context, group, msgID, reason, jobRun string) (Answered, error) {
	return get[Answered](a, ctx, "RefuseSignRequest", group, msgID, reason, jobRun)
}

// DeclineSignRequest implements Node.
func (a *Attached) DeclineSignRequest(ctx context.Context, group, msgID string) (DeclineResult, error) {
	return get[DeclineResult](a, ctx, "DeclineSignRequest", group, msgID)
}

// BroadcastSignRequest implements Node.
func (a *Attached) BroadcastSignRequest(ctx context.Context, group, msgID string) (Broadcast, error) {
	return get[Broadcast](a, ctx, "BroadcastSignRequest", group, msgID)
}

// AgentProfiles implements Node.
func (a *Attached) AgentProfiles(ctx context.Context) ([]AgentProfile, error) {
	return get[[]AgentProfile](a, ctx, "AgentProfiles")
}

// AgentProfile implements Node.
func (a *Attached) AgentProfile(ctx context.Context, handle string) (AgentProfile, error) {
	return get[AgentProfile](a, ctx, "AgentProfile", handle)
}

// AddAgentProfile implements Node.
func (a *Attached) AddAgentProfile(ctx context.Context, handle string, e ProfileEdit) (AgentProfile, error) {
	return get[AgentProfile](a, ctx, "AddAgentProfile", handle, e)
}

// EditAgentProfile implements Node.
func (a *Attached) EditAgentProfile(ctx context.Context, handle string, e ProfileEdit) (AgentProfile, error) {
	return get[AgentProfile](a, ctx, "EditAgentProfile", handle, e)
}

// DeleteAgentProfile implements Node.
func (a *Attached) DeleteAgentProfile(ctx context.Context, handle string) error {
	return a.call(ctx, "DeleteAgentProfile", []any{handle})
}

// AgentBrief implements Node.
func (a *Attached) AgentBrief(ctx context.Context, handle string) (string, error) {
	return get[string](a, ctx, "AgentBrief", handle)
}

// SetAgentBrief implements Node.
func (a *Attached) SetAgentBrief(ctx context.Context, handle, brief string) error {
	return a.call(ctx, "SetAgentBrief", []any{handle, brief})
}

// Grant implements Node.
func (a *Attached) Grant(ctx context.Context, handle, item string, secrets []string) (GrantKind, AgentProfile, error) {
	var k GrantKind
	var p AgentProfile
	err := a.call(ctx, "Grant", []any{handle, item, secrets}, &k, &p)
	return k, p, err
}

// Revoke implements Node.
func (a *Attached) Revoke(ctx context.Context, handle, item string) (GrantKind, AgentProfile, error) {
	var k GrantKind
	var p AgentProfile
	err := a.call(ctx, "Revoke", []any{handle, item}, &k, &p)
	return k, p, err
}

// Liveries implements Node.
func (a *Attached) Liveries(ctx context.Context) (map[string]string, error) {
	return get[map[string]string](a, ctx, "Liveries")
}

// SetLivery implements Node.
func (a *Attached) SetLivery(ctx context.Context, party, livery string) error {
	return a.call(ctx, "SetLivery", []any{party, livery})
}

// FreeLiveries implements Node.
func (a *Attached) FreeLiveries(ctx context.Context) ([]string, error) {
	return get[[]string](a, ctx, "FreeLiveries")
}

// IncludedAgents implements Node.
func (a *Attached) IncludedAgents(ctx context.Context, group, conv string) ([]string, error) {
	return get[[]string](a, ctx, "IncludedAgents", group, conv)
}

// IncludeAgent implements Node.
func (a *Attached) IncludeAgent(ctx context.Context, group, conv, handle string) (Inclusion, error) {
	return get[Inclusion](a, ctx, "IncludeAgent", group, conv, handle)
}

// ExcludeAgent implements Node.
func (a *Attached) ExcludeAgent(ctx context.Context, group, conv, handle string) (Inclusion, error) {
	return get[Inclusion](a, ctx, "ExcludeAgent", group, conv, handle)
}

// Providers implements Node.
func (a *Attached) Providers(ctx context.Context, group, conv string) ([]Provider, error) {
	return get[[]Provider](a, ctx, "Providers", group, conv)
}

// Provider implements Node.
func (a *Attached) Provider(ctx context.Context, group, conv, alias string) (Provider, error) {
	return get[Provider](a, ctx, "Provider", group, conv, alias)
}

// AddProvider implements Node.
func (a *Attached) AddProvider(ctx context.Context, group, conv, alias string, e ProviderEdit) (Provider, error) {
	return get[Provider](a, ctx, "AddProvider", group, conv, alias, e)
}

// EditProvider implements Node.
func (a *Attached) EditProvider(ctx context.Context, group, conv, alias string, e ProviderEdit) (Provider, error) {
	return get[Provider](a, ctx, "EditProvider", group, conv, alias, e)
}

// RemoveProvider implements Node.
func (a *Attached) RemoveProvider(ctx context.Context, group, conv, alias string) error {
	return a.call(ctx, "RemoveProvider", []any{group, conv, alias})
}

// Secrets implements Node, with the passphrase the attached Node holds.
func (a *Attached) Secrets(ctx context.Context, group string, _ Passphrase) ([]Secret, error) {
	return get[[]Secret](a, ctx, "Secrets", group, "")
}

// Secret implements Node, as Secrets does.
func (a *Attached) Secret(ctx context.Context, group, name string, _ Passphrase) (Secret, error) {
	return get[Secret](a, ctx, "Secret", group, name, "")
}

// RevealSecret implements Node; refused: no secret value crosses.
func (a *Attached) RevealSecret(context.Context, string, string, Passphrase) (string, string, error) {
	return "", "", notOverAttach("RevealSecret")
}

// SetSecret implements Node, as Secrets does: it reveals nothing.
func (a *Attached) SetSecret(ctx context.Context, group, name, value string, _ Passphrase) error {
	return a.call(ctx, "SetSecret", []any{group, name, value, ""})
}

// RemoveSecret implements Node, as Secrets does.
func (a *Attached) RemoveSecret(ctx context.Context, group, name string, _ Passphrase) error {
	return a.call(ctx, "RemoveSecret", []any{group, name, ""})
}

// Backup implements Node; refused.
func (a *Attached) Backup(context.Context, string, Passphrase) (backup.Manifest, error) {
	return backup.Manifest{}, notOverAttach("Backup")
}

// CheckPassphrase implements Node; refused, so no passphrase crosses.
func (a *Attached) CheckPassphrase(string) error { return notOverAttach("CheckPassphrase") }

// CheckPassphraseChange implements Node; refused.
func (a *Attached) CheckPassphraseChange() error { return notOverAttach("CheckPassphraseChange") }

// ChangePassphrase implements Node; refused.
func (a *Attached) ChangePassphrase(context.Context, string, string) (vault.Change, error) {
	return vault.Change{}, notOverAttach("ChangePassphrase")
}

// Jobs implements Node.
func (a *Attached) Jobs(ctx context.Context, group string) ([]Job, error) {
	return get[[]Job](a, ctx, "Jobs", group)
}

// AddJob implements Node.
func (a *Attached) AddJob(ctx context.Context, group, name string, j config.Job) error {
	return a.call(ctx, "AddJob", []any{group, name, j})
}

// EditJob implements Node.
func (a *Attached) EditJob(ctx context.Context, group, name string, j config.Job) error {
	return a.call(ctx, "EditJob", []any{group, name, j})
}

// DeleteJob implements Node.
func (a *Attached) DeleteJob(ctx context.Context, group, name string) error {
	return a.call(ctx, "DeleteJob", []any{group, name})
}

// Hooks implements Node.
func (a *Attached) Hooks(ctx context.Context, group string) ([]Hook, error) {
	return get[[]Hook](a, ctx, "Hooks", group)
}

// AddHook implements Node.
func (a *Attached) AddHook(ctx context.Context, group, name string, hk config.Hook) error {
	return a.call(ctx, "AddHook", []any{group, name, hk})
}

// EditHook implements Node.
func (a *Attached) EditHook(ctx context.Context, group, name string, hk config.Hook) error {
	return a.call(ctx, "EditHook", []any{group, name, hk})
}

// DeleteHook implements Node.
func (a *Attached) DeleteHook(ctx context.Context, group, name string) error {
	return a.call(ctx, "DeleteHook", []any{group, name})
}

// Schedules implements Node.
func (a *Attached) Schedules(ctx context.Context, group string) ([]Schedule, error) {
	return get[[]Schedule](a, ctx, "Schedules", group)
}

// AddSchedule implements Node.
func (a *Attached) AddSchedule(ctx context.Context, group, name string, s config.Schedule) error {
	return a.call(ctx, "AddSchedule", []any{group, name, s})
}

// EditSchedule implements Node.
func (a *Attached) EditSchedule(ctx context.Context, group, name string, s config.Schedule) error {
	return a.call(ctx, "EditSchedule", []any{group, name, s})
}

// DeleteSchedule implements Node.
func (a *Attached) DeleteSchedule(ctx context.Context, group, name string) error {
	return a.call(ctx, "DeleteSchedule", []any{group, name})
}

// GroupConfigTOML implements Node.
func (a *Attached) GroupConfigTOML(ctx context.Context, group string) (string, error) {
	return get[string](a, ctx, "GroupConfigTOML", group)
}

// SetGroupConfigTOML implements Node.
func (a *Attached) SetGroupConfigTOML(ctx context.Context, group, text string) error {
	return a.call(ctx, "SetGroupConfigTOML", []any{group, text})
}

// RunJob implements Node.
func (a *Attached) RunJob(ctx context.Context, group, name string, ev *trigger.Event) (JobResult, error) {
	return get[JobResult](a, ctx, "RunJob", group, name, ev)
}

// Plugins implements Node.
func (a *Attached) Plugins(ctx context.Context) ([]Plugin, error) {
	return get[[]Plugin](a, ctx, "Plugins")
}

// InstalledPlugins implements Node.
func (a *Attached) InstalledPlugins(ctx context.Context) ([]string, error) {
	return get[[]string](a, ctx, "InstalledPlugins")
}

// StagePluginInstall implements Node. The attached Node refuses a source
// that is a path on its machine.
func (a *Attached) StagePluginInstall(ctx context.Context, source string) (*PluginStage, error) {
	return a.stage(ctx, "StagePluginInstall", source)
}

// StagePluginUpdate implements Node.
func (a *Attached) StagePluginUpdate(ctx context.Context, name string) (*PluginStage, error) {
	return a.stage(ctx, "StagePluginUpdate", name)
}

// stage stages a Plugin on the attached Node, which holds it until the
// stage is committed or closed through this Attach.
func (a *Attached) stage(ctx context.Context, method, arg string) (*PluginStage, error) {
	var st PluginStage
	var id uint64
	if err := a.call(ctx, method, []any{arg}, &st, &id); err != nil {
		return nil, err
	}
	st.commit = func() error { return a.call(context.Background(), attachStageCommit, []any{id}) }
	st.close = func() { a.call(context.Background(), attachStageClose, []any{id}) }
	return &st, nil
}

// RemovePlugin implements Node.
func (a *Attached) RemovePlugin(ctx context.Context, name string) error {
	return a.call(ctx, "RemovePlugin", []any{name})
}

// Networks implements Node.
func (a *Attached) Networks(ctx context.Context, group, conv string) ([]Network, error) {
	return get[[]Network](a, ctx, "Networks", group, conv)
}

// Network implements Node.
func (a *Attached) Network(ctx context.Context, group, conv, alias string) (Network, error) {
	return get[Network](a, ctx, "Network", group, conv, alias)
}

// AddNetwork implements Node.
func (a *Attached) AddNetwork(ctx context.Context, group, conv, alias string, e NetworkEdit) (Network, error) {
	return get[Network](a, ctx, "AddNetwork", group, conv, alias, e)
}

// EditNetwork implements Node.
func (a *Attached) EditNetwork(ctx context.Context, group, conv, alias string, e NetworkEdit) (Network, error) {
	return get[Network](a, ctx, "EditNetwork", group, conv, alias, e)
}

// RemoveNetwork implements Node.
func (a *Attached) RemoveNetwork(ctx context.Context, group, conv, alias string) error {
	return a.call(ctx, "RemoveNetwork", []any{group, conv, alias})
}

// KeyBalance implements Node.
func (a *Attached) KeyBalance(ctx context.Context, group, keyQuery, alias string) (KeyBalances, error) {
	return get[KeyBalances](a, ctx, "KeyBalance", group, keyQuery, alias)
}

// GroupSettings implements Node.
func (a *Attached) GroupSettings(ctx context.Context, group string) (GroupSettings, error) {
	return get[GroupSettings](a, ctx, "GroupSettings", group)
}

// EditGroupSettings implements Node.
func (a *Attached) EditGroupSettings(ctx context.Context, group string, e SettingsEdit) (GroupSettings, error) {
	return get[GroupSettings](a, ctx, "EditGroupSettings", group, e)
}

// Usage implements Node.
func (a *Attached) Usage(ctx context.Context, group string) (Usage, error) {
	return get[Usage](a, ctx, "Usage", group)
}

// TokenUsage implements Node.
func (a *Attached) TokenUsage(ctx context.Context, group string) (TokenUsage, error) {
	return get[TokenUsage](a, ctx, "TokenUsage", group)
}

// MarkRead implements Node: the attached Node's read mark.
func (a *Attached) MarkRead(ctx context.Context, group, conv string, seq uint64) error {
	return a.call(ctx, "MarkRead", []any{group, conv, seq})
}

// SignRuns implements Node.
func (a *Attached) SignRuns(ctx context.Context, group, conv string) ([]Run, error) {
	return get[[]Run](a, ctx, "SignRuns", group, conv)
}

// TransferTx implements Node.
func (a *Attached) TransferTx(ctx context.Context, group, keyQuery string, tr Transfer) (TxSpec, error) {
	return get[TxSpec](a, ctx, "TransferTx", group, keyQuery, tr)
}

// SetIncludedAgents implements Node.
func (a *Attached) SetIncludedAgents(ctx context.Context, group, conv string, handles []string) (Inclusion, error) {
	return get[Inclusion](a, ctx, "SetIncludedAgents", group, conv, handles)
}

// ProviderModels implements Node. The attached Node finds the key with
// the passphrase it holds; passphrase is never asked.
func (a *Attached) ProviderModels(ctx context.Context, group, conv, alias string, _ Passphrase) ([]Model, error) {
	return get[[]Model](a, ctx, "ProviderModels", group, conv, alias, "")
}

// JobRuns implements Node.
func (a *Attached) JobRuns(ctx context.Context, group, job string, last int) ([]JobRun, error) {
	return get[[]JobRun](a, ctx, "JobRuns", group, job, last)
}

// JobRun implements Node.
func (a *Attached) JobRun(ctx context.Context, group string, id uint64) (JobRun, error) {
	return get[JobRun](a, ctx, "JobRun", group, id)
}
