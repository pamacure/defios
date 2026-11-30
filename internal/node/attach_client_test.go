package node_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"defios.com/internal/attach"
	"defios.com/internal/node"
)

// attached is bob's Attach to alice, opened from bob's own Host.
func (hs *hosting) attached(t *testing.T) *node.Attached {
	t.Helper()
	a, err := hs.bob.h.Attach(context.Background(), hs.alice.id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Detach() })
	return a
}

// attachState reads events until an Attach event in state want.
func attachState(t *testing.T, events <-chan node.Event, want node.AttachState) node.AttachEvent {
	t.Helper()
	return next(t, events, func(ev node.Event) *node.AttachEvent {
		if ev.Attach != nil && ev.Attach.State == want {
			return ev.Attach
		}
		return nil
	})
}

func TestAnAttachedNodeActsAsTheNodeAttachedTo(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	var n node.Node = hs.attached(t)
	ctx := context.Background()

	if n.NodeID() != hs.alice.id {
		t.Fatalf("NodeID = %s; want alice's", n.NodeID())
	}
	groups, err := n.Groups(ctx)
	if err != nil || len(groups) != 1 || groups[0].Alias != "alpha" {
		t.Fatalf("Groups = %+v, %v; want alpha alone", groups, err)
	}
	if st := n.Status(); !st.Serving || st.Group != "alpha" {
		t.Fatalf("Status = %+v; want alice serving alpha", st)
	}
	sent, err := n.Send(ctx, "alpha", node.GroupTalk, node.Outgoing{Text: "from bob's desk"})
	if err != nil {
		t.Fatal(err)
	}
	retry(t, func() error {
		msgs, err := hs.alice.h.Messages(ctx, "alpha", node.GroupTalk)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(msgs, func(m node.Message) bool { return m.MsgID == sent.MsgID }); i < 0 || msgs[i].NodeID != hs.alice.id {
			return fmt.Errorf("alice's talk = %+v; want the message, written as alice", msgs)
		}
		return nil
	})
	// Calls the desktop's screens make beyond the CLI's cross too.
	if err := n.MarkRead(ctx, "alpha", node.GroupTalk, 1); err != nil {
		t.Fatalf("MarkRead = %v", err)
	}
	if runs, err := n.JobRuns(ctx, "alpha", "", 5); err != nil || len(runs) != 0 {
		t.Fatalf("JobRuns = %+v, %v; want none", runs, err)
	}
	if _, err := n.JobRun(ctx, "alpha", 999); !errors.Is(err, node.ErrNoJobRun) {
		t.Fatalf("JobRun(999) = %v; want ErrNoJobRun", err)
	}
	if _, err := n.Jobs(ctx, "beta"); !errors.Is(err, node.ErrUnknownGroup) {
		t.Fatalf("Jobs(beta) = %v; want ErrUnknownGroup", err)
	}
	// Refused before anything crosses the wire: no passphrase is sent.
	if err := n.Unlock("guess", "alpha"); !errors.Is(err, node.ErrNotOverAttach) {
		t.Fatalf("Unlock = %v; want ErrNotOverAttach", err)
	}
	if err := n.CheckPassphrase("guess"); !errors.Is(err, node.ErrNotOverAttach) {
		t.Fatalf("CheckPassphrase = %v; want ErrNotOverAttach", err)
	}
	if _, _, err := n.RevealSecret(ctx, "alpha", "X", nil); !errors.Is(err, node.ErrNotOverAttach) {
		t.Fatalf("RevealSecret = %v; want ErrNotOverAttach", err)
	}
}

func TestAnUngrantedAttachIsRefused(t *testing.T) {
	hs := formedForAttach(t)
	if _, err := hs.bob.h.Attach(context.Background(), hs.alice.id); !errors.Is(err, attach.ErrNotGranted) {
		t.Fatalf("Attach = %v; want ErrNotGranted", err)
	}
}

func TestOnlyARosterNodeServingTheGroupCanBeAttached(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	ctx := context.Background()
	if _, err := hs.bob.h.Attach(ctx, hs.bob.id); !errors.Is(err, node.ErrNotAttachable) {
		t.Fatalf("Attach to itself = %v; want ErrNotAttachable", err)
	}
	if _, err := hs.bob.h.Attach(ctx, "00"+hs.alice.id[2:]); !errors.Is(err, node.ErrNotAttachable) {
		t.Fatalf("Attach off the Roster = %v; want ErrNotAttachable", err)
	}
	// alice serving another Group is not alice serving this one.
	if err := hs.alice.h.Switch("beta"); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.bob.h.Attach(ctx, hs.alice.id); !errors.Is(err, node.ErrUnreachable) {
		t.Fatalf("Attach to alice serving beta = %v; want ErrUnreachable", err)
	}
	if err := hs.bob.h.Lock(); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.bob.h.Attach(ctx, hs.alice.id); !errors.Is(err, node.ErrLocked) {
		t.Fatalf("Attach from a locked Node = %v; want ErrLocked", err)
	}
}

