package shell

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"defios.com/desktop/internal/prefs"
	"defios.com/internal/attach"
	"defios.com/internal/node"
)

// The Nodes the app attaches to (ADR 0050): Nodes another machine hosts,
// on the Roster of the Group this one serves, that the screens can work
// against in place of the hosted Node. Changing the view never detaches;
// Detach is its own step, and the only one that forgets an Attach.

// AttachedNode is a Node another machine hosts, attached to; a
// *node.Attached is one.
type AttachedNode interface {
	Node
	// State is where the Attach stands. Its Subscribe tells each change
	// as an Event.Attach, and outlives a drop.
	State() node.AttachEvent
	// Detach ends the Attach for good.
	Detach() error
}

// Attach is a Node attached to, as the switcher shows it.
type Attach struct {
	ID   string
	Name string
	// Group is this device's alias for the Group it is attached in.
	Group string
	// State is "attached", "unreachable", "suspended" (this device serves
	// another Group now) or "connecting" (being attached again).
	State string
	// Problem is why it is unreachable, the host's refusal included.
	Problem *Problem
	// Alert: something on it would have notified since it was last viewed.
	Alert bool
}

// AttachConnecting is an Attach being made again, as this device serves
// its Group once more.
const AttachConnecting = "connecting"

// The operations an Attach refuses (ADR 0050), as State.Refused names
// them while an attached Node is viewed.
const (
	RefusedAddGroup         = "add-group"
	RefusedBackup           = "backup"
	RefusedChangePassphrase = "change-passphrase"
	RefusedRevealSecret     = "reveal-secret"
	RefusedSwitchGroup      = "switch-group"
)

var refusedOverAttach = []string{RefusedAddGroup, RefusedBackup, RefusedChangePassphrase, RefusedRevealSecret, RefusedSwitchGroup}

// attachBackoff caps how long a remembered Attach that could not be
// reached waits between tries.
const attachBackoff = time.Minute

// attachment is one Node attached to. Its fields are guarded by s.mu.
type attachment struct {
	id, name string
	gid      string // the Group's ID
	alias    string // this device's alias for the Group
	// hostAlias is the attached Node's alias for the Group, once reached.
	hostAlias string
	n         AttachedNode // nil until reached
	state     string
	problem   *Problem
	alert     bool
	trying    bool // a remembered Attach is being made again
	ctx       context.Context
	end       context.CancelFunc
	notify    *notifier
}

// Attach attaches to nodeID, an online Roster Node of the Group served,
// remembers it, and views it. A Node that has not granted this one an
// Attach shows the command to run on it.
func (s *Shell) Attach(nodeID string) State {
	s.op.Lock()
	defer s.op.Unlock()
	host, st := s.host(), s.State()
	if host == nil || st.View != ViewServed {
		s.fail(problemOf(node.ErrLocked))
		return s.State()
	}
	// One held is viewed; one held but never reached, as when the Node
	// turned a remembered Attach away, is tried again first.
	s.mu.Lock()
	a := s.attachment(nodeID)
	again := a != nil && a.n == nil && !a.trying
	s.mu.Unlock()
	if a != nil && !again {
		return s.view(nodeID)
	}
	gid := s.servedGroupID(host, st.Served)
	n, err := s.d.Attach(s.ctx, host, nodeID)
	if err != nil {
		host := ""
		if a != nil {
			s.mu.Lock()
			host = a.hostAlias
			s.mu.Unlock()
		}
		p := s.attachProblem(err, st.Served, host)
		if a != nil {
			s.attachSet(a, string(node.AttachUnreachable), p)
		}
		s.fail(p)
		return s.State()
	}
	if a == nil {
		a = s.newAttachment(nodeID, gid, st.Served, string(node.AttachUp))
		s.mu.Lock()
		s.attaches = append(s.attaches, a)
		s.mu.Unlock()
	}
	s.hold(a, n)
	s.savePrefs(func(p *prefs.Prefs) {
		p.Attaches = append(slices.DeleteFunc(p.Attaches, func(r prefs.Attach) bool { return r.NodeID == nodeID }),
			prefs.Attach{NodeID: nodeID, GroupID: gid})
	})
	return s.view(nodeID)
}

