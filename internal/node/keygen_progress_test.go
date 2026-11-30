package node_test

import (
	"context"
	"testing"
	"time"

	"defios.com/internal/node"
	"defios.com/internal/session"
)

// eventually polls read until ok holds of what it returns.
func eventually[T any](t *testing.T, read func() (T, error), ok func(T) bool) T {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v, err := read()
		if err == nil && ok(v) {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("never held: %+v, %v", v, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func runningOn(s node.Session) []string {
	var out []string
	for _, r := range s.RunningOn {
		out = append(out, r.DisplayName)
	}
	return out
}

func TestAnOpenKeygenShowsWhoStartedItWhoAcceptedHereAndWhereItRuns(t *testing.T) {
	alice, bob := formed(t)
	ctx := context.Background()
	started := eventually(t, func() (node.Session, error) {
		return alice.h.StartKeygen(ctx, "alpha", node.Keygen{Curve: "ecdsa", T: 2})
	}, func(node.Session) bool { return true })
	if started.StartedBy != (session.NodeRef{NodeID: alice.id, DisplayName: "alice"}) || started.AcceptedHere == nil || !*started.AcceptedHere {
		t.Fatalf("started = %+v", started)
	}
	only := func(mb *member) func() (node.Session, error) {
		return func() (node.Session, error) {
			list, err := mb.h.Sessions(ctx, "alpha")
			if err != nil || len(list) != 1 {
				return node.Session{}, err
			}
			return list[0], nil
		}
	}

	// alice's engine runs on her start; bob's waits on his accept.
	s := eventually(t, only(bob), func(s node.Session) bool { return len(s.RunningOn) == 1 })
	if s.StartedBy != (session.NodeRef{NodeID: alice.id, DisplayName: "alice"}) || s.RunningOn[0].NodeID != alice.id || runningOn(s)[0] != "alice" {
		t.Fatalf("bob sees %+v", s)
	}
	if s.AcceptedHere == nil || *s.AcceptedHere {
		t.Fatalf("bob's accepted_here before he accepts = %v", s.AcceptedHere)
	}
	if s, _ := only(alice)(); s.AcceptedHere == nil || !*s.AcceptedHere {
		t.Fatalf("alice's accepted_here = %v; her start is her accept", s.AcceptedHere)
	}

	if err := bob.h.AcceptSession(ctx, "alpha", started.SessionID, "", ""); err != nil {
		t.Fatal(err)
	}
	s = eventually(t, only(alice), func(s node.Session) bool { return len(s.RunningOn) == 2 })
	if got := runningOn(s); got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("running_on = %v", got)
	}
	s, _ = only(bob)()
	if s.AcceptedHere == nil || !*s.AcceptedHere {
		t.Fatalf("bob's accepted_here after he accepts = %v", s.AcceptedHere)
	}
	d, err := bob.h.InspectSession(ctx, "alpha", started.SessionID)
	if err != nil || len(d.RunningOn) != 2 || d.AcceptedHere == nil || !*d.AcceptedHere || d.StartedBy.DisplayName != "alice" {
		t.Fatalf("inspect = %+v, %v", d, err)
	}
	convs, err := bob.h.Conversations(ctx, "alpha")
	if err != nil || len(convs.Keygens) != 1 || len(convs.Keygens[0].RunningOn) != 2 || convs.Keygens[0].AcceptedHere == nil {
		t.Fatalf("keygens = %+v, %v", convs.Keygens, err)
	}

	// A Node that serves nothing cannot say what it accepted.
	if err := bob.h.Lock(); err != nil {
		t.Fatal(err)
	}
	if s, err = only(bob)(); err != nil || s.AcceptedHere != nil || len(s.RunningOn) != 2 {
		t.Fatalf("bob locked sees %+v, %v", s, err)
	}
}

func TestARoundFromAnotherNodeIsASessionEvent(t *testing.T) {
	alice, bob := formed(t)
	ctx := context.Background()
	started := eventually(t, func() (node.Session, error) {
		return alice.h.StartKeygen(ctx, "alpha", node.Keygen{Curve: "ecdsa", T: 2})
	}, func(node.Session) bool { return true })
	eventually(t, func() (struct{}, error) {
		return struct{}{}, bob.h.AcceptSession(ctx, "alpha", started.SessionID, "", "")
	}, func(struct{}) bool { return true })
	next(t, alice.events, func(ev node.Event) *node.SessionEvent {
		if s := sessionEvent(ev); s != nil && s.Session.SessionID == started.SessionID && len(s.Session.RunningOn) == 2 {
			return s
		}
		return nil
	})
}
