package serve_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/serve"
)

// startRunning starts serve with serve.Start, for the in-process API a
// host uses, and waits for the tailnet.
func (n *node) startRunning(t *testing.T) *serve.Running {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r, err := serve.Start(ctx, n.options())
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	var once sync.Once
	n.stop = func() { once.Do(func() { cancel(); r.Wait() }) }
	t.Cleanup(n.stop)
	deadline := time.Now().Add(5 * time.Second)
	for !r.NodeStatus(ctx).TailnetUp {
		if time.Now().After(deadline) {
			t.Fatal("serve never came up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return r
}

func reachable(st serve.NodeStatus, id identity.ID) bool {
	for _, r := range st.Roster {
		if r.NodeID == id {
			return r.Reachable
		}
	}
	return false
}

// One Node may belong to several Groups, presenting one identity in each.
// While bob serves another Group that alice also belongs to, alice serving
// theirs sees bob as not reachable, and her Raft does not reach his other
// Group's (ADR 0047).
func TestANodeServingAnotherGroupIsNotReached(t *testing.T) {
	ctx := context.Background()
	tn := newFakeNet()
	alice, bob := newNodeOn(t, tn, "alice"), newNodeOn(t, tn, "bob")
	// The same Nodes in a second Group of three, each on that Group's own
	// tailnet machine, as each Group of a Node joins under its own name.
	alice2, bob2, carol := newNodeOn(t, tn, "alice-g2"), newNodeOn(t, tn, "bob-g2"), newNodeOn(t, tn, "carol")
	alice2.id, bob2.id = alice.id, bob.id

	all := map[string]*node{"100.64.0.1": alice, "100.64.0.2": bob, "100.64.0.4": alice2, "100.64.0.5": bob2, "100.64.0.6": carol}
	online := map[string]bool{}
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
		tn.at(ip, n.tailnet)
	}

	// The second Group first: formed, then alice's copy of it stops.
	for _, ip := range []string{"100.64.0.4", "100.64.0.5", "100.64.0.6"} {
		online[ip] = true
	}
	setPeers()
	alice2.start(t)
	bob2.start(t)
	carol.start(t)
	ids := []identity.ID{alice.id.NodeID, bob.id.NodeID, carol.id.NodeID}
	if _, err := alice2.client().GroupCreate(ctx, ids); err != nil {
		t.Fatal(err)
	}
	g2 := group.GroupID(ids)
	for _, n := range []*node{bob2, carol} {
		if _, err := n.client().GroupAccept(ctx, g2); err != nil {
			t.Fatal(err)
		}
	}
	bob2.joins(t, g2, 3)
	carol.joins(t, g2, 3)
	alice2.stop()
	online["100.64.0.4"] = false

	// alice and bob's own Group, both serving it, then bob switches.
	online["100.64.0.1"], online["100.64.0.2"] = true, true
	online["100.64.0.5"] = false // bob serves one Group at a time
	setPeers()
	ra := alice.startRunning(t)
	bob.start(t)
	g1 := formValid(t, alice, bob)
	alice.joins(t, g1, 2)
	bob.joins(t, g1, 2)
	if st := ra.NodeStatus(ctx); !reachable(st, bob.id.NodeID) {
		t.Fatalf("bob serving alice's Group is not reachable: %+v", st.Roster)
	}

	bob.stop()
	online["100.64.0.2"], online["100.64.0.5"] = false, true
	setPeers()
	// The leader alice knew steps down, or goes, once bob stops.
	for settle := time.Now().Add(10 * time.Second); ra.NodeStatus(ctx).HasLeader; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(settle) {
			t.Fatal("alice kept a leader after bob stopped")
		}
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		st := ra.NodeStatus(ctx)
		if reachable(st, bob.id.NodeID) {
			t.Fatalf("bob serving another Group shows reachable: %+v", st.Roster)
		}
		if st.HasLeader {
			t.Fatalf("alice's Group of two has a leader %s with bob serving another Group", st.Leader.String()[:8])
		}
		time.Sleep(200 * time.Millisecond)
	}
	// The other Group is untouched and still commits.
	if _, err := bob2.client().ConversationSend(ctx, "still here", nil); err != nil {
		t.Fatalf("send in the other Group: %v", err)
	}
	carol.groupLevelRows(t, g2, 1)
}
