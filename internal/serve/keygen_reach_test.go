package serve_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/serve"
)

// trio is three Nodes on one fake tailnet forming a valid Group, each
// seeing the others online. offline takes one off the tailnet as its
// control plane would report it.
func trio(t *testing.T) (a, b, c *node, offline func(*node)) {
	t.Helper()
	ctx := context.Background()
	tn := newFakeNet()
	a, b, c = newNodeOn(t, tn, "alice"), newNodeOn(t, tn, "bob"), newNodeOn(t, tn, "carol")
	all := map[string]*node{"100.64.0.1": a, "100.64.0.2": b, "100.64.0.3": c}
	online := map[string]bool{"100.64.0.1": true, "100.64.0.2": true, "100.64.0.3": true}
	setPeers := func() {
		for ip, n := range all {
			var peers []serve.Peer
			for pip, p := range all {
				if pip != ip {
					peers = append(peers, serve.Peer{Hostname: p.tailnet.hostname, IP: pip, Online: online[pip]})
				}
			}
			n.tailnet.mu.Lock()
			n.tailnet.peers = peers
			n.tailnet.mu.Unlock()
		}
	}
	for ip, n := range all {
		recordsStances(n)
		tn.at(ip, n.tailnet)
	}
	setPeers()
	for _, n := range []*node{a, b, c} {
		n.start(t)
	}
	ids := []identity.ID{a.id.NodeID, b.id.NodeID, c.id.NodeID}
	if _, err := a.client().GroupCreate(ctx, ids); err != nil {
		t.Fatal(err)
	}
	gid := group.GroupID(ids)
	for _, n := range []*node{b, c} {
		if _, err := n.client().GroupAccept(ctx, gid); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []*node{a, b, c} {
		n.joins(t, gid, 3)
	}
	offline = func(n *node) {
		n.stop()
		for ip, m := range all {
			if m == n {
				online[ip] = false
			}
		}
		setPeers()
	}
	return a, b, c, offline
}

// A keygen needs every Roster Node live, so session start refuses while one
// is unreachable, naming it, and appends nothing (ADR 0049).
func TestSessionStartRefusesWhileARosterNodeIsUnreachable(t *testing.T) {
	a, _, c, offline := trio(t)
	offline(c)
	ctx := context.Background()

	_, err := a.client().SessionStart(ctx, "ecdsa", 2, "", "", "")
	var down *serve.NodesUnreachableError
	if !errors.As(err, &down) || !errors.Is(err, serve.ErrNodesUnreachable) {
		t.Fatalf("err = %v; want NodesUnreachableError", err)
	}
	if len(down.Nodes) != 1 || down.Nodes[0].NodeID != c.id.NodeID || down.Nodes[0].DisplayName != "carol" {
		t.Fatalf("named %+v; want carol alone", down.Nodes)
	}
	if !strings.Contains(err.Error(), "carol") || !strings.Contains(err.Error(), c.id.NodeID.String()[:8]) {
		t.Errorf("message %q does not name carol", err)
	}
	if got := len(sessionStarts(t, a)); got != 0 {
		t.Fatalf("session.start rows = %d, want none", got)
	}
}

// With every Roster Node reachable, session start goes on as before.
func TestSessionStartGoesOnWithEveryRosterNodeReachable(t *testing.T) {
	a, _, _, _ := trio(t)
	ctx := context.Background()
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, err := a.client().SessionStart(ctx, "ecdsa", 2, "", "", "")
		if err == nil {
			break
		}
		if errors.Is(err, serve.ErrNodesUnreachable) || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