func TestSubscribeAndFollowAreCarriedLive(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	n := hs.attached(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := n.Subscribe(ctx)
	if st := next(t, events, func(ev node.Event) *node.Status { return ev.Status }); st.Group != "alpha" {
		t.Fatalf("first status = %+v", st)
	}
	attachState(t, events, node.AttachUp)
	follow, err := n.Follow(ctx, "alpha", node.GroupTalk)
	if err != nil {
		t.Fatal(err)
	}
	defer follow.Close()
	sent, err := hs.alice.h.Send(ctx, "alpha", node.GroupTalk, node.Outgoing{Text: "seen live"})
	if err != nil {
		t.Fatal(err)
	}
	next(t, events, func(ev node.Event) *node.MessageEvent {
		if ev.Message != nil && ev.Message.Message.MsgID == sent.MsgID {
			return ev.Message
		}
		return nil
	})
}

// A dropped Attach shows as unreachable, its calls fail rather than queue,
// and it comes back on its own.
func TestADroppedAttachIsUnreachableThenReconnects(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	n := hs.attached(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := n.Subscribe(ctx)
	attachState(t, events, node.AttachUp)

	// alice stops serving alpha: the Attach drops, and stays down while
	// she serves beta.
	if err := hs.alice.h.Switch("beta"); err != nil {
		t.Fatal(err)
	}
	down := attachState(t, events, node.AttachUnreachable)
	if !errors.Is(down.Err, node.ErrUnreachable) {
		t.Fatalf("unreachable with %v", down.Err)
	}
	if _, err := n.Jobs(ctx, "alpha"); !errors.Is(err, node.ErrUnreachable) {
		t.Fatalf("Jobs while unreachable = %v; want ErrUnreachable", err)
	}
	if st := n.Status(); st.Serving || !errors.Is(st.Err, node.ErrUnreachable) {
		t.Fatalf("Status while unreachable = %+v", st)
	}

	if err := hs.alice.h.Switch("alpha"); err != nil {
		t.Fatal(err)
	}
	attachState(t, events, node.AttachUp)
	if _, err := n.Jobs(ctx, "alpha"); err != nil {
		t.Fatalf("Jobs after reconnecting = %v", err)
	}
}

// Locking or switching the attaching Node suspends its Attaches without
// forgetting them; serving their Group again resumes them.
func TestLockingOrSwitchingTheLocalNodeSuspendsItsAttaches(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	n := hs.attached(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := n.Subscribe(ctx)
	attachState(t, events, node.AttachUp)

	if err := hs.bob.h.Switch("beta"); err != nil {
		t.Fatal(err)
	}
	attachState(t, events, node.AttachSuspended)
	if _, err := n.Jobs(ctx, "alpha"); !errors.Is(err, node.ErrSuspended) {
		t.Fatalf("Jobs while suspended = %v; want ErrSuspended", err)
	}
	if e := hs.logged(t, 1)[0]; e.Reason != attach.ReasonDetached {
		t.Fatalf("alice logged %+v; want a detach", e)
	}
	if err := hs.bob.h.Switch("alpha"); err != nil {
		t.Fatal(err)
	}
	attachState(t, events, node.AttachUp)

	if err := hs.bob.h.Lock(); err != nil {
		t.Fatal(err)
	}
	attachState(t, events, node.AttachSuspended)
	if err := hs.bob.h.Unlock(passphrase, "alpha"); err != nil {
		t.Fatal(err)
	}
	attachState(t, events, node.AttachUp)
	if _, err := n.Jobs(ctx, "alpha"); err != nil {
		t.Fatalf("Jobs after resuming = %v", err)
	}
}

func TestDetachingEndsTheAttach(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	n := hs.attached(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := n.Subscribe(ctx)
	attachState(t, events, node.AttachUp)
	if err := n.Detach(); err != nil {
		t.Fatal(err)
	}
	if e := hs.logged(t, 1)[0]; e.Reason != attach.ReasonDetached {
		t.Fatalf("alice logged %+v", e)
	}
	if _, err := n.Jobs(ctx, "alpha"); !errors.Is(err, node.ErrDetached) {
		t.Fatalf("Jobs after Detach = %v; want ErrDetached", err)
	}
	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, open := <-events:
			if !open {
				return
			}
		case <-timeout:
			t.Fatal("Subscribe outlived the Detach")
		}
	}
}

// The errors a front end tells apart cross an Attach as the same typed
// errors the in-process Host returns.
func TestTypedErrorsCrossAnAttach(t *testing.T) {
	roundTrip := func(err error) error { return node.DecodeAttachError(node.EncodeAttachError(err)) }
	for _, s := range []error{node.ErrAlreadyDefined, node.ErrNotDefined, node.ErrNoJob, node.ErrNoJobRun, node.ErrUnknownProfile, node.ErrLocked} {
		if got := roundTrip(fmt.Errorf("wrapped: %w", s)); !errors.Is(got, s) || got.Error() != "wrapped: "+s.Error() {
			t.Errorf("%v crossed as %v", s, got)
		}
	}
	var invalid *node.InvalidError
	if got := roundTrip(&node.InvalidError{Field: "max_turns", Err: errors.New("max_turns must be at least 1")}); !errors.As(got, &invalid) ||
		invalid.Field != "max_turns" || invalid.Error() != "max_turns must be at least 1" {
		t.Errorf("an InvalidError crossed as %#v", got)
	}
	var cfg *node.ConfigError
	if got := roundTrip(&node.ConfigError{Err: errors.New("bad toml")}); !errors.As(got, &cfg) || cfg.Error() != "bad toml" {
		t.Errorf("a ConfigError crossed as %#v", got)
	}
	var unreach *node.NodesUnreachableError
	if got := roundTrip(&node.NodesUnreachableError{Nodes: []node.RosterNode{{NodeID: "ab"}}, Err: errors.New("down")}); !errors.As(got, &unreach) ||
		len(unreach.Nodes) != 1 || unreach.Nodes[0].NodeID != "ab" || unreach.Error() != "down" {
		t.Errorf("a NodesUnreachableError crossed as %#v", got)
	}
	var taken *node.KeyAliasTakenError
	if got := roundTrip(&node.KeyAliasTakenError{Alias: "treasury", Key: "ecdsa:02"}); !errors.As(got, &taken) || taken.Alias != "treasury" {
		t.Errorf("a KeyAliasTakenError crossed as %#v", got)
	}
	var included *node.ProfileIncludedError
	if got := roundTrip(&node.ProfileIncludedError{Handle: "auditor", In: []node.Place{{Group: "alpha"}}}); !errors.As(got, &included) || len(included.In) != 1 {
		t.Errorf("a ProfileIncludedError crossed as %#v", got)
	}
	var notIncluded *node.JobNotIncludedError
	if got := roundTrip(&node.JobNotIncludedError{Handle: "auditor", Target: "group"}); !errors.As(got, &notIncluded) || notIncluded.Handle != "auditor" {
		t.Errorf("a JobNotIncludedError crossed as %#v", got)
	}
	var misplaced *node.MisplacedError
	if got := roundTrip(&node.MisplacedError{Agents: []node.Misplaced{{Handle: "auditor"}}}); !errors.As(got, &misplaced) || len(misplaced.Agents) != 1 {
		t.Errorf("a MisplacedError crossed as %#v", got)
	}
	var granted *node.PluginGrantedError
	if got := roundTrip(&node.PluginGrantedError{Plugin: "p", Grants: []node.PluginGrant{{Handle: "auditor"}}}); !errors.As(got, &granted) || granted.Plugin != "p" {
		t.Errorf("a PluginGrantedError crossed as %#v", got)
	}
	var chain *node.ChainNotFoundError
	if got := roundTrip(&node.ChainNotFoundError{Prefix: "ab"}); !errors.As(got, &chain) || chain.Prefix != "ab" {
		t.Errorf("a ChainNotFoundError crossed as %#v", got)
	}
}

// A revoke drops the Attach, and each redial's refusal is told: it stays
// unreachable, saying the host grants it nothing.
func TestARevokedAttachSaysWhyItIsUnreachable(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	n := hs.attached(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := n.Subscribe(ctx)
	attachState(t, events, node.AttachUp)
	hs.grant(t, "alpha")
	next(t, events, func(ev node.Event) *node.AttachEvent {
		if a := ev.Attach; a != nil && a.State == node.AttachUnreachable && errors.Is(a.Err, attach.ErrNotGranted) {
			return a
		}
		return nil
	})
	if st := n.Status(); !errors.Is(st.Err, attach.ErrNotGranted) || !errors.Is(st.Err, node.ErrUnreachable) {
		t.Fatalf("Status.Err = %v", st.Err)
	}
}
