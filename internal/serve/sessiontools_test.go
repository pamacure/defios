package serve_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"defios.com/internal/cosl"
	"defios.com/internal/group"
	"defios.com/internal/serve"
	"defios.com/internal/session"
	"defios.com/internal/vault"
	coslv1 "defios.com/proto/cosl/v1"
)

// keygenAgents is agentPair with Sessions that never finish, and alice's
// @builder granted tools, with turns to spare.
func keygenAgents(t *testing.T, tools string) (a, b *node, gid group.ID, provider *fakeProvider) {
	t.Helper()
	a, b, gid, provider = agentPairTuned(t, func(o *serve.Options) { o.NewEngine = func() session.Engine { return idleEngine{} } }, "builder")
	writeConfig(t, a.paths.AgentProfileFile("builder"), "provider = \"claude\"\nmax_turns = 40\ntools = "+tools+"\n\n[body]\nmodel = \"claude-test\"\nstream = true\nmax_tokens = 1024\n")
	return a, b, gid, provider
}

// toolSummary is the Session a session Tool's result gives.
func toolSummary(t *testing.T, turn string) session.Summary {
	t.Helper()
	var sum session.Summary
	if err := json.Unmarshal([]byte(toolText(t, turn)), &sum); err != nil {
		t.Fatalf("not a Session: %s: %v", turn, err)
	}
	return sum
}

// isToolError reports whether turn's Tool result is an error saying each
// of says.
func isToolError(t *testing.T, turn string, says ...string) {
	t.Helper()
	if !strings.Contains(turn, `"is_error":true`) {
		t.Errorf("not a Tool error: %s", turn)
		return
	}
	text := toolText(t, turn)
	for _, s := range says {
		if !strings.Contains(text, s) {
			t.Errorf("Tool error %q does not say %q", text, s)
		}
	}
}

