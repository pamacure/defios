package session_test

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"defios.com/internal/cosl"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/key"
	"defios.com/internal/session"
	coslv1 "defios.com/proto/cosl/v1"
)

// progressLog is a replica of a Roster of alice and bob, and apply writes
// a row to it as one of them.
type progressLog struct {
	t          *testing.T
	alice, bob *identity.Node
	roster     group.Roster
	store      *cosl.Store
	fsm        *cosl.FSM
	seq        uint64
}

func newProgressLog(t *testing.T) *progressLog {
	t.Helper()
	l := &progressLog{t: t}
	var err error
	if l.alice, err = identity.Generate(); err != nil {
		t.Fatal(err)
	}
	if l.bob, err = identity.Generate(); err != nil {
		t.Fatal(err)
	}
	l.roster = group.NewRoster(
		group.RosterNode{Public: l.alice.Public, DisplayName: "alice", TsnetHostname: "defios-alice"},
		group.RosterNode{Public: l.bob.Public, DisplayName: "bob", TsnetHostname: "defios-bob"},
	)
	if l.store, err = cosl.Open(t.TempDir() + "/cosl.sqlite"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.store.Close() })
	l.fsm = cosl.NewFSM(l.store, l.roster)
	return l
}

func (l *progressLog) apply(n *identity.Node, typ uint32, payload proto.Message) {
	l.t.Helper()
	signed, err := (cosl.Author{Node: n, GroupID: l.roster.GroupID()}).Sign(typ, nil, payload)
	if err != nil {
		l.t.Fatal(err)
	}
	l.seq++
	if res, err := l.fsm.Apply(l.seq, 1, signed.Bytes); err != nil || !res.Inserted {
		l.t.Fatalf("apply: %v %+v", err, res)
	}
}

func (l *progressLog) start(n *identity.Node, id session.ID) {
	l.t.Helper()
	ids := l.roster.NodeIDs()
	l.apply(n, cosl.TypeSessionStart, &coslv1.SessionStart{SessionId: id[:], Curve: "ecdsa", T: 2, N: 2, Participants: [][]byte{ids[0][:], ids[1][:]}})
}

func (l *progressLog) round(n *identity.Node, id session.ID) {
	l.t.Helper()
	l.apply(n, cosl.TypeTssSession, &coslv1.TssSession{SessionId: id[:], Data: []byte{1}})
}

// list is `session list` as a reader with the Roster sees it: the Session
// rows and the rounds of those still open.
func (l *progressLog) list() []session.Summary {
	l.t.Helper()
	rows, err := session.ReadRows(l.store, key.MsgTypes)
	if err != nil {
		l.t.Fatal(err)
	}
	out, err := session.List(rows, session.WithRoster(l.roster))
	if err != nil {
		l.t.Fatal(err)
	}
	return out
}

func names(refs []session.NodeRef) []string {
	out := []string{}
	for _, r := range refs {
		out = append(out, r.DisplayName)
	}
	return out
}

func TestAnOpenKeygenNamesWhoStartedItAndTheNodesRunningIt(t *testing.T) {
	l := newProgressLog(t)
	id := session.ID{1}
	l.start(l.alice, id)

	s := l.list()[0]
	if s.StartedBy != (session.NodeRef{NodeID: l.alice.NodeID.String(), DisplayName: "alice"}) {
		t.Fatalf("started_by = %+v", s.StartedBy)
	}
	if len(s.RunningOn) != 0 || s.AcceptedHere != nil {
		t.Fatalf("before any round: running_on %+v, accepted_here %v", s.RunningOn, s.AcceptedHere)
	}

	l.round(l.alice, id)
	if got := names(l.list()[0].RunningOn); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("after alice's round: running_on = %v", got)
	}
	l.round(l.bob, id)
	l.round(l.alice, id)
	s = l.list()[0]
	if got := names(s.RunningOn); len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("after bob's round: running_on = %v", got)
	}
	if s.RunningOn[1].NodeID != l.bob.NodeID.String() {
		t.Fatalf("bob's ref = %+v", s.RunningOn[1])
	}
}

func TestAnAbortedKeygenListsItsReasonAndRunsNowhere(t *testing.T) {
	l := newProgressLog(t)
	id := session.ID{1}
	l.start(l.bob, id)
	l.round(l.bob, id)
	l.apply(l.alice, cosl.TypeSessionAbort, &coslv1.SessionAbort{SessionId: id[:], Reason: "wrong threshold"})

	s := l.list()[0]
	if s.Status != session.Aborted || s.Reason != "wrong threshold" || len(s.RunningOn) != 0 || s.StartedBy.DisplayName != "bob" {
		t.Fatalf("aborted = %+v", s)
	}
}

func TestOnlyTheRoundsOfOpenSessionsAreRead(t *testing.T) {
	l := newProgressLog(t)
	done, open := session.ID{1}, session.ID{2}
	l.start(l.alice, done)
	l.round(l.alice, done)
	l.apply(l.alice, cosl.TypeSessionAbort, &coslv1.SessionAbort{SessionId: done[:], Reason: "x"})
	l.start(l.alice, open)
	l.round(l.bob, open)

	rows, err := session.ReadRows(l.store, key.MsgTypes)
	if err != nil {
		t.Fatal(err)
	}
	rounds := 0
	for i, r := range rows {
		if i > 0 && rows[i-1].Seq >= r.Seq {
			t.Fatalf("rows out of seq order at %d", i)
		}
		if r.MsgType == cosl.TypeTssSession {
			rounds++
		}
	}
	if rounds != 1 {
		t.Fatalf("read %d rounds; want only the open Session's one", rounds)
	}
}

func TestAReaderWithoutTheRosterStillNamesNodesByID(t *testing.T) {
	l := newProgressLog(t)
	id := session.ID{1}
	l.start(l.alice, id)
	l.round(l.bob, id)
	rows, err := session.ReadRows(l.store, key.MsgTypes)
	if err != nil {
		t.Fatal(err)
	}
	list, err := session.List(rows)
	if err != nil {
		t.Fatal(err)
	}
	if s := list[0]; s.StartedBy != (session.NodeRef{NodeID: l.alice.NodeID.String()}) || len(s.RunningOn) != 1 || s.RunningOn[0].NodeID != l.bob.NodeID.String() {
		t.Fatalf("summary = %+v", s)
	}
}
