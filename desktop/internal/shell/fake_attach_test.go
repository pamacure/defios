package shell_test

import (
	"context"
	"sync"

	"defios.com/desktop/internal/shell"
	"defios.com/internal/node"
)

// gidOf is the fakes' Group ID for a valid Group alias.
func gidOf(alias string) string { return "gid-" + alias }

// fakeAttached is a Node another machine hosts, attached to: a fakeNode
// acting as that Node, whose Attach state the test moves.
type fakeAttached struct {
	*fakeNode
	gid string // the Group it is attached in

	amu      sync.Mutex
	state    node.AttachEvent
	detached bool
}

// remoteNode is a Node with id and name that another machine hosts,
// serving group, which Attach can reach from the rig's Node.
func (r *rig) remoteNode(id, name, group string) *fakeAttached {
	if r.remote == nil {
		r.remote = map[string]*fakeAttached{}
	}
	a := &fakeAttached{fakeNode: &fakeNode{id: id, name: name, groups: []string{group}, served: group}}
	a.status = node.Status{Group: group, Serving: true}
	r.remote[id] = a
	r.node.roster = append(r.node.roster, node.RosterNode{NodeID: id, DisplayName: name, Reachable: true})
	if r.node.roster[0].NodeID != r.node.NodeID() {
		r.node.roster = append([]node.RosterNode{{NodeID: r.node.NodeID(), DisplayName: r.node.name, Reachable: true}}, r.node.roster...)
	}
	r.node.onServe = r.served
	return a
}

// served suspends the Attaches whose Group is not group and resumes those
// whose Group is, as a Host does on Unlock, Lock and Switch.
func (r *rig) served(group string) {
	for _, a := range r.remote {
		a.amu.Lock()
		live := a.gid != "" && !a.detached
		mine := a.gid == gidOf(group)
		a.amu.Unlock()
		switch {
		case !live:
		case mine:
			a.move(node.AttachUp, nil)
		default:
			a.move(node.AttachSuspended, nil)
		}
	}
}

// attach is Deps.Attach over the rig's remote Nodes.
func (r *rig) attach(_ context.Context, host shell.Node, id string) (shell.AttachedNode, error) {
	r.mu.Lock()
	r.attachN++
	err := r.refuse[id]
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	a := r.remote[id]
	served := host.Status().Group
	if a == nil || served == "" {
		return nil, node.ErrNotAttachable
	}
	a.amu.Lock()
	a.gid, a.detached = gidOf(served), false
	a.state = node.AttachEvent{NodeID: id, State: node.AttachUp}
	a.amu.Unlock()
	return a, nil
}

func (r *rig) attachCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.attachN
}

func (a *fakeAttached) State() node.AttachEvent {
	a.amu.Lock()
	defer a.amu.Unlock()
	return a.state
}

func (a *fakeAttached) Detach() error {
	a.amu.Lock()
	a.detached = true
	a.amu.Unlock()
	a.move(node.AttachDetached, nil)
	return nil
}

func (a *fakeAttached) isDetached() bool {
	a.amu.Lock()
	defer a.amu.Unlock()
	return a.detached
}

// move puts the Attach in state, with why, and tells its subscribers.
func (a *fakeAttached) move(state node.AttachState, why error) {
	ev := node.AttachEvent{NodeID: a.NodeID(), State: state, Err: why}
	a.amu.Lock()
	a.state = ev
	a.amu.Unlock()
	a.emit(node.Event{Attach: &ev})
}

// SetSecret fails while the Attach is not up, as every call over one does.
func (a *fakeAttached) SetSecret(ctx context.Context, group, name, value string, p node.Passphrase) error {
	if a.State().State != node.AttachUp {
		return node.ErrUnreachable
	}
	return a.fakeNode.SetSecret(ctx, group, name, value, p)
}