// session_start starts a keygen Session whose curve follows from its
// Network type, proposing the alias, and is this Node's accept (ADR 0049).
// A threshold, alias or Network type that will not do, and a second
// Session while one is open, come back as Tool errors the model can
// correct, and start nothing.
func TestAnAgentStartsAKeygen(t *testing.T) {
	a, b, _, provider := keygenAgents(t, `["talk_write", "session_start"]`)
	got := runCalls(t, a, provider, [][2]string{
		{"session_start", `{"network_type":"ethereum","t":1,"alias":"Vault"}`},
		{"session_start", `{"network_type":"ethereum","t":3,"alias":"Vault"}`},
		{"session_start", `{"network_type":"dogecoin","t":2,"alias":"Vault"}`},
		{"session_start", `{"network_type":"ethereum","t":2}`},
		{"session_start", `{"network_type":"ethereum","t":2,"alias":" Vault"}`},
		{"session_start", `{"network_type":"ethereum","t":2,"alias":"Vault","curve":"eddsa"}`},
		{"session_start", `{"network_type":"ethereum","t":2,"alias":"Vault"}`},
		{"session_start", `{"network_type":"solana","t":2,"alias":"Hot"}`},
	})
	isToolError(t, got[0], "2t > n", "n is 2")
	isToolError(t, got[1], "t ≤ n", "n is 2")
	isToolError(t, got[2], "bitcoin", "ethereum", "solana")
	isToolError(t, got[3], "alias")
	isToolError(t, got[4], "alias")
	isToolError(t, got[5])
	sum := toolSummary(t, got[6])
	if sum.Status != session.Open || sum.StartSeq == 0 || sum.Curve != "ecdsa" || sum.T != 2 || sum.N != 2 || sum.ProposedAlias == "" ||
		sum.ProposedNetworkType != "ethereum" || sum.AcceptedHere == nil || !*sum.AcceptedHere || sum.StartedBy.NodeID != a.id.NodeID.String() {
		t.Errorf("session_start answered %s", got[6])
	}
	isToolError(t, got[7], "open", sum.SessionID)
	id, err := session.ParseID(sum.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	waitSessionStart(t, b, id)
	if starts := sessionStarts(t, b); len(starts) != 1 {
		t.Errorf("%d session.start rows, want only the one", len(starts))
	}
}

// minter completes a keygen as soon as it starts, minting generator.
type minter struct{ done chan session.Result }

func (m *minter) Start(session.Params) error {
	m.done <- session.Result{PublicKey: generator, SaveData: []byte("share")}
	return nil
}
func (m *minter) Receive([32]byte, bool, []byte) error { return nil }
func (m *minter) Out() <-chan session.Outgoing         { return nil }
func (m *minter) Done() <-chan session.Result          { return m.done }
func (m *minter) WaitingFor() [][32]byte               { return nil }
func (m *minter) Abort()                               {}

var sessionIDIn = regexp.MustCompile(`session_id\\?":\\?"([0-9a-f]{64})`)

// An agent on another Node, summoned by a Hook on session.start, accepts
// the keygen with session_accept, taking the proposed alias, and the Key
// mints on both Nodes (ADR 0049).
func TestAnAgentSummonedByAKeygenAcceptsIt(t *testing.T) {
	a, b, _, provider := agentPairTuned(t, func(o *serve.Options) {
		o.Getenv = os.Getenv
		o.Vault = vault.NewStore(filepath.Join(t.TempDir(), "shares"), "pw", nil) // each Node's own
		o.NewEngine = func() session.Engine { return &minter{done: make(chan session.Result, 1)} }
	}, "builder")
	agentNode(t, b, provider.URL, "keeper")
	writeConfig(t, b.paths.AgentProfileFile("keeper"), "provider = \"claude\"\nmax_turns = 40\ntools = [\"talk_write\", \"session_accept\"]\n\n[body]\nmodel = \"claude-test\"\nstream = true\nmax_tokens = 1024\n")
	hookConfig(t, b, a, `
[jobs.weigh]
agent = "keeper"
prompt = "Weigh the new Key."

[hooks.keygen]
events = ["session.start"]
from = "others"
jobs = ["weigh"]
`)
	var accepted atomic.Value
	accepted.Store("")
	provider.set(func(n int, w http.ResponseWriter, _ *http.Request) {
		streamParts(w)
		call := provider.seen()[n-1]
		if strings.Contains(call.Turns, "Weigh the new Key.") && !strings.Contains(call.Turns, "tool_result") {
			m := sessionIDIn.FindStringSubmatch(call.Turns)
			if m == nil {
				t.Errorf("no session_id in the Job's turn: %s", call.Turns)
				endTalkWrite(w, "no")
				return
			}
			accepted.Store(m[1])
			endCall(w, "session_accept", `{"session_id":"`+m[1]+`"}`)
			return
		}
		endTalkWrite(w, "accepted")
	})
	sum, err := a.client().SessionStart(context.Background(), "ecdsa", 2, "Vault", "ethereum", "")
	if err != nil {
		t.Fatal(err)
	}
	name := "ecdsa-" + hex.EncodeToString(generator[:6])
	waitAlias(t, a, name, "Vault")
	waitAlias(t, b, name, "Vault")
	if got := accepted.Load(); got != sum.SessionID {
		t.Errorf("@keeper accepted %q, want %s", got, sum.SessionID)
	}
}

// An agent lists the keygen Sessions, accepts one another Node started,
// and aborts it with a reason; session_list shows each step. A signing
// Session is never listed, and accepting or aborting one is refused, as
// are an ID that names no Session, an abort without a reason, and acting
// on a Session no longer open (ADR 0049).
func TestAnAgentAcceptsListsAndAbortsKeygens(t *testing.T) {
	a, b, gid, provider := keygenAgents(t, `["talk_write", "session_accept", "session_abort", "session_list"]`)
	ctx := context.Background()
	sum, err := b.client().SessionStart(ctx, "ecdsa", 2, "Vault", "bitcoin", "")
	if err != nil {
		t.Fatal(err)
	}
	id := mustSessionID(t, sum.SessionID)
	waitSessionStart(t, a, id)
	signing := session.ID{0x51}
	signed, err := (cosl.Author{Node: a.id, GroupID: gid}).Sign(cosl.TypeSessionStart, nil, &coslv1.SessionStart{
		SessionId: signing[:], Curve: "ecdsa", T: 2, N: 2, Participants: [][]byte{a.id.NodeID[:], b.id.NodeID[:]}, SignRequestId: bytes.Repeat([]byte{0x77}, 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	commitEnvelope(t, a, b, signed)
	waitSessionStart(t, a, signing)

	sid := sum.SessionID
	got := runCalls(t, a, provider, [][2]string{
		{"session_list", `{}`},
		{"session_accept", `{"session_id":"zz"}`},
		{"session_accept", `{"session_id":"` + strings.Repeat("ab", 32) + `"}`},
		{"session_accept", `{"session_id":"` + signing.String() + `"}`},
		{"session_abort", `{"session_id":"` + signing.String() + `","reason":"no"}`},
		{"session_accept", `{"session_id":"` + strings.ToUpper(sid) + `"}`},
		{"session_list", ``},
		{"session_abort", `{"session_id":"` + sid + `"}`},
		{"session_abort", `{"session_id":"` + sid + `","reason":"too early"}`},
		{"session_accept", `{"session_id":"` + sid + `"}`},
		{"session_list", `{"all":true}`},
	})
	list := func(turn string) []session.Summary {
		t.Helper()
		var sums []session.Summary
		if err := json.Unmarshal([]byte(toolText(t, turn)), &sums); err != nil {
			t.Fatalf("session_list answered %s: %v", turn, err)
		}
		return sums
	}
	if l := list(got[0]); len(l) != 1 || l[0].SessionID != sid || l[0].Status != session.Open || l[0].ProposedAlias != "Vault" ||
		l[0].StartedBy.NodeID != b.id.NodeID.String() || l[0].StartedBy.DisplayName != "bob" || l[0].AcceptedHere == nil || *l[0].AcceptedHere {
		t.Errorf("session_list before the accept answered %s", got[0])
	}
	isToolError(t, got[1], "session_id")
	isToolError(t, got[2], "no Session")
	isToolError(t, got[3], "signing")
	isToolError(t, got[4], "signing")
	if sum := toolSummary(t, got[5]); sum.SessionID != sid || sum.AcceptedHere == nil || !*sum.AcceptedHere {
		t.Errorf("session_accept answered %s", got[5])
	}
	if l := list(got[6]); len(l) != 1 || l[0].AcceptedHere == nil || !*l[0].AcceptedHere {
		t.Errorf("session_list after the accept answered %s", got[6])
	}
	isToolError(t, got[7], "reason")
	if sum := toolSummary(t, got[8]); sum.SessionID != sid || sum.Status != session.Aborted || sum.Reason != "too early" {
		t.Errorf("session_abort answered %s", got[8])
	}
	isToolError(t, got[9], "aborted", "not open")
	isToolError(t, got[10])
	waitAborted(t, b, id, "too early")
	l := runCalls(t, a, provider, [][2]string{{"session_list", `{}`}})
	if s := list(l[0]); len(s) != 1 || s[0].Status != session.Aborted || s[0].Reason != "too early" {
		t.Errorf("session_list after the abort answered %s", l[0])
	}
}
