package node_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"testing"
	"time"

	"defios.com/internal/attach"
	"defios.com/internal/attachgrant"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/node"
	"defios.com/internal/nodedir"
	"defios.com/internal/serve"
	"defios.com/internal/vault"
)

// hosting is alice serving Group "alpha", formed with bob, with "beta"
// beside it unserved; bob may Attach to alice when granted.
type hosting struct {
	m          *mesh
	alice, bob *member
	gid        group.ID
	aliceHost  string // alice's tsnet hostname
}

func formedForAttach(t *testing.T) *hosting {
	t.Helper()
	m := newMesh()
	alice := joinOpts(t, m, "alice", node.Options{})
	bob := join(t, m, "bob")
	ctx := context.Background()
	f, err := alice.h.Propose(ctx, "alpha", []string{alice.id, bob.id})
	if err != nil {
		t.Fatal(err)
	}
	next(t, bob.events, proposalEvent)
	if _, err := bob.h.Accept(ctx, "alpha", f.GroupID); err != nil {
		t.Fatal(err)
	}
	for _, mb := range []*member{alice, bob} {
		until(t, mb.events, func(s node.Status) bool { return s.Leader != "" && s.MajorityReachable })
	}
	gid, err := group.ParseID(f.GroupID)
	if err != nil {
		t.Fatal(err)
	}
	d, err := alice.h.InspectGroup(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	hs := &hosting{m: m, alice: alice, bob: bob, gid: gid}
	for _, n := range d.Roster {
		if n.NodeID == alice.id {
			hs.aliceHost = n.Hostname
		}
	}
	return hs
}

// grant writes alice's Attach grants in alias, as `attach grant` would.
func (hs *hosting) grant(t *testing.T, alias string, nodeIDs ...string) {
	t.Helper()
	raw, err := json.Marshal(attachgrant.File{Nodes: append([]string{}, nodeIDs...)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hs.alice.p.AttachGrantsFile(alias), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// unlocked is the Node in p with its keys, as its own serve holds them.
func unlocked(t *testing.T, p nodedir.Paths) *identity.Node {
	t.Helper()
	pub, err := identity.ReadFile(p.IdentityFile())
	if err != nil {
		t.Fatal(err)
	}
	shared, err := vault.Open(p.VaultSharedFile(), passphrase)
	if err != nil {
		t.Fatal(err)
	}
	n, err := identity.Unlock(pub, shared.AuthSeed, shared.EncryptionPrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// dial reaches alice's Attach port over the mesh.
func (hs *hosting) dial(t *testing.T) net.Conn {
	t.Helper()
	tn := hs.m.tailnet(serve.TsnetOptions{Hostname: "attacher"})
	conn, err := tn.Dial(context.Background(), "tcp", fmt.Sprintf("%s:%d", hs.aliceHost, serve.AttachPort))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// attacher is bob dialling alice in Group "alpha".
func (hs *hosting) attacher(t *testing.T) attach.Attacher {
	t.Helper()
	aliceID, err := identity.ParseID(hs.alice.id)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := identity.ReadFile(hs.alice.p.IdentityFile())
	if err != nil {
		t.Fatal(err)
	}
	return attach.Attacher{Group: hs.gid, Self: unlocked(t, hs.bob.p), Host: aliceID, HostKey: pub.AuthPublicKey}
}

// attach opens bob's Attach to alice.
func (hs *hosting) attach(t *testing.T) *attach.Client {
	t.Helper()
	conn := hs.dial(t)
	alias, err := hs.attacher(t).Open(conn)
	if err != nil {
		t.Fatal(err)
	}
	if alias != "alpha" {
		t.Fatalf("the host's alias is %q; want alpha", alias)
	}
	c := attach.NewClient(conn, node.DecodeAttachError)
	t.Cleanup(func() { c.Close() })
	return c
}

// logged waits for alice's attach log in "alpha" to hold n entries.
func (hs *hosting) logged(t *testing.T, n int) []attach.Entry {
	t.Helper()
	var got []attach.Entry
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var err error
		if got, err = attach.ReadLog(hs.alice.p.AttachLogFile("alpha")); err == nil && len(got) >= n {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("attach log = %+v; want %d entries", got, n)
	return nil
}

func TestAGrantedRosterNodeDrivesTheHostAsThatNode(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	c := hs.attach(t)
	ctx := context.Background()

	var id string
	if err := c.Call(ctx, "NodeID", nil, &id); err != nil || id != hs.alice.id {
		t.Fatalf("NodeID = %q, %v; want alice's", id, err)
	}
	var sent node.Sent
	if err := c.Call(ctx, "Send", []any{"alpha", node.GroupTalk, node.Outgoing{Text: "from bob's desk"}}, &sent); err != nil {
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
	// A grant in alpha grants nothing in beta, which this Attach never sees.
	var groups []node.GroupSummary
	if err := c.Call(ctx, "Groups", nil, &groups); err != nil || len(groups) != 1 || groups[0].Alias != "alpha" {
		t.Fatalf("Groups = %+v, %v; want alpha alone", groups, err)
	}
	for _, alias := range []string{"beta", ""} {
		if err := c.Call(ctx, "Jobs", []any{alias}); !errors.Is(err, node.ErrUnknownGroup) {
			t.Errorf("Jobs(%q) = %v; want ErrUnknownGroup", alias, err)
		}
	}
	var keys []node.Key
	if err := c.Call(ctx, "Keys", []any{"alpha", ""}, &keys); err != nil {
		t.Fatalf("Keys with no passphrase = %v", err)
	}
	if err := c.Call(ctx, "SetSecret", []any{"alpha", "API_KEY", "s3cret", ""}); err != nil {
		t.Fatalf("SetSecret = %v", err)
	}
	if v, _, err := hs.alice.h.RevealSecret(ctx, "alpha", "API_KEY", func() (string, bool, error) { return passphrase, true, nil }); err != nil || v != "s3cret" {
		t.Fatalf("alice holds %q, %v", v, err)
	}
}

func TestWhatAnAttachMayNotDoIsRefused(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	c := hs.attach(t)
	for _, call := range []struct {
		method string
		args   []any
	}{
		{"RevealSecret", []any{"alpha", "API_KEY", ""}},
		{"ChangePassphrase", []any{"old", "new"}},
		{"CheckPassphrase", []any{"guess"}},
		{"CheckPassphraseChange", nil},
		{"Backup", []any{"/tmp/b", ""}},
		{"Keys", []any{"alpha", "guess"}},
		{"InspectKey", []any{"alpha", "k", "guess"}},
		{"Secrets", []any{"alpha", "guess"}},
		{"Secret", []any{"alpha", "API_KEY", "guess"}},
		{"SetSecret", []any{"alpha", "API_KEY", "v", "guess"}},
		{"RemoveSecret", []any{"alpha", "API_KEY", "guess"}},
		{"Check", []any{"alpha"}},
		{"Unlock", []any{"guess", "alpha"}},
		{"Lock", nil},
		{"Switch", []any{"beta"}},
		{"NewGroup", []any{node.GroupSpec{Alias: "gamma"}}},
		{"Discover", []any{"alpha"}},
		{"Propose", []any{"alpha", []string{hs.alice.id}}},
		{"Accept", []any{"alpha", hs.gid.String()}},
		{"Decline", []any{"alpha", hs.gid.String(), "no"}},
		{"StagePluginInstall", []any{"/home/alice/plugin"}},
		{"StagePluginInstall", []any{"file:///home/alice/plugin"}},
		{"NoSuchMethod", nil},
	} {
		if err := c.Call(context.Background(), call.method, call.args); !errors.Is(err, node.ErrNotOverAttach) {
			t.Errorf("%s%v = %v; want ErrNotOverAttach", call.method, call.args, err)
		}
	}
	if st := hs.alice.h.Status(); !st.Serving || st.Group != "alpha" {
		t.Fatalf("alice's status after the refusals = %+v", st)
	}
}

func TestAnUngrantedNodeIsRefusedAndLogged(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "beta", hs.bob.id) // a grant elsewhere grants nothing here
	if _, err := hs.attacher(t).Open(hs.dial(t)); !errors.Is(err, attach.ErrNotGranted) {
		t.Fatalf("open = %v; want ErrNotGranted", err)
	}
	if e := hs.logged(t, 1)[0]; e.NodeID != hs.bob.id || e.Reason != attach.ReasonNotGranted || e.Unverified {
		t.Fatalf("logged %+v", e)
	}
}

func TestAWrongGroupOrVersionIsRefused(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	a := hs.attacher(t)
	a.Group = group.ID{7}
	if _, err := a.Open(hs.dial(t)); err == nil {
		t.Fatal("open naming another Group succeeded")
	}
	a = hs.attacher(t)
	a.Version = attach.Version + 1
	var v *attach.VersionError
	if _, err := a.Open(hs.dial(t)); !errors.As(err, &v) {
		t.Fatalf("open = %v; want a VersionError", err)
	}
	if e := hs.logged(t, 1); len(e) != 1 || e[0].NodeID != hs.bob.id || e[0].Reason != attach.ReasonVersion || !e[0].Unverified {
		t.Fatalf("logged %+v; want the version refusal alone, by a Node ID only claimed", e)
	}
}

// The grant, the Attach and the revoke all fall within one of alice's
// rereads of her grants (a second), so the revoke must end the Attach
// whatever the grants were when she last looked.
func TestRevokingAGrantEndsTheAttach(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	c := hs.attach(t)
	events, err := c.Stream(context.Background(), "Subscribe", nil)
	if err != nil {
		t.Fatal(err)
	}
	var ev node.Event
	if raw, err := events.Next(); err != nil || json.Unmarshal(raw, &ev) != nil || ev.Status == nil || ev.Status.Group != "alpha" {
		t.Fatalf("first event %s, %v; want alice's status", raw, err)
	}

	hs.grant(t, "alpha")
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the Attach outlived its grant")
	}
	if !errors.Is(c.Err(), attach.ErrRevoked) {
		t.Fatalf("ended with %v; want ErrRevoked", c.Err())
	}
	if e := hs.logged(t, 1)[0]; e.NodeID != hs.bob.id || e.Reason != attach.ReasonRevoked || !e.End.After(e.Start) {
		t.Fatalf("logged %+v", e)
	}
}

func TestDetachingIsLoggedAndAStreamFollowsTalk(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	c := hs.attach(t)
	ctx := context.Background()
	chains, err := c.Stream(ctx, "Follow", []any{"alpha", node.GroupTalk})
	if err != nil {
		t.Fatal(err)
	}
	chains.Close()
	c.Close()
	if e := hs.logged(t, 1)[0]; e.NodeID != hs.bob.id || e.Reason != attach.ReasonDetached {
		t.Fatalf("logged %+v", e)
	}
}

// Every method of node.Node is either served over an Attach or refused by
// name, so a method added later is a choice, not an accident.
func TestEveryNodeMethodHasAnAttachPolicy(t *testing.T) {
	if missing := node.AttachUnclassified(); len(missing) > 0 {
		t.Fatalf("no Attach policy for %v", missing)
	}
}

// A host that stops serving tells its Attaches why, and logs them so.
func TestAHostThatStopsServingEndsItsAttachesSayingSo(t *testing.T) {
	hs := formedForAttach(t)
	hs.grant(t, "alpha", hs.bob.id)
	c := hs.attach(t)
	var id string // once a call is answered, the Attach is being served
	if err := c.Call(context.Background(), "NodeID", nil, &id); err != nil {
		t.Fatal(err)
	}
	if err := hs.alice.h.Lock(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the Attach outlived its host's serve")
	}
	if !errors.Is(c.Err(), attach.ErrHostStopped) {
		t.Fatalf("ended with %v; want ErrHostStopped", c.Err())
	}
	if e := hs.logged(t, 1)[0]; e.Reason != attach.ReasonHostStopped {
		t.Fatalf("logged %+v", e)
	}
}
