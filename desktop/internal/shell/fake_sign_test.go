package shell_test

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"defios.com/internal/chainfill"
	"defios.com/internal/node"
	"defios.com/internal/session"
	"defios.com/internal/signreq"
	"defios.com/internal/transcript"
)

// The fake Node's Sign Requests: each as `sign inspect` shows it, with this
// Node's Hook runs on it. A t-of-n request is signed as soon as t accept.
// Its fields are guarded by fakeNode.mu.
type fakeSign struct {
	reqs     []*node.SignRequestDetail
	proposed []node.SignSpec
	filled   [][]node.TxSpec
	// transfers are the Transfers TransferTx was asked to build.
	transfers []node.Transfer
	// runs are the Transcript runs of this Node's chains, by chain.
	runs map[string][]transcript.Run
	// cleared are the steps of each chain whose run is in a cleared
	// Transcript.
	cleared map[string][]int
}

func (n *fakeNode) sg() *fakeSign {
	t := n.tk()
	if t.sign == nil {
		t.sign = &fakeSign{runs: map[string][]transcript.Run{}, cleared: map[string][]int{}}
	}
	return t.sign
}

func (n *fakeNode) request(msgID string) *node.SignRequestDetail {
	for _, r := range n.sg().reqs {
		if r.MsgID == msgID {
			return r
		}
	}
	return nil
}

// propose puts a request in conv from nodeID (and its agent handle, "" for
// a person), accepted by its proposer, and emits its event.
func (n *fakeNode) propose(conv, nodeID, handle, reason string, needed int) string {
	n.mu.Lock()
	t := n.tk()
	t.seq++
	d := &node.SignRequestDetail{Detail: signreq.Detail{
		Summary: signreq.Summary{
			Seq: t.seq, MsgID: fmt.Sprintf("5e%062x", t.seq), Conversation: conv, Proposer: nodeID, ProposerHandle: handle,
			CreatedAt: time.Now().UTC().Format(time.RFC3339), Status: signreq.Open, Transactions: 1, Reason: reason,
			Accepted: []string{nodeID}, Accepts: []signreq.Actor{{Node: nodeID, Handle: handle, Seq: t.seq}},
			Needed: needed, KeyKnown: true, Stance: signreq.StanceUnaddressed,
		},
		DeadlineSeconds: 300,
		Details:         []signreq.TxDetail{{Chain: "ethereum chain 1", Type: "ethereum", Lines: []string{"to 0x0102", "value 1000 wei"}}},
		History:         []signreq.Event{{Kind: signreq.EventProposed, Seq: t.seq, At: time.Now().UTC().Format(time.RFC3339), Node: nodeID, Handle: handle}},
	}}
	if handle == "" && nodeID != n.NodeID() {
		d.Accepts[0].Handle = ""
	}
	if nodeID == n.NodeID() {
		d.Stance = signreq.StanceAccepted
	}
	n.sg().reqs = append(n.sg().reqs, d)
	sum := d.Summary
	n.mu.Unlock()
	n.emit(node.Event{SignRequest: &node.SignRequestEvent{Group: n.servedGroup(), Request: sum}})
	return sum.MsgID
}

// answer is nodeID's stance on msgID committed, and its event.
func (n *fakeNode) answer(msgID, nodeID, handle string, refuse bool, reason string) {
	n.mu.Lock()
	r := n.request(msgID)
	n.tk().seq++
	a := signreq.Actor{Node: nodeID, Handle: handle, Seq: n.tk().seq}
	ev := signreq.Event{Kind: signreq.EventAccepted, Seq: a.Seq, At: time.Now().UTC().Format(time.RFC3339), Node: nodeID, Handle: handle}
	if refuse {
		ev.Kind, ev.Reason = signreq.EventRefusal, reason
	}
	r.History = append(r.History, ev)
	if refuse {
		r.Refused = append(r.Refused, nodeID)
		r.Refusals = append(r.Refusals, signreq.Refusal{Actor: a, Reason: reason})
		if len(r.Refused) > 0 && r.Needed > 1 {
			r.Status = signreq.Refused
		}
	} else {
		r.Accepted = append(r.Accepted, nodeID)
		r.Accepts = append(r.Accepts, a)
		if len(r.Accepted) >= r.Needed {
			r.Status, r.Session = signreq.Done, "5e55"
			r.History = append(r.History, signreq.Event{Kind: signreq.Done, Seq: a.Seq, At: ev.At})
		}
	}
	if nodeID == n.NodeID() {
		r.Stance = map[bool]string{true: signreq.StanceRefused, false: signreq.StanceAccepted}[refuse]
	}
	sum := r.Summary
	n.mu.Unlock()
	n.emit(node.Event{SignRequest: &node.SignRequestEvent{Group: n.servedGroup(), Request: sum}})
}

