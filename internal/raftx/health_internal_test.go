package raftx

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/hashicorp/raft"

	"defios.com/internal/group"
	"defios.com/internal/identity"
)

// trio is a three-Node Roster and the Raft ids of its Nodes.
func trio(t *testing.T) (group.Roster, []raft.ServerID) {
	t.Helper()
	var members []group.RosterNode
	var ids []raft.ServerID
	for _, name := range []string{"alice", "bob", "carol"} {
		n, err := identity.Generate()
		if err != nil {
			t.Fatal(err)
		}
		members = append(members, group.RosterNode{Public: n.Public, DisplayName: name, TsnetHostname: "defios-" + name})
		ids = append(ids, serverID(n.NodeID))
	}
	return group.NewRoster(members...), ids
}

// logged collects what a health logs, and hands over what is new.
type logged struct{ lines []string }

func (l *logged) logf(format string, args ...any) {
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logged) take() []string {
	out := l.lines
	l.lines = nil
	return out
}

func expectLines(t *testing.T, l *logged, want ...string) {
	t.Helper()
	if got := l.take(); !slices.Equal(got, want) {
		t.Fatalf("logged %q; want %q", got, want)
	}
}

func TestHealthLogsALeaderAtOnceAndItsLackOnlyWhenTold(t *testing.T) {
	roster, ids := trio(t)
	var l logged
	h := newHealth(l.logf, ids[0], roster)

	h.observe(raft.LeaderObservation{LeaderID: ids[1]})
	expectLines(t, &l, "raft: bob (defios-bob) leads the Group")

	h.observe(raft.LeaderObservation{LeaderID: ""})
	expectLines(t, &l) // an election may settle within the grace

	h.observe(raft.LeaderObservation{LeaderID: ids[0]})
	expectLines(t, &l, "raft: this Node leads the Group")

	h.observe(raft.LeaderObservation{LeaderID: ""})
	h.leaderless()
	h.leaderless()
	expectLines(t, &l, "raft: no leader; writes wait until 2 of the Group's 3 Nodes reach each other")

	h.leaderless() // a grace that fires once a leader is known says nothing
	h.observe(raft.LeaderObservation{LeaderID: ids[2]})
	h.leaderless()
	expectLines(t, &l, "raft: carol (defios-carol) leads the Group")
}

func TestHealthLogsANodeTheLeaderCannotReachOnceEachWay(t *testing.T) {
	roster, ids := trio(t)
	var l logged
	h := newHealth(l.logf, ids[0], roster)
	h.observe(raft.LeaderObservation{LeaderID: ids[0]})
	l.take()

	h.observe(raft.FailedHeartbeatObservation{PeerID: ids[2], LastContact: time.Now()})
	expectLines(t, &l) // one missed heartbeat is not news

	stale := time.Now().Add(-unreachableAfter)
	for range 5 {
		h.observe(raft.FailedHeartbeatObservation{PeerID: ids[2], LastContact: stale})
	}
	expectLines(t, &l, "raft: carol (defios-carol) is not reachable; this leader reaches 2 of the Group's 3 Nodes")

	h.observe(raft.ResumedHeartbeatObservation{PeerID: ids[2]})
	h.observe(raft.ResumedHeartbeatObservation{PeerID: ids[2]})
	expectLines(t, &l, "raft: carol (defios-carol) is reachable again; this leader reaches 3 of the Group's 3 Nodes")

	// A blip short of unreachableAfter was never reported, so its end is not either.
	h.observe(raft.FailedHeartbeatObservation{PeerID: ids[1], LastContact: time.Now()})
	h.observe(raft.ResumedHeartbeatObservation{PeerID: ids[1]})
	expectLines(t, &l)
}

func TestHealthForgetsUnreachableNodesWhenItStopsLeading(t *testing.T) {
	roster, ids := trio(t)
	var l logged
	h := newHealth(l.logf, ids[0], roster)
	h.observe(raft.LeaderObservation{LeaderID: ids[0]})
	h.observe(raft.FailedHeartbeatObservation{PeerID: ids[2], LastContact: time.Now().Add(-unreachableAfter)})
	l.take()

	h.observe(raft.LeaderObservation{LeaderID: ids[1]})
	h.observe(raft.LeaderObservation{LeaderID: ids[0]})
	h.observe(raft.FailedHeartbeatObservation{PeerID: ids[2], LastContact: time.Now().Add(-unreachableAfter)})
	expectLines(t, &l,
		"raft: bob (defios-bob) leads the Group",
		"raft: this Node leads the Group",
		"raft: carol (defios-carol) is not reachable; this leader reaches 2 of the Group's 3 Nodes")
}

func TestQuietDropsOnlyRaftsRoutineLines(t *testing.T) {
	for _, c := range []struct {
		msg  string
		args []any
		want bool
	}{
		{"failed to heartbeat to", []any{"peer", "defios-carol:4632", "error", errors.New("connection refused")}, true},
		{"failed to make requestVote RPC", nil, true},
		{"Election timeout reached, restarting election", nil, true},
		{"failed to decode incoming command", []any{"error", raft.ErrTransportShutdown}, true},
		{"failed to decode incoming command", []any{"error", errors.New("msgpack: bad")}, false},
		{"failed to take snapshot", []any{"error", errors.New("disk full")}, false},
		{"failed to install snapshot", nil, false},
	} {
		if got := quiet(hclog.Error, c.msg, c.args...); got != c.want {
			t.Errorf("quiet(%q, %v) = %v; want %v", c.msg, c.args, got, c.want)
		}
	}
}
