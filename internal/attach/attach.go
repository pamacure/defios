// Package attach is the wire of an Attach (ADR 0050): how a front end on
// one Node drives a Node another machine hosts, over the control port of
// the Group's tailnet both serve.
//
// A connection opens with the 32-byte Group ID, as Raft's ports do (ADR
// 0047). Then the attacher says which protocol Version it speaks and who it
// claims to be, and each side signs a fresh challenge of the other's with
// its auth key, checked against the key the Group's Roster pins for it.
// The host lets on only a Node it holds an Attach grant for. After that the
// connection carries Frames: calls of node.Node, their results, and the
// events of its streams.
//
// The package knows nothing of node.Node: internal/node serves it and calls
// it over this wire.
package attach

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"defios.com/internal/group"
	"defios.com/internal/identity"
)

// Version is the Attach protocol this build speaks. There is no
// negotiation: a host and an attacher on different Versions refuse each
// other, naming which to upgrade.
const Version = 1

// HandshakeTimeout bounds a handshake, so a peer that stalls in it does
// not hold the connection.
const HandshakeTimeout = 10 * time.Second

// Errors of a handshake, and of an Attach once open. A host's Accept and an
// attacher's Open return the same ones for the same refusal.
var (
	// ErrOtherGroup: the connection named another Group, or none, in its
	// preamble. The host drops it without a word.
	ErrOtherGroup = errors.New("attach: the connection is for another Group")
	// ErrUnauthenticated: the attacher is not a Roster Node of the host's
	// Group other than the host, or did not sign as the Node it claimed.
	ErrUnauthenticated = errors.New("attach: not authenticated as a Roster Node of this Group")
	// ErrHostUnauthenticated: the host did not sign as the Node dialled.
	ErrHostUnauthenticated = errors.New("attach: the host did not prove it is the Node dialled")
	// ErrNotGranted: the host holds no Attach grant for the attacher in
	// this Group.
	ErrNotGranted = errors.New("attach: this Node holds no Attach grant from the host in this Group")
	// ErrRevoked: the host revoked the attacher's grant, ending the Attach.
	ErrRevoked = errors.New("attach: the host revoked this Node's Attach grant")
	// ErrHostStopped: the host stopped serving the Group, as a Lock or a
	// Switch does, ending the Attach.
	ErrHostStopped = errors.New("attach: the host stopped serving this Group")
	// ErrNotOverAttach: the call is one an Attach may not make (ADR 0050).
	ErrNotOverAttach = errors.New("attach: not allowed over an Attach")
)

// VersionError is a host and an attacher on different Versions.
type VersionError struct {
	Host, Attacher int
}

func (e *VersionError) Error() string {
	upgrade := "the host"
	if e.Attacher < e.Host {
		upgrade = "the attaching Node"
	}
	return fmt.Sprintf("attach: the host speaks Attach v%d and the attaching Node v%d: upgrade %s", e.Host, e.Attacher, upgrade)
}

// Why an Attach ended, as the host's attach log records it.
const (
	ReasonDetached        = "detached"
	ReasonRevoked         = "revoked"
	ReasonHostStopped     = "host stopped"
	ReasonDropped         = "dropped"
	ReasonVersion         = "version refused"
	ReasonNotGranted      = "not granted"
	ReasonUnauthenticated = "unauthenticated"
)

// ReasonOf is the log reason of an Attach that ended with err: a refusal's
// own, detached when the attacher closed the connection, else dropped.
func ReasonOf(err error) string {
	var v *VersionError
	switch {
	case errors.As(err, &v):
		return ReasonVersion
	case errors.Is(err, ErrNotGranted):
		return ReasonNotGranted
	case errors.Is(err, ErrUnauthenticated):
		return ReasonUnauthenticated
	case errors.Is(err, ErrRevoked):
		return ReasonRevoked
	case errors.Is(err, ErrHostStopped):
		return ReasonHostStopped
	case errors.Is(err, io.EOF):
		return ReasonDetached
	}
	return ReasonDropped
}