// fail records a Transaction Outcome of result for the signed request's
// one transaction, which fails it, and emits its event.
func (n *fakeNode) fail(msgID, result, detail string) {
	n.mu.Lock()
	r := n.request(msgID)
	n.tk().seq++
	at := time.Now().UTC().Format(time.RFC3339)
	r.Outcomes = append(r.Outcomes, signreq.Outcome{Seq: n.tk().seq, Node: n.NodeID(), At: at, Chain: "ethereum chain 1", Result: result, Detail: detail})
	r.History = append(r.History, signreq.Event{Kind: signreq.EventOutcome, Seq: n.tk().seq, At: at, Node: n.NodeID(), Result: result, Reason: detail})
	r.Status, r.Failure, r.Retry = signreq.Failed, result, signreq.Retryable(result)
	sum := r.Summary
	n.mu.Unlock()
	n.emit(node.Event{SignRequest: &node.SignRequestEvent{Group: n.servedGroup(), Request: sum}})
}

// hookRun records run on its Sign Request and emits its event.
func (n *fakeNode) hookRun(run node.HookRun) {
	n.mu.Lock()
	if r := n.request(run.Event.SignRequestID); r != nil {
		i := slices.IndexFunc(r.Hooks, func(h node.HookRun) bool { return h.ID == run.ID })
		if i >= 0 {
			r.Hooks[i] = run
		} else {
			r.Hooks = append(r.Hooks, run)
		}
	}
	n.mu.Unlock()
	n.emit(node.Event{HookRun: &node.HookRunEvent{Group: n.servedGroup(), Run: run}})
}

func (n *fakeNode) SignRequests(_ context.Context, group string) ([]node.SignRequest, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.servedOrErr(group); err != nil {
		return nil, err
	}
	var out []node.SignRequest
	for _, r := range n.sg().reqs {
		out = append(out, node.SignRequest{Summary: r.Summary, Hooks: slices.Clone(r.Hooks)})
	}
	return out, nil
}

func (n *fakeNode) InspectSignRequest(_ context.Context, group, msgID string) (node.SignRequestDetail, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.servedOrErr(group); err != nil {
		return node.SignRequestDetail{}, err
	}
	r := n.request(msgID)
	if r == nil {
		return node.SignRequestDetail{}, signreq.ErrUnknown
	}
	d := *r
	d.Hooks = slices.Clone(r.Hooks)
	d.BroadcastReceipts = slices.Clone(r.BroadcastReceipts)
	d.History = slices.Clone(r.History)
	return d, nil
}

// TransferTx builds an Ethereum transfer, the recipient as protojson
// bytes; a recipient that is not hex is invalid.
func (n *fakeNode) TransferTx(_ context.Context, group, keyQuery string, tr node.Transfer) (node.TxSpec, error) {
	n.mu.Lock()
	n.sg().transfers = append(n.sg().transfers, tr)
	n.mu.Unlock()
	to, err := hex.DecodeString(strings.TrimPrefix(tr.To, "0x"))
	if err != nil || tr.To == "" {
		return node.TxSpec{}, &node.InvalidError{Err: fmt.Errorf("the recipient must be a 0x address")}
	}
	raw, _ := json.Marshal(map[string]any{"to": base64.StdEncoding.EncodeToString(to), "value": tr.Amount})
	return node.TxSpec{Network: tr.Network, Ethereum: raw}, nil
}

// KeyBalance gives the Key 1.5 ETH on eth and fails on any other
// Network named, as reading the chains would.
func (n *fakeNode) KeyBalance(_ context.Context, group, keyQuery, alias string) (node.KeyBalances, error) {
	if alias != "" && alias != "eth" {
		return node.KeyBalances{}, fmt.Errorf("no Network %q", alias)
	}
	return node.KeyBalances{Key: keyQuery, NetworkType: "ethereum", Balances: []node.NetworkBalance{
		{Network: "eth", Chain: "ethereum chain 1", Address: "0x7E5F4552091A69125d5DfCb7b8C2659029395Bdf", Balance: "1500000000000000000", Unit: "wei", Amount: "1.5", Coin: "ETH"},
	}}, nil
}

// FillTransactions fills an Ethereum transaction's nonce, as reading the
// chain would, and passes a Bitcoin one through with its lines.
func (n *fakeNode) FillTransactions(_ context.Context, group, keyQuery string, txs []node.TxSpec) (node.Filled, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sg().filled = append(n.sg().filled, txs)
	out := node.Filled{}
	for i, tx := range txs {
		if tx.Bitcoin != nil {
			out.Transactions = append(out.Transactions, tx)
			out.Notes = append(out.Notes, chainfill.Note{Index: i, Network: tx.Network, Chain: "bitcoin mainnet", Filled: []string{"inputs"}, Lines: []string{"output 0 bc1q… (Key cold)"}})
			continue
		}
		if tx.Ethereum != nil {
			var in map[string]any
			json.Unmarshal(tx.Ethereum, &in)
			in["nonce"] = "7"
			tx.Ethereum, _ = json.Marshal(in)
		}
		out.Transactions = append(out.Transactions, tx)
		out.Notes = append(out.Notes, chainfill.Note{Index: i, Network: tx.Network, Chain: "ethereum chain 1", Filled: []string{"nonce"}})
	}
	return out, nil
}

