//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"defios.com/internal/attach"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	dnode "defios.com/internal/node"
	"defios.com/internal/nodedir"
	"defios.com/internal/serve"
	"defios.com/internal/vault"
)

// TestAttach (ADR 0050, #215): bob Attaches to alice over their Group's
// tailnet. Ungranted he is refused; granted, a call acts as alice; what an
// Attach may not do is refused; a wrong Group or version is turned away;
// a revoke ends his Attach; alice's attach log holds every case.
func TestAttach(t *testing.T) {
	hs := startHeadscale(t)
	alice, bob, gidHex := formValidPair(t, hs)
	gid, err := group.ParseID(gidHex)
	if err != nil {
		t.Fatal(err)
	}
	alicePub, err := identity.ReadFile(paths(alice).IdentityFile())
	if err != nil {
		t.Fatal(err)
	}
	self := unlockedNode(t, bob)
	attacher := func() attach.Attacher {
		return attach.Attacher{Group: gid, Self: self, Host: alicePub.NodeID, HostKey: alicePub.AuthPublicKey}
	}

	// The attaching side dials from its own machine on the tailnet; the
	// handshake, not the machine, says it is bob.
	tn := serve.NewTsnet(serve.TsnetOptions{
		Dir:        filepath.Join(t.TempDir(), "tsnet"),
		Hostname:   "defios-attacher",
		ControlURL: hs.url,
		AuthKey:    hs.preauthKey(t, "attacher"),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := tn.Up(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tn.Close() })
	dial := func() net.Conn {
		t.Helper()
		var conn net.Conn
		deadline := time.Now().Add(60 * time.Second)
		for {
			if conn, err = tn.Dial(ctx, "tcp", fmt.Sprintf("defios-alice:%d", serve.AttachPort)); err == nil {
				t.Cleanup(func() { conn.Close() })
				return conn
			}
			if time.Now().After(deadline) {
				t.Fatalf("dialling alice's Attach port: %v", err)
			}
			time.Sleep(time.Second)
		}
	}

	// Not granted.
	if _, err := attacher().Open(dial()); !errors.Is(err, attach.ErrNotGranted) {
		t.Fatalf("ungranted open = %v; want ErrNotGranted", err)
	}

	if r := alice.run(context.Background(), "attach", "grant", "bob"); r.code != 0 {
		t.Fatalf("attach grant bob: exit %d: %s", r.code, r.stderr)
	}

	// Granted: a call acts as alice, and bob detaches.
	conn := dial()
	alias, err := attacher().Open(conn)
	if err != nil {
		t.Fatal(err)
	}
	if alias != group.ImplicitAlias {
		t.Fatalf("alice's alias = %q", alias)
	}
	c := attach.NewClient(conn, dnode.DecodeAttachError)
	var sent dnode.Sent
	if err := c.Call(ctx, "Send", []any{alias, dnode.GroupTalk, dnode.Outgoing{Text: "sent through an Attach"}}, &sent); err != nil {
		t.Fatal(err)
	}
	rows, _ := bob.conversationLog(t, func(rows []messageLine) bool {
		return slices.ContainsFunc(rows, func(r messageLine) bool { return r.Text == "sent through an Attach" })
	})
	for _, r := range rows {
		if r.Text == "sent through an Attach" && r.Sender != alicePub.NodeID.String() {
			t.Fatalf("the message was written by %s; want alice", r.Sender)
		}
	}

	// Every refused method.
	for _, call := range []struct {
		method string
		args   []any
	}{
		{"RevealSecret", []any{alias, "API_KEY", ""}},
		{"ChangePassphrase", []any{"old", "new"}},
		{"CheckPassphrase", []any{"guess"}},
		{"Backup", []any{"/tmp/b", ""}},
		{"Keys", []any{alias, "guess"}},
		{"InspectKey", []any{alias, "k", "guess"}},
		{"Secrets", []any{alias, "guess"}},
		{"Secret", []any{alias, "API_KEY", "guess"}},
		{"SetSecret", []any{alias, "API_KEY", "v", "guess"}},
		{"RemoveSecret", []any{alias, "API_KEY", "guess"}},
		{"Unlock", []any{"guess", alias}},
		{"Lock", nil},
		{"Switch", []any{alias}},
		{"NewGroup", []any{dnode.GroupSpec{Alias: "gamma"}}},
		{"Propose", []any{alias, []string{alicePub.NodeID.String()}}},
		{"Accept", []any{alias, gidHex}},
		{"Decline", []any{alias, gidHex, "no"}},
		{"CheckPassphraseChange", nil},
		{"Check", []any{alias}},
		{"Discover", []any{alias}},
		{"StagePluginInstall", []any{"/home/alice/plugin"}},
		{"StagePluginInstall", []any{"file:///home/alice/plugin"}},
	} {
		if err := c.Call(ctx, call.method, call.args); !errors.Is(err, dnode.ErrNotOverAttach) {
			t.Errorf("%s = %v; want ErrNotOverAttach", call.method, err)
		}
	}
	c.Close()

	// Another Group's preamble is dropped; another version is refused.
	wrong := attacher()
	wrong.Group = group.ID{7}
	if _, err := wrong.Open(dial()); err == nil {
		t.Fatal("an Attach naming another Group opened")
	}
	newer := attacher()
	newer.Version = attach.Version + 1
	var v *attach.VersionError
	if _, err := newer.Open(dial()); !errors.As(err, &v) {
		t.Fatalf("a newer attacher = %v; want a VersionError", err)
	}

	// A revoke ends a live Attach.
	conn = dial()
	if _, err := attacher().Open(conn); err != nil {
		t.Fatal(err)
	}
	c = attach.NewClient(conn, dnode.DecodeAttachError)
	events, err := c.Stream(ctx, "Subscribe", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := events.Next(); err != nil {
		t.Fatal(err)
	}
	if r := alice.run(context.Background(), "attach", "revoke", "bob"); r.code != 0 {
		t.Fatalf("attach revoke bob: exit %d: %s", r.code, r.stderr)
	}
	select {
	case <-c.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("the Attach outlived its grant")
	}
	if !errors.Is(c.Err(), attach.ErrRevoked) {
		t.Fatalf("the Attach ended with %v; want ErrRevoked", c.Err())
	}

	// alice's log holds each case, in order.
	want := []string{attach.ReasonNotGranted, attach.ReasonDetached, attach.ReasonVersion, attach.ReasonRevoked}
	var got []string
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		r := alice.run(context.Background(), "attach", "log", "--json")
		var entries []attach.Entry
		if r.code == 0 && unmarshalLines(r.stdout, &entries) == nil {
			got = got[:0]
			for _, e := range entries {
				if e.NodeID != self.NodeID.String() {
					t.Fatalf("logged an Attach by %s", e.NodeID)
				}
				got = append(got, e.Reason)
			}
			if slices.Equal(got, want) {
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("attach log reasons = %v; want %v", got, want)
}

func paths(n *node) nodedir.Paths { return nodedir.Resolve(nodedir.Lookup{Dir: n.dir}) }

// unlockedNode is n's keys, as its own serve holds them.
func unlockedNode(t *testing.T, n *node) *identity.Node {
	t.Helper()
	p := paths(n)
	pub, err := identity.ReadFile(p.IdentityFile())
	if err != nil {
		t.Fatal(err)
	}
	shared, err := vault.Open(p.VaultSharedFile(), passphrase)
	if err != nil {
		t.Fatal(err)
	}
	self, err := identity.Unlock(pub, shared.AuthSeed, shared.EncryptionPrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	return self
}
