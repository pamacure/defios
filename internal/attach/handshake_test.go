package attach_test

import (
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"defios.com/internal/attach"
	"defios.com/internal/group"
	"defios.com/internal/identity"
)

// pair is a host and an attacher on one Group's Roster, the host granting
// the attacher unless a test says otherwise.
type pair struct {
	host     attach.Host
	attacher attach.Attacher
}

func newPair(t *testing.T) *pair {
	t.Helper()
	hostID, attID := mint(t), mint(t)
	gid := group.GroupID([]identity.ID{hostID.NodeID, attID.NodeID})
	roster := map[identity.ID]ed25519.PublicKey{
		hostID.NodeID: hostID.AuthPublicKey,
		attID.NodeID:  attID.AuthPublicKey,
	}
	return &pair{
		host: attach.Host{
			Group: gid,
			Alias: "vps",
			Self:  hostID,
			Pinned: func(id identity.ID) (ed25519.PublicKey, bool) {
				k, ok := roster[id]
				return k, ok
			},
			Granted: func(id identity.ID) (bool, error) { return id == attID.NodeID, nil },
		},
		attacher: attach.Attacher{Group: gid, Self: attID, Host: hostID.NodeID, HostKey: hostID.AuthPublicKey},
	}
}

func mint(t *testing.T) *identity.Node {
	t.Helper()
	n, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

type outcome struct {
	who identity.ID
	err error
}

// shake runs both halves over a pipe: what Accept and Open returned.
func shake(p *pair) (host outcome, alias string, open error) {
	hc, ac := net.Pipe()
	done := make(chan outcome, 1)
	go func() {
		who, err := p.host.Accept(hc)
		hc.Close()
		done <- outcome{who, err}
	}()
	alias, open = p.attacher.Open(ac)
	ac.Close()
	return <-done, alias, open
}

func TestAGrantedRosterNodeAttachesAndLearnsTheHostsAlias(t *testing.T) {
	p := newPair(t)
	host, alias, err := shake(p)
	if err != nil || host.err != nil {
		t.Fatalf("open: %v; accept: %v", err, host.err)
	}
	if host.who != p.attacher.Self.NodeID || alias != "vps" {
		t.Fatalf("host saw %s, attacher learned %q", host.who, alias)
	}
}

func TestAConnectionNamingAnotherGroupIsDropped(t *testing.T) {
	p := newPair(t)
	p.attacher.Group = group.ID{1}
	host, _, err := shake(p)
	if !errors.Is(host.err, attach.ErrOtherGroup) || host.who != (identity.ID{}) {
		t.Fatalf("accept: %s, %v; want ErrOtherGroup naming no one", host.who, host.err)
	}
	if err == nil {
		t.Fatal("open succeeded on a dropped connection")
	}
}

func TestAVersionMismatchIsRefusedNamingTheSideToUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name     string
		host     int
		attacher int
		upgrade  string
	}{
		{"older attacher", attach.Version + 1, attach.Version, "upgrade the attaching Node"},
		{"older host", attach.Version, attach.Version + 1, "upgrade the host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPair(t)
			p.host.Version, p.attacher.Version = tc.host, tc.attacher
			host, _, err := shake(p)
			var v *attach.VersionError
			if !errors.As(err, &v) || v.Host != tc.host || v.Attacher != tc.attacher || !strings.Contains(err.Error(), tc.upgrade) {
				t.Fatalf("open: %v; want a VersionError saying %q", err, tc.upgrade)
			}
			var r *attach.Refusal
			if !errors.As(host.err, &v) || host.who != p.attacher.Self.NodeID || !errors.As(host.err, &r) || r.Verified {
				t.Fatalf("accept: %s, %v; want a VersionError naming the attacher, unverified", host.who, host.err)
			}
		})
	}
}

func TestAnAttacherIsAuthenticatedOnlyByTheKeyTheRosterPins(t *testing.T) {
	t.Run("off the Roster", func(t *testing.T) {
		p := newPair(t)
		p.attacher.Self = mint(t)
		host, _, err := shake(p)
		if !errors.Is(err, attach.ErrUnauthenticated) || !errors.Is(host.err, attach.ErrUnauthenticated) {
			t.Fatalf("open: %v; accept: %v", err, host.err)
		}
	})
	t.Run("claiming a Roster Node it cannot sign as", func(t *testing.T) {
		p := newPair(t)
		impostor := mint(t)
		impostor.NodeID = p.attacher.Self.NodeID
		p.attacher.Self = impostor
		host, _, err := shake(p)
		var r *attach.Refusal
		if !errors.Is(err, attach.ErrUnauthenticated) || host.who != impostor.NodeID || !errors.As(host.err, &r) || r.Verified {
			t.Fatalf("open: %v; accept: %s, %v", err, host.who, host.err)
		}
	})
	t.Run("the host itself", func(t *testing.T) {
		p := newPair(t)
		p.attacher.Self = p.host.Self
		p.host.Granted = func(identity.ID) (bool, error) { return true, nil }
		host, _, err := shake(p)
		if !errors.Is(err, attach.ErrUnauthenticated) || !errors.Is(host.err, attach.ErrUnauthenticated) {
			t.Fatalf("open: %v; accept: %v", err, host.err)
		}
	})
}

func TestTheAttacherRefusesAHostThatCannotSignAsTheNodeItDialled(t *testing.T) {
	p := newPair(t)
	p.attacher.HostKey = mint(t).AuthPublicKey
	_, _, err := shake(p)
	if !errors.Is(err, attach.ErrHostUnauthenticated) {
		t.Fatalf("open: %v; want ErrHostUnauthenticated", err)
	}
}

func TestAnUngrantedRosterNodeIsRefused(t *testing.T) {
	p := newPair(t)
	p.host.Granted = func(identity.ID) (bool, error) { return false, nil }
	host, _, err := shake(p)
	var r *attach.Refusal
	if !errors.Is(err, attach.ErrNotGranted) || !errors.Is(host.err, attach.ErrNotGranted) || host.who != p.attacher.Self.NodeID || !errors.As(host.err, &r) || !r.Verified {
		t.Fatalf("open: %v; accept: %s, %v; want a verified refusal", err, host.who, host.err)
	}
}

// The end of an Attach a handshake refused is the reason its log entry
// gives.
func TestEachRefusalHasItsLogReason(t *testing.T) {
	for err, want := range map[error]string{
		&attach.VersionError{Host: 2, Attacher: 1}: attach.ReasonVersion,
		attach.ErrNotGranted:                       attach.ReasonNotGranted,
		attach.ErrUnauthenticated:                  attach.ReasonUnauthenticated,
		attach.ErrRevoked:                          attach.ReasonRevoked,
		io.EOF:                                     attach.ReasonDetached,
		errors.New("reset"):                        attach.ReasonDropped,
	} {
		if got := attach.ReasonOf(err); got != want {
			t.Errorf("ReasonOf(%v) = %q; want %q", err, got, want)
		}
	}
}