// Detach ends the Attach to nodeID and forgets it. Viewing it, the
// screens go back to the hosted Node.
func (s *Shell) Detach(nodeID string) State {
	s.op.Lock()
	defer s.op.Unlock()
	s.mu.Lock()
	a := s.attachment(nodeID)
	if a == nil {
		s.mu.Unlock()
		return s.State()
	}
	s.attaches = slices.DeleteFunc(s.attaches, func(x *attachment) bool { return x == a })
	viewed := s.viewing == nodeID
	if viewed {
		s.viewing = ""
	}
	s.mu.Unlock()
	err := s.end(a)
	s.savePrefs(func(p *prefs.Prefs) {
		p.Attaches = slices.DeleteFunc(p.Attaches, func(r prefs.Attach) bool { return r.NodeID == nodeID })
	})
	if err != nil {
		s.fail(problemOf(err))
	}
	if viewed {
		s.serveTalk()
	}
	return s.State()
}

// ViewNode makes the screens work against nodeID, a Node attached to, or
// against the hosted Node for "". It never attaches or detaches.
// It does not wait on s.op, so an Attach still dialling never holds it up.
func (s *Shell) ViewNode(nodeID string) State {
	return s.view(nodeID)
}

func (s *Shell) view(nodeID string) State {
	s.mu.Lock()
	a := s.attachment(nodeID)
	if nodeID != "" && a == nil {
		s.mu.Unlock()
		s.fail(&Problem{Code: "not-attached", Message: "This device is not attached to that one."})
		return s.State()
	}
	same := s.viewing == nodeID
	s.viewing = nodeID
	if a != nil {
		a.alert = false
	}
	s.mu.Unlock()
	if !same {
		// A Plugin install staged is the Node's it was staged on.
		s.plugins.drop()
		s.serveTalk()
	}
	s.set(func(*State) {})
	return s.State()
}

// serveTalk shows the talk of the Node viewed, if it can be read now.
func (s *Shell) serveTalk() {
	s.mu.Lock()
	a := s.viewed()
	var (
		n         AttachedNode
		id, alias string
	)
	if a != nil {
		n, id, alias = a.n, a.id, a.hostAlias
	}
	s.mu.Unlock()
	if a == nil {
		st, host := s.State(), s.host()
		if host != nil && st.View == ViewServed && st.Served != "" {
			s.talk.serve(host, st.Node.ID, st.Served, host.Status())
		} else {
			s.talk.stop()
		}
		return
	}
	if n == nil || alias == "" {
		s.talk.stop()
		return
	}
	s.talk.serve(n, id, alias, n.Status())
}

// newAttachment is an Attach to id in gid, which this device calls alias,
// not reached yet.
func (s *Shell) newAttachment(id, gid, alias, state string) *attachment {
	ctx, end := context.WithCancel(s.ctx)
	a := &attachment{id: id, name: s.rosterName(id), gid: gid, alias: alias, state: state, ctx: ctx, end: end}
	a.notify = newNotifier(s, func(Notice) { s.alert(a) })
	return a
}

// hold makes n the attached Node of a and follows its events, unless a
// was detached meanwhile.
func (s *Shell) hold(a *attachment, n AttachedNode) {
	ev := n.State()
	st := n.Status()
	s.mu.Lock()
	if !slices.Contains(s.attaches, a) {
		s.mu.Unlock()
		n.Detach()
		return
	}
	a.n, a.state, a.problem = n, string(ev.State), problemOrNil(ev.Err)
	if st.Group != "" {
		a.hostAlias = st.Group
	}
	if a.name == "" {
		a.name, _ = n.DisplayName()
	}
	s.mu.Unlock()
	// Subscribed here, so no event after hold is missed.
	events := n.Subscribe(a.ctx)
	s.work.Go(func() { s.followAttach(a, n, events) })
	s.set(func(*State) {})
}

