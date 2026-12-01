package shell

import (
	"encoding/json"
	"fmt"
	"slices"

	"defios.com/internal/mention"
	"defios.com/internal/node"
)

// The Talk page's actions, as the Shell offers them. Each acts on the
// served Group and the open Conversation, and returns the page after it.

// Talk is the Talk page now.
func (s *Shell) Talk() TalkState { return s.talk.State() }

// OpenConversation shows conv: node.GroupTalk or a Key's Conversation ID.
func (s *Shell) OpenConversation(conv string) TalkState { return s.talk.openConversation(conv) }

// ReadTo marks conv's talk read up to seq on the Node, as the page shows
// it read to there: conv is open and its end is in view. A conv no longer
// open is left as it is, as the page moved on before this came, and is
// refused, so the page does not take it as read and marks it next time.
func (s *Shell) ReadTo(conv string, seq uint64) error { return s.talk.readTo(conv, seq) }

// SendMessage sends text to the open Conversation.
func (s *Shell) SendMessage(text string) TalkState { return s.talk.send(text) }

// DropQueued drops this person's queued message msgID from the Outbox,
// so it never reaches the log.
func (s *Shell) DropQueued(msgID string) TalkState { return s.talk.dropQueued(msgID) }

// CancelChain cancels the chain of agents that msg_id chain started in the
// open Conversation.
func (s *Shell) CancelChain(chain string) TalkState { return s.talk.cancelChain(chain) }

// RunTranscript is the run of this device's agent handle in chain of
// conv, an agent Job's or one that stayed silent: its blocks of
// thinking, text, tool calls and their results.
func (s *Shell) RunTranscript(conv, chain, handle string) TranscriptView {
	return s.talk.runTranscript(conv, chain, handle)
}

// NewKey starts a keygen Session for a Key on curve, with threshold t,
// proposing alias and networkType ("" for none); this device accepts it.
func (s *Shell) NewKey(curve string, t int, alias, networkType string) TalkState {
	return s.talk.newKey(curve, t, alias, networkType)
}

// AcceptKeygen accepts keygen Session id on this device, with alias as
// this device's own alias for the Key, "" for the one proposed.
func (s *Shell) AcceptKeygen(id, alias string) TalkState { return s.talk.acceptKeygen(id, alias) }

// AbortKeygen aborts keygen Session id, for every device, with reason.
func (s *Shell) AbortKeygen(id, reason string) TalkState { return s.talk.abortKeygen(id, reason) }

// SetKeyAlias names the open Conversation's Key on this device; "" clears
// its alias.
func (s *Shell) SetKeyAlias(alias string) TalkState { return s.talk.setKeyAlias(alias) }

// SetKeyNetworkType sets what this device uses the open Conversation's Key
// for, a Network type of its curve; "" clears it to the curve's default.
func (s *Shell) SetKeyNetworkType(typ string) TalkState { return s.talk.setKeyNetworkType(typ) }

// SetAgentIncluded includes this device's agent handle in the open
// Conversation, or excludes it.
func (s *Shell) SetAgentIncluded(handle string, on bool) TalkState {
	return s.talk.setAgentIncluded(handle, on)
}

// SetLivery gives party, a party key, the Livery livery: <colour>-<brick>,
// node.NoLivery to clear it or node.RandomLivery for a free one. It shows
// at once wherever the party is marked.
func (s *Shell) SetLivery(party, livery string) TalkState { return s.talk.setLivery(party, livery) }

// TranscriptView is a run's Transcript, or why there is none.
type TranscriptView struct {
	Blocks  []json.RawMessage
	Problem *Problem
}

// act runs do against the served Group and the open Conversation, then
// reads again what then. Its error is the Problem of the TalkState it
// returns, unless another Group was shown meanwhile.
func (t *talk) act(do func(a at) error, then ...func()) TalkState {
	a, ok := t.now()
	if !ok {
		return t.State()
	}
	err := do(a)
	for _, f := range then {
		f()
	}
	t.emit()
	st := t.State()
	t.mu.Lock()
	if t.gen == a.gen {
		st.Problem = problemOrNil(err)
	}
	t.mu.Unlock()
	return st
}

func (t *talk) setLivery(party, livery string) TalkState {
	return t.act(func(a at) error {
		return a.n.SetLivery(t.ctx, party, livery)
	}, t.loadLiveries)
}

func (t *talk) readTo(conv string, seq uint64) error {
	a, ok := t.now()
	if !ok || seq == 0 {
		return nil
	}
	if a.conv != conv {
		return errNotOpen
	}
	return a.n.MarkRead(t.ctx, a.group, conv, seq)
}

func (t *talk) openConversation(conv string) TalkState {
	t.mu.Lock()
	if t.group == "" {
		t.mu.Unlock()
		return t.State()
	}
	if t.open != conv {
		t.open, t.msgs, t.wrote, t.summoned, t.unposted, t.wroteStale = conv, nil, nil, nil, nil, true
		t.wroteVer++
		t.handles, t.sizes, t.agents, t.over = nil, nil, nil, nil
		t.cards = map[string]node.SignRequestDetail{}
	}
	t.focus = ""
	t.mu.Unlock()
	t.emit()
	t.loadAll()
	return t.State()
}

