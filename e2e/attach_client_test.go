//go:build e2e

package e2e

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"defios.com/internal/config"
	"defios.com/internal/group"
	dnode "defios.com/internal/node"
	"defios.com/internal/serve"
	"defios.com/internal/signreq"
)

// TestAttachedNode (ADR 0050, #216): bob, hosted in this process the way
// the desktop hosts its Node, Attaches to alice and drives her through
// node.Node: talk, a Sign Request accept, an Agent Profile and Trigger
// config all act as alice. Her serve going away and coming back drops and
// reconnects the Attach; bob's Lock and Unlock suspend and resume it.
func TestAttachedNode(t *testing.T) {
	hs := startHeadscale(t)
	alice, bob, _ := formValidPair(t, hs)
	_, pub := mintCurve(t, alice, bob, "ecdsa")
	key := "ecdsa:" + pub
	aliceID := alice.inspect(t).NodeID
	if r := alice.run(context.Background(), "attach", "grant", "bob"); r.code != 0 {
		t.Fatalf("attach grant bob: exit %d: %s", r.code, r.stderr)
	}
	const g = group.ImplicitAlias

	// bob's Node moves from its CLI serve into this process.
	bob.stopServe(t)
	h, err := dnode.Open(paths(bob), dnode.Options{
		Getenv:      func(k string) string { return bob.env[k] },
		Logf:        func(f string, a ...any) { t.Logf("bob: "+f, a...) },
		AttachRetry: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Lock() })
	if err := h.Unlock(passphrase, g); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	var a *dnode.Attached
	eventually(t, 90*time.Second, func() (err error) {
		a, err = h.Attach(ctx, aliceID)
		return err
	})
	t.Cleanup(func() { a.Detach() })
	var n dnode.Node = a
	events := n.Subscribe(ctx)
	waitAttach(t, events, dnode.AttachUp)

	// Talk: sent through the Attach, written as alice, seen on its
	// Subscribe; a Job run by hand shows on Follow.
	follow, err := n.Follow(ctx, g, dnode.GroupTalk)
	if err != nil {
		t.Fatal(err)
	}
	defer follow.Close()
	sent, err := n.Send(ctx, g, dnode.GroupTalk, dnode.Outgoing{Text: "from bob's desk, as alice"})
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, func(ev dnode.Event) bool {
		return ev.Message != nil && ev.Message.Message.MsgID == sent.MsgID && ev.Message.Message.NodeID == aliceID
	})

	// Trigger config, written into alice's config.toml.
	if err := n.AddJob(ctx, g, "hello", config.Job{Exec: []string{"true"}}); err != nil {
		t.Fatal(err)
	}
	jobs, err := n.Jobs(ctx, g)
	if err != nil || !slices.ContainsFunc(jobs, func(j dnode.Job) bool { return j.Name == "hello" }) {
		t.Fatalf("Jobs = %+v, %v", jobs, err)
	}
	if raw, err := os.ReadFile(paths(alice).GroupConfigFile(g)); err != nil || !strings.Contains(string(raw), "[jobs.hello]") {
		t.Fatalf("alice's config.toml = %s, %v", raw, err)
	}
	if res, err := n.RunJob(ctx, g, "hello", nil); err != nil || res.Error != "" {
		t.Fatalf("RunJob = %+v, %v", res, err)
	}
	for {
		ev, err := follow.Next()
		if err != nil {
			t.Fatalf("Follow: %v", err)
		}
		if ev.Type == serve.EventJobRun {
			break
		}
	}

	// An Agent Profile, added and edited on alice.
	provider, model, turns := "claude", "claude-sonnet-5-5", 3
	if _, err := n.AddAgentProfile(ctx, "auditor", dnode.ProfileEdit{Provider: &provider, Model: &model}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.EditAgentProfile(ctx, "auditor", dnode.ProfileEdit{MaxTurns: &turns}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.EditAgentProfile(ctx, "auditor", dnode.ProfileEdit{MaxTurns: new(int)}); !errors.As(err, new(*dnode.InvalidError)) {
		t.Fatalf("an invalid edit = %v; want InvalidError", err)
	}
	if r := alice.run(ctx, "agent", "show", "auditor"); r.code != 0 || !strings.Contains(r.stdout, "claude-sonnet-5-5") {
		t.Fatalf("alice's agent show: exit %d: %s%s", r.code, r.stdout, r.stderr)
	}

	// A Sign Request bob proposes, accepted as alice: her share's stance.
	ethType, chainID := "ethereum", uint64(1)
	eth := dnode.NetworkEdit{Type: &ethType, ChainID: &chainID}
	if _, err := n.AddNetwork(ctx, g, dnode.GroupTalk, "eth", eth); err != nil {
		t.Fatal(err)
	}
	if _, err := h.AddNetwork(ctx, g, dnode.GroupTalk, "eth", eth); err != nil {
		t.Fatal(err)
	}
	var proposed dnode.Sent
	eventually(t, 30*time.Second, func() (err error) {
		proposed, err = h.ProposeSignRequest(ctx, g, key, dnode.SignSpec{Reason: "attached", Transactions: payEth}, "")
		return err
	})
	eventually(t, 30*time.Second, func() error {
		_, err := n.AcceptSignRequest(ctx, g, proposed.MsgID, "")
		return err
	})
	eventually(t, 60*time.Second, func() error {
		d, err := h.InspectSignRequest(ctx, g, proposed.MsgID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(d.Accepts, func(s signreq.Actor) bool { return s.Node == aliceID }) {
			return errors.New("no accept of alice's yet")
		}
		return nil
	})

	// alice's serve goes and comes back: the Attach drops and reconnects.
	alice.stopServe(t)
	if ev := waitAttach(t, events, dnode.AttachUnreachable); !errors.Is(ev.Err, dnode.ErrUnreachable) {
		t.Fatalf("unreachable with %v", ev.Err)
	}
	if _, err := n.Jobs(ctx, g); !errors.Is(err, dnode.ErrUnreachable) {
		t.Fatalf("Jobs while alice is down = %v", err)
	}
	alice.startServe(t)
	waitAttach(t, events, dnode.AttachUp)

	// bob's Lock suspends it; his Unlock resumes it.
	if err := h.Lock(); err != nil {
		t.Fatal(err)
	}
	waitAttach(t, events, dnode.AttachSuspended)
	if err := h.Unlock(passphrase, g); err != nil {
		t.Fatal(err)
	}
	waitAttach(t, events, dnode.AttachUp)
	if _, err := n.Jobs(ctx, g); err != nil {
		t.Fatalf("Jobs after resuming = %v", err)
	}
}

// payEth is one Ethereum mainnet transfer.
var payEth = []signreq.TxSpec{{Network: "eth", Ethereum: []byte(`{"to":"AAAAAAAAAAAAAAAAAAAAAAAAAAA=","value":"1000","gasLimit":"21000","maxFeePerGas":"30"}`)}}

// eventually calls f until it succeeds or within passes.
func eventually(t *testing.T, within time.Duration, f func() error) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		err := f()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// waitEvent reads events until ok picks one.
func waitEvent(t *testing.T, events <-chan dnode.Event, ok func(dnode.Event) bool) dnode.Event {
	t.Helper()
	timeout := time.After(90 * time.Second)
	for {
		select {
		case ev, open := <-events:
			if !open {
				t.Fatal("subscription closed")
			}
			if ok(ev) {
				return ev
			}
		case <-timeout:
			t.Fatal("no matching event")
		}
	}
}

// waitAttach waits for the Attach to reach state.
func waitAttach(t *testing.T, events <-chan dnode.Event, state dnode.AttachState) dnode.AttachEvent {
	t.Helper()
	return *waitEvent(t, events, func(ev dnode.Event) bool { return ev.Attach != nil && ev.Attach.State == state }).Attach
}