// followAttach applies an attached Node's events until it is detached.
func (s *Shell) followAttach(a *attachment, n AttachedNode, events <-chan node.Event) {
	for {
		var ev node.Event
		select {
		case <-a.ctx.Done():
			return
		case e, open := <-events:
			if !open {
				return
			}
			ev = e
		}
		if ev.Attach != nil {
			s.attachMoved(a, n, *ev.Attach)
			continue
		}
		s.talk.event(n, ev)
		s.mu.Lock()
		group := a.hostAlias
		s.mu.Unlock()
		a.notify.event(group, a.id, ev)
	}
}

// attachMoved shows a's Attach in its new state.
func (s *Shell) attachMoved(a *attachment, n AttachedNode, ev node.AttachEvent) {
	if ev.State == node.AttachDetached {
		return // only Detach detaches, and it forgets a itself
	}
	group := ""
	if ev.State == node.AttachUp {
		group = n.Status().Group
	}
	s.mu.Lock()
	back := ev.State == node.AttachUp && a.state != string(node.AttachUp)
	a.state, a.problem = string(ev.State), s.attachProblemLocked(ev.Err, a.alias, a.hostAlias)
	if group != "" {
		a.hostAlias = group
	}
	viewed := s.viewing == a.id
	s.mu.Unlock()
	if viewed && back {
		// Back after a drop: read the talk again, as a Follow ended.
		s.talk.stop()
		s.serveTalk()
	}
	s.set(func(*State) {})
}

// alert marks a for something that would have notified, unless it is
// viewed.
func (s *Shell) alert(a *attachment) {
	s.mu.Lock()
	changed := s.viewing != a.id && !a.alert
	if changed {
		a.alert = true
	}
	s.mu.Unlock()
	if changed {
		s.set(func(*State) {})
	}
}

// restoreAttaches attaches again to the Nodes remembered in alias, just
// served, that this Shell does not hold. Those it holds the Node resumes
// by itself. s.op is held.
func (s *Shell) restoreAttaches(alias string) {
	host := s.host()
	gid := s.servedGroupID(host, alias)
	s.suspendUnreached(gid)
	if gid == "" {
		return
	}
	var start []*attachment
	s.mu.Lock()
	for _, r := range s.p.Attaches {
		if r.GroupID != gid {
			continue
		}
		a := s.attachment(r.NodeID)
		if a == nil {
			s.mu.Unlock()
			a = s.newAttachment(r.NodeID, gid, alias, AttachConnecting)
			s.mu.Lock()
			s.attaches = append(s.attaches, a)
		} else if a.n != nil || a.trying {
			continue
		}
		a.trying, a.state, a.problem = true, AttachConnecting, nil
		start = append(start, a)
	}
	s.mu.Unlock()
	for _, a := range start {
		s.work.Go(func() { s.reattach(a, gid) })
	}
	if len(start) > 0 {
		s.set(func(*State) {})
	}
}

// reattach makes a's Attach again, trying with backoff while the Node
// cannot be reached and this one serves gid, until a refusal or Detach.
func (s *Shell) reattach(a *attachment, gid string) {
	defer func() {
		s.mu.Lock()
		a.trying = false
		s.mu.Unlock()
	}()
	wait := s.d.RetryEvery
	for {
		host := s.host()
		if host == nil || s.servedGroupID(host, host.Status().Group) != gid {
			s.attachSet(a, string(node.AttachSuspended), nil)
			return
		}
		n, err := s.d.Attach(a.ctx, host, a.id)
		if err == nil {
			s.hold(a, n)
			return
		}
		if a.ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		p := s.attachProblemLocked(err, a.alias, a.hostAlias)
		s.mu.Unlock()
		s.attachSet(a, string(node.AttachUnreachable), p)
		if !errors.Is(err, node.ErrUnreachable) {
			return // turned away: a grant or an upgrade is needed first
		}
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, attachBackoff)
	}
}

// suspendUnreached shows as suspended each Attach never reached whose
// Group is not gid, the Group served now, "" for none. One reached, the
// Node suspends itself.
func (s *Shell) suspendUnreached(gid string) {
	s.mu.Lock()
	changed := false
	for _, a := range s.attaches {
		if a.n == nil && a.gid != gid && a.state != string(node.AttachSuspended) {
			a.state, a.problem, changed = string(node.AttachSuspended), nil, true
		}
	}
	s.mu.Unlock()
	if changed {
		s.set(func(*State) {})
	}
}