// send writes text to the open Conversation as this person's. A mention
// naming no Handle included there is refused before anything is sent, so
// the refusal can name it; so is any message the library refuses. Refused
// keeps it in the composer.
func (t *talk) send(text string) TalkState {
	a, ok := t.now()
	if !ok || text == "" {
		return t.State()
	}
	refused := func(p *Problem) TalkState {
		st := t.State()
		st.Refused = p
		return st
	}
	if names := mention.Handles(text); len(names) > 0 {
		handles, err := a.n.Handles(t.ctx, a.group, a.conv)
		if err != nil {
			return refused(problemOf(err))
		}
		for _, h := range names {
			if !slices.Contains(handles, h) {
				return refused(notIncluded(h))
			}
		}
	}
	if _, err := a.n.Send(t.ctx, a.group, a.conv, node.Outgoing{Text: text}); err != nil {
		return refused(problemOf(err))
	}
	t.loadMessages()
	return t.State()
}

func notIncluded(handle string) *Problem {
	return &Problem{Code: "not-included", Message: fmt.Sprintf(`@%s isn't an agent in this conversation. Include it on the right first, or write \@%s to mention it without summoning it.`, handle, handle)}
}

func (t *talk) dropQueued(msgID string) TalkState {
	return t.act(func(a at) error {
		_, err := a.n.DropQueued(t.ctx, a.group, msgID)
		return err
	}, t.loadMessages)
}

func (t *talk) cancelChain(chain string) TalkState {
	return t.act(func(a at) error {
		_, err := a.n.Cancel(t.ctx, a.group, a.conv, chain)
		return err
	})
}

func (t *talk) newKey(curve string, threshold int, alias, networkType string) TalkState {
	t.mu.Lock()
	t.starting++
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.starting--
		t.mu.Unlock()
	}()
	return t.act(func(a at) error {
		sum, err := a.n.StartKeygen(t.ctx, a.group, node.Keygen{Curve: curve, T: threshold, Alias: alias, NetworkType: networkType})
		if err == nil {
			t.markAccepted(a, sum.SessionID)
		}
		return err
	}, t.loadConversations)
}

func (t *talk) acceptKeygen(id, alias string) TalkState {
	return t.act(func(a at) error {
		err := a.n.AcceptSession(t.ctx, a.group, id, alias, "")
		if err == nil {
			t.markAccepted(a, id)
		}
		return err
	})
}

// markAccepted remembers that this device accepted keygen Session id, so
// the row says so before the Node's next read of its Keygens does
// (AcceptedHere).
func (t *talk) markAccepted(a at, id string) {
	t.mu.Lock()
	if t.gen == a.gen {
		t.accepted[id] = true
	}
	t.mu.Unlock()
}

func (t *talk) abortKeygen(id, reason string) TalkState {
	return t.act(func(a at) error {
		return a.n.AbortSession(t.ctx, a.group, id, reason, "")
	}, t.loadConversations)
}

func (t *talk) setKeyAlias(alias string) TalkState {
	return t.act(func(a at) error {
		if a.conv == node.GroupTalk {
			return nil
		}
		_, err := a.n.SetKeyAlias(t.ctx, a.group, a.conv, alias)
		return err
	}, t.loadConversations)
}

func (t *talk) setKeyNetworkType(typ string) TalkState {
	return t.act(func(a at) error {
		if a.conv == node.GroupTalk {
			return nil
		}
		_, err := a.n.SetKeyNetworkType(t.ctx, a.group, a.conv, typ)
		return err
	}, t.loadConversations)
}

// setAgentIncluded includes or excludes handle in the open Conversation.
// One refused because a Job answers there with that agent, or because its
// Tools' tier may not be included there, names the Job or the place, and
// a Key as the page does.
func (t *talk) setAgentIncluded(handle string, on bool) TalkState {
	return t.act(func(a at) error {
		before, err := a.n.IncludedAgents(t.ctx, a.group, a.conv)
		if err != nil || slices.Contains(before, handle) == on {
			return err
		}
		list := slices.DeleteFunc(slices.Clone(before), func(h string) bool { return h == handle })
		if on {
			list = append(list, handle)
		}
		_, err = a.n.SetIncludedAgents(t.ctx, a.group, a.conv, list)
		return withKeyLabels(err, t.keyLabels())
	}, t.loadSide)
}

// keyLabels names each Key's Conversation the Talk page lists by its
// Workspace name, as the page names the Key.
func (t *talk) keyLabels() map[string]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]string{}
	for _, c := range t.convs.Talk {
		if c.Key != nil && c.Key.Workspace != "" {
			out[c.Key.Workspace] = keyLabel(*c.Key)
		}
	}
	return out
}

func (t *talk) runTranscript(conv, chain, handle string) TranscriptView {
	a, ok := t.now()
	if !ok {
		return TranscriptView{Problem: problemOf(node.ErrNotServed)}
	}
	tr, err := a.n.Transcript(t.ctx, a.group, conv, chain)
	if err != nil {
		return TranscriptView{Problem: problemOf(err)}
	}
	out := TranscriptView{Blocks: []json.RawMessage{}}
	for _, r := range tr.Runs {
		if r.Handle == handle {
			out.Blocks = append(out.Blocks, r.Blocks...)
		}
	}
	return out
}
