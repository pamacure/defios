package serve_test

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"defios.com/internal/key"
)

// An untiered agent reads the Group's status and whether each Roster Node
// answers on the tailnet now, which Node is its own, and never a public
// key (ADR 0049).
func TestAnAgentInspectsTheGroup(t *testing.T) {
	a, b, _, provider := agentPair(t, "builder")
	writeConfig(t, a.paths.AgentProfileFile("builder"), "provider = \"claude\"\nmax_turns = 40\ntools = [\"talk_write\", \"group_inspect\"]\n\n[body]\nmodel = \"claude-test\"\nstream = true\nmax_tokens = 1024\n")
	got := runCalls(t, a, provider, [][2]string{
		{"group_inspect", ``},
		{"group_inspect", `{"bogus":1}`},
	})
	text := toolText(t, got[0])
	var v struct {
		Status string                       `json:"status"`
		Roster []map[string]json.RawMessage `json:"roster"`
	}
	if err := json.Unmarshal([]byte(text), &v); err != nil || v.Status != "valid" || len(v.Roster) != 2 {
		t.Fatalf("group_inspect answered %s: %v", text, err)
	}
	for _, r := range v.Roster {
		var id string
		if err := json.Unmarshal(r["node_id"], &id); err != nil {
			t.Fatalf("node_id in %s: %v", text, err)
		}
		self := id == a.id.NodeID.String()
		if id != a.id.NodeID.String() && id != b.id.NodeID.String() {
			t.Errorf("a row for no Roster Node: %s", text)
		}
		if string(r["reachable"]) != "true" {
			t.Errorf("%s is not reachable: %s", id, text)
		}
		if _, ok := r["display_name"]; !ok {
			t.Errorf("no display_name: %s", text)
		}
		if you, ok := r["you"]; self != ok || ok && string(you) != "true" {
			t.Errorf("you on %s (self %v): %s", id, self, text)
		}
		if len(r) > 4 {
			t.Errorf("a row gives more than node_id, display_name, reachable and you: %s", text)
		}
	}
	for _, n := range []*node{a, b} {
		for _, k := range [][]byte{n.id.AuthPublicKey, n.id.EncryptionPublicKey} {
			if strings.Contains(text, hex.EncodeToString(k)) {
				t.Errorf("group_inspect gives a public key: %s", text)
			}
		}
	}
	if !strings.Contains(got[1], `"is_error":true`) {
		t.Errorf("group_inspect took input it does not know: %s", got[1])
	}
}

// A Key-tier signer is offered group_inspect in its Key's Conversation, to
// check whether co-signers are online (ADR 0049).
func TestASignerInspectsTheGroupInItsKeysConversation(t *testing.T) {
	a, b, gid, provider := agentPair(t, "auditor")
	grantTools(t, a, "auditor", `["talk_write", "sign_accept", "group_inspect"]`)
	k := mintPublicKey(t, a, b, gid, generator)
	waitWorkspace(t, a, k)
	includeIn(t, a, k, "auditor")
	before := len(provider.seen())
	provider.set(func(n int, w http.ResponseWriter, _ *http.Request) {
		streamParts(w)
		if n == before+1 {
			endCall(w, "group_inspect", `{}`)
			return
		}
		endTalkWrite(w, "noted")
	})
	conv := key.ConversationID("ecdsa", generator)
	if _, events := summonIn(t, a, conv[:], "@auditor is bob online?"); !strings.HasSuffix(events, "commit:noted end") {
		t.Fatalf("events = %s", events)
	}
	text := toolText(t, lastTurn(provider.seen()[before+1]))
	if !strings.Contains(text, `"status":"valid"`) || !strings.Contains(text, `"node_id":"`+b.id.NodeID.String()+`","display_name":`) {
		t.Errorf("group_inspect in a Key's Conversation answered %s", text)
	}
}