// attachSet shows a in state, with why.
func (s *Shell) attachSet(a *attachment, state string, p *Problem) {
	s.mu.Lock()
	a.state, a.problem = state, p
	s.mu.Unlock()
	s.set(func(*State) {})
}

// end ends a's Attach, without forgetting it.
func (s *Shell) end(a *attachment) error {
	s.mu.Lock()
	n := a.n
	s.mu.Unlock()
	a.end()
	if n != nil {
		return n.Detach()
	}
	return nil
}

// dropAttaches ends every Attach without forgetting any, as the hosted
// Node is opened again or the app quits.
func (s *Shell) dropAttaches() {
	s.mu.Lock()
	all := s.attaches
	s.attaches, s.viewing = nil, ""
	s.mu.Unlock()
	for _, a := range all {
		s.end(a)
	}
}

// attachment is the Attach to id, nil if none. s.mu is held.
func (s *Shell) attachment(id string) *attachment {
	for _, a := range s.attaches {
		if a.id == id {
			return a
		}
	}
	return nil
}

// viewed is the Attach viewed, nil for the hosted Node. s.mu is held.
func (s *Shell) viewed() *attachment {
	if s.viewing == "" {
		return nil
	}
	return s.attachment(s.viewing)
}

// servedGroupID is the ID of alias, a Group of host; "" if unformed.
func (s *Shell) servedGroupID(host Node, alias string) string {
	if host == nil || alias == "" {
		return ""
	}
	sums, err := host.Groups(s.ctx)
	if err != nil {
		return ""
	}
	for _, g := range sums {
		if g.Alias == alias {
			return g.GroupID
		}
	}
	return ""
}

// rosterName is id's display name on the served Group's Roster.
func (s *Shell) rosterName(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.roster {
		if r.NodeID == id {
			return r.DisplayName
		}
	}
	return ""
}

// attachProblem is err, from attaching in the Group this device calls
// alias and the Node attached to host ("" while unknown), as the app
// shows it.
func (s *Shell) attachProblem(err error, alias, host string) *Problem {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attachProblemLocked(err, alias, host)
}

// attachProblemLocked is attachProblem with s.mu held. A Node that has
// not granted this one an Attach shows the command that grants it.
func (s *Shell) attachProblemLocked(err error, alias, host string) *Problem {
	if err == nil {
		return nil
	}
	if errors.Is(err, attach.ErrNotGranted) {
		// --group takes that device's own alias for the Group, known only
		// once it was reached.
		group, aside := host, ""
		if group == "" {
			group, aside = alias, " (with that device's own name for the Group, if it differs)"
		}
		return withDetail("not-granted", fmt.Sprintf(
			"That device has not let this one attach. On that device, run: defios attach grant %s --group %s%s",
			s.st.Node.ID, group, aside), err)
	}
	return problemOf(err)
}

// attachState fills st's Attaches, what can be attached to and what the
// viewed Node refuses. s.mu is held.
func (s *Shell) attachState(st *State) {
	if s.viewing != "" && s.viewed() == nil {
		s.viewing = ""
	}
	st.Viewing = s.viewing
	st.Attaches = nil
	for _, a := range s.attaches {
		st.Attaches = append(st.Attaches, Attach{ID: a.id, Name: a.name, Group: a.alias, State: a.state, Problem: a.problem, Alert: a.alert})
	}
	st.Attachable = nil
	if st.View == ViewServed {
		for _, r := range s.roster {
			if r.Reachable && r.NodeID != st.Node.ID && s.attachment(r.NodeID) == nil {
				st.Attachable = append(st.Attachable, NodeInfo{Name: r.DisplayName, ID: r.NodeID})
			}
		}
	}
	st.Refused = nil
	if a := s.viewed(); a != nil {
		st.Refused = refusedOverAttach
		st.EditGroup = a.hostAlias
		if st.EditGroup == "" {
			st.EditGroup = a.alias
		}
		st.EditGroupServed = a.state == string(node.AttachUp)
	}
}