func (n *fakeNode) ProposeSignRequest(_ context.Context, group, keyQuery string, spec node.SignSpec, _ string) (node.Sent, error) {
	n.mu.Lock()
	if err := n.servedOrErr(group); err != nil {
		n.mu.Unlock()
		return node.Sent{}, err
	}
	if err := signreq.CheckReason(spec.Reason); err != nil {
		n.mu.Unlock()
		return node.Sent{}, err
	}
	n.sg().proposed = append(n.sg().proposed, spec)
	conv, needed := keyQuery, 2
	for _, k := range n.tk().keys {
		if k.ConversationID == keyQuery || k.Key == keyQuery {
			conv, needed = k.ConversationID, k.T
		}
	}
	n.mu.Unlock()
	id := n.propose(conv, n.NodeID(), "", spec.Reason, needed)
	return node.Sent{MsgID: id, Seq: 1}, nil
}

func (n *fakeNode) AcceptSignRequest(_ context.Context, group, msgID, _ string) (node.Answered, error) {
	return n.stance(group, msgID, false, "")
}

func (n *fakeNode) RefuseSignRequest(_ context.Context, group, msgID, reason, _ string) (node.Answered, error) {
	if err := signreq.CheckReason(reason); err != nil {
		return node.Answered{}, &node.InvalidError{Err: err}
	}
	return n.stance(group, msgID, true, reason)
}

// stance answers msgID as this Node: committed, or, with no leader, queued
// and seen as this Node's stance only.
func (n *fakeNode) stance(group, msgID string, refuse bool, reason string) (node.Answered, error) {
	n.mu.Lock()
	r := n.request(msgID)
	switch {
	case r == nil:
		n.mu.Unlock()
		return node.Answered{}, signreq.ErrUnknown
	case r.Stance == signreq.StanceRefused:
		n.mu.Unlock()
		return node.Answered{}, session.ErrAlreadyRefused
	case r.Stance == signreq.StanceAccepted:
		n.mu.Unlock()
		return node.Answered{}, session.ErrAlreadyAccepted
	}
	if n.tk().noLeader {
		r.Stance = map[bool]string{true: signreq.StanceRefused, false: signreq.StanceAccepted}[refuse]
		sum := r.Summary
		n.mu.Unlock()
		n.emit(node.Event{SignRequest: &node.SignRequestEvent{Group: group, Request: sum}})
		return node.Answered{Queued: true}, nil
	}
	n.mu.Unlock()
	n.answer(msgID, n.NodeID(), "", refuse, reason)
	return node.Answered{}, nil
}

// commitStances commits this Node's queued stances, as a leader coming
// back does.
func (n *fakeNode) commitStances() {
	n.mu.Lock()
	n.tk().noLeader = false
	var todo []*node.SignRequestDetail
	for _, r := range n.sg().reqs {
		if r.Stance != signreq.StanceUnaddressed && !slices.Contains(r.Accepted, n.NodeID()) && !slices.Contains(r.Refused, n.NodeID()) {
			todo = append(todo, r)
		}
	}
	n.mu.Unlock()
	for _, r := range todo {
		n.answer(r.MsgID, n.NodeID(), "", r.Stance == signreq.StanceRefused, "queued refusal")
	}
}

func (n *fakeNode) BroadcastSignRequest(_ context.Context, group, msgID string) (node.Broadcast, error) {
	n.mu.Lock()
	r := n.request(msgID)
	if r == nil || r.Status != signreq.Done && r.Status != signreq.Failed {
		n.mu.Unlock()
		return node.Broadcast{}, signreq.ErrNotSigned
	}
	n.tk().seq++
	r.BroadcastReceipts = append(r.BroadcastReceipts, signreq.BroadcastReceipt{
		Seq: n.tk().seq, Broadcaster: n.NodeID(), At: time.Now().UTC().Format(time.RFC3339),
		Transactions: []signreq.BroadcastedTx{{Chain: "ethereum chain 1", TxHash: "0xabc"}},
	})
	r.History = append(r.History, signreq.Event{Kind: signreq.EventBroadcast, Seq: n.tk().seq, At: time.Now().UTC().Format(time.RFC3339), Node: n.NodeID()})
	r.Broadcasts, r.FullyBroadcast = len(r.BroadcastReceipts), true
	r.Status, r.Failure, r.Retry = signreq.Broadcast, "", false
	sum := r.Summary
	n.mu.Unlock()
	n.emit(node.Event{SignRequest: &node.SignRequestEvent{Group: group, Request: sum}})
	return node.Broadcast{}, nil
}

func (n *fakeNode) Transcript(_ context.Context, group, conv, chain string) (node.Transcript, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	runs, ok := n.sg().runs[chain]
	if !ok {
		return node.Transcript{}, &node.ChainNotFoundError{Prefix: chain, Searched: node.ChainPlace{Group: group, Conversation: conv}}
	}
	return node.Transcript{Chain: chain, Runs: runs, Cleared: n.sg().cleared[chain]}, nil
}