// Host is the hosting side of a handshake: a Node serving Group.
type Host struct {
	Group group.ID
	// Alias is the Group's alias on the host, which the attacher learns:
	// the one the calls it makes must name.
	Alias string
	Self  *identity.Node
	// Version is the protocol spoken; zero is Version.
	Version int
	// Pinned is the auth key the Group's Roster pins for a Node; false for
	// one off it.
	Pinned func(identity.ID) (ed25519.PublicKey, bool)
	// Granted reports whether the host holds an Attach grant for a Node.
	Granted func(identity.ID) (bool, error)
}

// Attacher is the attaching side: Self, a Node of Group's Roster, dialling
// Host, whose auth key that Roster pins as HostKey.
type Attacher struct {
	Group   group.ID
	Self    *identity.Node
	Host    identity.ID
	HostKey ed25519.PublicKey
	// Version is the protocol spoken; zero is Version.
	Version int
}

// hello is the attacher's first frame.
type hello struct {
	Version int    `json:"version"`
	NodeID  string `json:"node_id"`
	Nonce   []byte `json:"nonce"`
}

// challenge is the host's answer to a hello it takes: its own nonce, and
// its signature over both.
type challenge struct {
	Error  *WireError `json:"error,omitempty"`
	NodeID string     `json:"node_id,omitempty"`
	Nonce  []byte     `json:"nonce,omitempty"`
	Sig    []byte     `json:"sig,omitempty"`
}

// proof is the attacher's signature over both nonces.
type proof struct {
	Sig []byte `json:"sig"`
}

// welcome ends the handshake: the host's alias for the Group, or why not.
type welcome struct {
	Error *WireError `json:"error,omitempty"`
	Alias string     `json:"alias,omitempty"`
}

const nonceSize = 32

// signed is what one side signs: the Group, both Nodes and both nonces,
// under a role, so neither signature serves as the other's.
func signed(role string, gid group.ID, attacher, host identity.ID, an, hn []byte) []byte {
	var b bytes.Buffer
	b.WriteString("defios-attach-v1\x00")
	b.WriteString(role)
	b.WriteByte(0)
	b.Write(gid[:])
	b.Write(attacher[:])
	b.Write(host[:])
	b.Write(an)
	b.Write(hn)
	return b.Bytes()
}

// nonce is a fresh challenge.
func nonce() []byte {
	n := make([]byte, nonceSize)
	rand.Read(n)
	return n
}

// sign signs msg with n's auth key.
func sign(n *identity.Node, msg []byte) []byte {
	return ed25519.Sign(ed25519.NewKeyFromSeed(n.AuthSeed), msg)
}

// version is v, or this build's Version when v is zero.
func version(v int) int {
	if v == 0 {
		return Version
	}
	return v
}

// Accept runs the host's half of the handshake on conn. It returns the
// Node let on, or why not with the Node that claimed to be dialling when it
// said: zero for ErrOtherGroup, which drops conn before a word. A refusal
// is a *Refusal, saying whether that Node had proved itself. conn's
// deadline is cleared on success.
func (h Host) Accept(conn net.Conn) (identity.ID, error) {
	who, verified, err := h.accept(conn)
	if err != nil && who != (identity.ID{}) {
		err = &Refusal{Err: err, Verified: verified}
	}
	return who, err
}

// Refusal is a handshake that ended after the caller said who it is.
type Refusal struct {
	Err error
	// Verified: the caller had signed as the Node it claimed.
	Verified bool
}

func (e *Refusal) Error() string { return e.Err.Error() }
func (e *Refusal) Unwrap() error { return e.Err }

