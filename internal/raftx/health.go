package raftx

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/hashicorp/raft"

	"defios.com/internal/group"
)

// Raft logs every failed heartbeat, append and vote request: several lines
// a second for as long as a Node is down, which in a Group of three is a
// normal way to run (one Node kept offline) and in any Group can last for
// days. Those lines are dropped here, and health logs what they add up to
// instead, once, when it changes: who leads, whether a leader is missing,
// and which Nodes the leader cannot reach.

// routine is raft's per-attempt reporting of a peer it cannot reach or an
// election in progress. health stands in for all of it.
var routine = map[string]bool{
	"failed to heartbeat to":                            true,
	"failed to appendEntries to":                        true,
	"failed to pipeline appendEntries":                  true,
	"failed to start pipeline replication to":           true,
	"failed to contact":                                 true,
	"failed to contact quorum of nodes, stepping down":  true,
	"failed to make requestVote RPC":                    true,
	"heartbeat timeout reached, starting election":      true,
	"Election timeout reached, restarting election":     true,
	"new leader elected, stepping down":                 true,
	"rejecting vote request since we have a leader":     true,
	"rejecting pre-vote request since we have a leader": true,
	"peer has newer term, stopping replication":         true,
}

// quiet reports whether raft's log line is routine. A failed decode is
// routine only when this Node's own transport is shutting down.
func quiet(_ hclog.Level, msg string, args ...any) bool {
	if msg == "failed to decode incoming command" {
		for _, a := range args {
			if err, ok := a.(error); ok && errors.Is(err, raft.ErrTransportShutdown) {
				return true
			}
		}
		return false
	}
	return routine[msg]
}

// newLogger is raft's logger: warnings and errors that are not routine,
// each line through logf as "raft: [LEVEL] ...".
func newLogger(logf func(string, ...any)) hclog.Logger {
	return hclog.New(&hclog.LoggerOptions{
		Level:       hclog.Warn,
		Output:      &logWriter{logf: logf},
		DisableTime: true, // serve's other lines carry none either
		Exclude:     quiet,
	})
}

// logWriter turns raft's log lines into Logf calls.
type logWriter struct {
	logf func(string, ...any)
}

func (w *logWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			w.logf("raft: %s", line)
		}
	}
	return len(p), nil
}

// unreachableAfter is how long the leader goes without reaching a Node
// before it says so: long enough that a dropped heartbeat or two is not
// news.
var unreachableAfter = electionTimeout

// leaderlessGrace is how long this replica goes without a leader before it
// says so: long enough for an election to settle, so a leader that steps
// down or restarts logs only who leads next.
var leaderlessGrace = 2 * electionTimeout

// health logs the Group's state as this replica sees it, each time it
// changes. It is fed one observation at a time, by one goroutine.
type health struct {
	logf   func(string, ...any)
	self   raft.ServerID
	roster group.Roster

	leader      raft.ServerID          // "" while none is known
	saidLeader  bool                   // the current leader (or lack of one) is logged
	unreachable map[raft.ServerID]bool // Nodes this leader has said it cannot reach
}

func newHealth(logf func(string, ...any), self raft.ServerID, roster group.Roster) *health {
	return &health{logf: logf, self: self, roster: roster, unreachable: map[raft.ServerID]bool{}}
}

// observe takes one of raft's observations.
func (h *health) observe(o any) {
	switch o := o.(type) {
	case raft.LeaderObservation:
		h.leaderIs(o.LeaderID)
	case raft.FailedHeartbeatObservation:
		if h.unreachable[o.PeerID] || time.Since(o.LastContact) < unreachableAfter {
			return
		}
		h.unreachable[o.PeerID] = true
		h.logf("raft: %s is not reachable; %s", h.name(o.PeerID), h.reach())
	case raft.ResumedHeartbeatObservation:
		if !h.unreachable[o.PeerID] {
			return
		}
		delete(h.unreachable, o.PeerID)
		h.logf("raft: %s is reachable again; %s", h.name(o.PeerID), h.reach())
	}
}

// leaderIs records a change of leader. A leader is logged at once; the
// lack of one only by leaderless, once it outlasts leaderlessGrace.
func (h *health) leaderIs(id raft.ServerID) {
	if id != h.self {
		clear(h.unreachable) // only a leader hears heartbeats fail
	}
	h.leader = id
	h.saidLeader = id != ""
	if id == "" {
		return
	}
	if id == h.self {
		h.logf("raft: this Node leads the Group")
		return
	}
	h.logf("raft: %s leads the Group", h.name(id))
}

// leaderless logs that no leader is known, once per spell without one.
func (h *health) leaderless() {
	if h.leader != "" || h.saidLeader {
		return
	}
	h.saidLeader = true
	n := len(h.roster.Nodes())
	h.logf("raft: no leader; writes wait until %d of the Group's %d Nodes reach each other", n/2+1, n)
}

// reach is how many of the Group's Nodes this leader reaches, itself
// included.
func (h *health) reach() string {
	n := len(h.roster.Nodes())
	return fmt.Sprintf("this leader reaches %d of the Group's %d Nodes", n-len(h.unreachable), n)
}

// name is a Roster Node's display name and tsnet hostname.
func (h *health) name(id raft.ServerID) string {
	for _, n := range h.roster.Nodes() {
		if serverID(n.NodeID) == id {
			return fmt.Sprintf("%s (%s)", n.DisplayName, n.TsnetHostname)
		}
	}
	return string(id)
}