// accept is Accept, reporting whether who had signed.
func (h Host) accept(conn net.Conn) (who identity.ID, verified bool, err error) {
	conn.SetDeadline(time.Now().Add(HandshakeTimeout))
	var gid group.ID
	if _, err := io.ReadFull(conn, gid[:]); err != nil {
		return identity.ID{}, false, err
	}
	if gid != h.Group {
		return identity.ID{}, false, ErrOtherGroup
	}
	var hi hello
	if err := ReadFrame(conn, &hi); err != nil {
		return identity.ID{}, false, err
	}
	who, err = identity.ParseID(hi.NodeID)
	if err != nil {
		return identity.ID{}, false, h.refuse(conn, ErrUnauthenticated)
	}
	if v := version(h.Version); hi.Version != v {
		return who, false, h.refuse(conn, &VersionError{Host: v, Attacher: hi.Version})
	}
	if len(hi.Nonce) != nonceSize {
		return who, false, h.refuse(conn, ErrUnauthenticated)
	}
	hn := nonce()
	sig := sign(h.Self, signed("host", gid, who, h.Self.NodeID, hi.Nonce, hn))
	if err := WriteFrame(conn, challenge{NodeID: h.Self.NodeID.String(), Nonce: hn, Sig: sig}); err != nil {
		return who, false, err
	}
	var pr proof
	if err := ReadFrame(conn, &pr); err != nil {
		return who, false, err
	}
	key, ok := h.Pinned(who)
	if !ok || who == h.Self.NodeID || !ed25519.Verify(key, signed("attacher", gid, who, h.Self.NodeID, hi.Nonce, hn), pr.Sig) {
		return who, false, h.refuse(conn, ErrUnauthenticated)
	}
	granted, err := h.Granted(who)
	if err != nil {
		return who, true, err
	}
	if !granted {
		return who, true, h.refuse(conn, ErrNotGranted)
	}
	if err := WriteFrame(conn, welcome{Alias: h.Alias}); err != nil {
		return who, true, err
	}
	conn.SetDeadline(time.Time{})
	return who, true, nil
}

// refuse tells the attacher why, in whichever frame it is waiting for,
// and returns err. Both frames carry the error the same way.
func (h Host) refuse(conn net.Conn, err error) error {
	WriteFrame(conn, welcome{Error: EncodeError(err)})
	return err
}

// Open runs the attacher's half of the handshake on conn and returns the
// host's alias for the Group. conn's deadline is cleared on success.
func (a Attacher) Open(conn net.Conn) (string, error) {
	conn.SetDeadline(time.Now().Add(HandshakeTimeout))
	if _, err := conn.Write(a.Group[:]); err != nil {
		return "", err
	}
	an := nonce()
	if err := WriteFrame(conn, hello{Version: version(a.Version), NodeID: a.Self.NodeID.String(), Nonce: an}); err != nil {
		return "", err
	}
	var ch challenge
	if err := ReadFrame(conn, &ch); err != nil {
		return "", err
	}
	if ch.Error != nil {
		return "", ch.Error.Err()
	}
	if ch.NodeID != a.Host.String() || !ed25519.Verify(a.HostKey, signed("host", a.Group, a.Self.NodeID, a.Host, an, ch.Nonce), ch.Sig) {
		return "", ErrHostUnauthenticated
	}
	sig := sign(a.Self, signed("attacher", a.Group, a.Self.NodeID, a.Host, an, ch.Nonce))
	if err := WriteFrame(conn, proof{Sig: sig}); err != nil {
		return "", err
	}
	var w welcome
	if err := ReadFrame(conn, &w); err != nil {
		return "", err
	}
	if w.Error != nil {
		return "", w.Error.Err()
	}
	conn.SetDeadline(time.Time{})
	return w.Alias, nil
}

// MaxFrame bounds one frame, so a peer cannot make the other allocate
// without limit.
const MaxFrame = 64 << 20

// WriteFrame writes v as one frame: its JSON, after its length as 4
// big-endian bytes.
func WriteFrame(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > MaxFrame {
		return fmt.Errorf("attach: a frame of %d bytes is over the %d limit", len(raw), MaxFrame)
	}
	buf := make([]byte, 4+len(raw))
	binary.BigEndian.PutUint32(buf, uint32(len(raw)))
	copy(buf[4:], raw)
	_, err = w.Write(buf)
	return err
}

// ReadFrame reads one frame into v.
func ReadFrame(r io.Reader, v any) error {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(n[:])
	if size > MaxFrame {
		return fmt.Errorf("attach: a frame of %d bytes is over the %d limit", size, MaxFrame)
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(r, raw); err != nil {
		return noEOF(err)
	}
	return json.Unmarshal(raw, v)
}

// noEOF is a read cut off inside a frame: not a clean close.
func noEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
