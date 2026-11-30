package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"defios.com/internal/agent"
	"defios.com/internal/config"
	"defios.com/internal/network"
	"defios.com/internal/session"
	"defios.com/internal/signreq"
)

// keygenRules is what every keygen Session Tool's description says of how
// a keygen goes (ADR 0049).
var keygenRules = fmt.Sprintf("A keygen Session mints a new Key the whole Group holds: every Roster Node is a participant, and each must be live and accept it within %s, or it aborts. "+
	"Only one Session may be open at a time. group_inspect says which Roster Nodes are reachable; session_list, which keygens are open and where they run. ", session.DefaultWaitingFor)

// sessionStartDescription tells the model what session_start does.
var sessionStartDescription = "Start a keygen Session for a new Key, as your Node and under your Handle: starting is your Node's accept. " +
	"network_type is what the Key is for, bitcoin, ethereum or solana, and fixes its curve (ECDSA for bitcoin and ethereum, EdDSA for solana). " +
	"t is how many Nodes must sign with it: with n Roster Nodes, 2t > n and t ≤ n. alias is the Key alias proposed to every Node; " +
	"a Node where it is invalid or taken keeps the Key with no alias. " + keygenRules +
	"Your start does not record your Handle: once started, say in talk what you proposed and why. Returns the Session as session_list gives it."

// sessionAcceptDescription tells the model what session_accept does.
var sessionAcceptDescription = "Accept a keygen Session another Node started, as your Node and under your Handle, so your Node takes part in minting its Key. " +
	"Your Node takes the alias it proposes. Accept only a Key the Group should have: read the talk and session_list first. " + keygenRules +
	"It refuses a signing Session: those are not yours to act on. Returns the Session as session_list gives it."

// sessionAbortDescription tells the model what session_abort does.
var sessionAbortDescription = "Abort an open keygen Session for the whole Group, as your Node and under your Handle, saying why. " +
	"A keygen has no decline: every Roster Node is a participant, so refusing one aborts it. Doing nothing lets it lapse. " + keygenRules +
	"It refuses a signing Session: those are not yours to act on. Returns the Session as session_list gives it."

// sessionListDescription tells the model what session_list does.
const sessionListDescription = "List this Group's keygen Sessions in the order they started, as JSON: " +
	`[{"session_id":"<hex>","status":"open|complete|aborted","curve":"ecdsa|eddsa","t":…,"n":…,"proposed_alias":"…","proposed_network_type":"…",` +
	`"started":"<RFC 3339>","started_by":{"node_id":"…","display_name":"…"},"reason":"<an aborted one's>","accepted_here":true|false,"running_on":[{"node_id":"…","display_name":"…"}]}]. ` +
	"accepted_here is whether your Node has accepted an open one. running_on are the Nodes that have begun running it: " +
	"a Node's accept never reaches the log, so running is the only sign another Node accepted. Signing Sessions are not listed. Read-only."

var (
	// sessionStartSchema is session_start's input: all of it required.
	sessionStartSchema = json.RawMessage(`{"type":"object","properties":{` +
		`"network_type":{"type":"string","enum":["bitcoin","ethereum","solana"],"description":"What the Key is for; fixes its curve."},` +
		`"t":{"type":"integer","minimum":1,"description":"How many Nodes must sign: 2t > n and t ≤ n, n the Roster's size."},` +
		`"alias":{"type":"string","description":"The Key alias to propose."}},` +
		`"required":["network_type","t","alias"],"additionalProperties":false}`)
	// sessionAcceptSchema is session_accept's input: no alias, for the
	// Node takes the one proposed.
	sessionAcceptSchema = json.RawMessage(`{"type":"object","properties":{` +
		`"session_id":{"type":"string","description":"The keygen Session's hex ID, from session_list."}},` +
		`"required":["session_id"],"additionalProperties":false}`)
	// sessionAbortSchema is session_abort's input: the reason required.
	sessionAbortSchema = json.RawMessage(`{"type":"object","properties":{` +
		`"session_id":{"type":"string","description":"The keygen Session's hex ID, from session_list."},` +
		`"reason":{"type":"string","description":"Why it is aborted, for the Group."}},` +
		`"required":["session_id","reason"],"additionalProperties":false}`)
	// sessionListSchema is session_list's input: none.
	sessionListSchema = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
)

// sessionTool is the keygen Session Tool name, ok false if name is none.
// Each acts on the served Group, for it runs only in Group-level talk,
// as placed has checked.
func (s *server) sessionTool(name string) (agent.Tool, bool) {
	switch name {
	case config.ToolSessionStart:
		return agent.Tool{Name: name, Description: sessionStartDescription, Schema: sessionStartSchema, Call: s.sessionStartTool}, true
	case config.ToolSessionAccept:
		return agent.Tool{Name: name, Description: sessionAcceptDescription, Schema: sessionAcceptSchema, Call: s.sessionAcceptTool}, true
	case config.ToolSessionAbort:
		return agent.Tool{Name: name, Description: sessionAbortDescription, Schema: sessionAbortSchema, Call: s.sessionAbortTool}, true
	case config.ToolSessionList:
		return agent.Tool{Name: name, Description: sessionListDescription, Schema: sessionListSchema, Call: s.sessionListTool}, true
	}
	return agent.Tool{}, false
}

// decodeStrict decodes input into v, refusing a field v has not.
func decodeStrict(input json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// sessionStartTool is session_start: a keygen Session started here, with
// its curve from its Network type, refused before anything is appended
// when the threshold, alias or Network type will not do or a Session is
// open already.
func (s *server) sessionStartTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		NetworkType string `json:"network_type"`
		T           *int   `json:"t"`
		Alias       string `json:"alias"`
	}
	if decodeStrict(input, &in) != nil || in.T == nil {
		return "", errors.New(`its input must be {"network_type": "bitcoin|ethereum|solana", "t": <threshold>, "alias": "<Key alias>"}`)
	}
	curve := curveOf(in.NetworkType)
	if curve == "" {
		return "", fmt.Errorf("network_type %q is none of %s", in.NetworkType, strings.Join(network.Types(), ", "))
	}
	if strings.TrimSpace(in.Alias) == "" {
		return "", errors.New("alias is required: the Key alias to propose")
	}
	rec, ok := s.slot.Current()
	if !ok {
		return "", errors.New("your Node has no Group yet")
	}
	n, t := len(rec.Roster().Nodes()), *in.T
	switch {
	case 2*t <= n:
		return "", fmt.Errorf("t = %d breaks 2t > n: n is %d, so t must be at least %d", t, n, n/2+1)
	case t > n:
		return "", fmt.Errorf("t = %d breaks t ≤ n: n is %d", t, n)
	}
	sums, err := s.sessionSummaries()
	if err != nil {
		return "", err
	}
	for _, sum := range sums {
		if sum.Status == session.Open {
			kind := "keygen"
			if sum.SignRequest != "" {
				kind = "signing"
			}
			return "", fmt.Errorf("%s Session %s is open, and only one may be open at a time: wait for it to end", kind, sum.SessionID)
		}
	}
	sum, err := s.sessionStart(ctx, curve, t, in.Alias, in.NetworkType, "")
	if err != nil {
		return "", toolError(err)
	}
	if got, ok := s.appliedSession(ctx, sum.SessionID, func(session.Summary) bool { return true }); ok {
		sum = got
	}
	return toolJSON(sum)
}

// appliedSession is Session id as this Node's replica lists it once done
// says it has applied what this Node appended, so a next call here sees
// it; ok false if that takes longer than a commit should.
func (s *server) appliedSession(ctx context.Context, id string, done func(session.Summary) bool) (session.Summary, bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		sums, err := s.sessionSummaries()
		if err == nil {
			for _, got := range sums {
				if got.SessionID == id && done(got) {
					return got, true
				}
			}
		}
		select {
		case <-ctx.Done():
			return session.Summary{}, false
		case <-tick.C:
		}
	}
}

// curveOf is the curve a Key for Network type typ signs with, "" for no
// Network type.
func curveOf(typ string) string {
	for _, c := range []string{"ecdsa", "eddsa"} {
		if session.FitsCurve(typ, c) {
			return c
		}
	}
	return ""
}

// sessionAcceptTool is session_accept: this Node's accept of a keygen
// Session, taking its proposed alias.
func (s *server) sessionAcceptTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	if decodeStrict(input, &in) != nil || in.SessionID == "" {
		return "", errors.New(`its input must be {"session_id": "<hex Session ID>"}`)
	}
	id, err := s.openKeygen(in.SessionID)
	if err != nil {
		return "", err
	}
	svc := s.sessionLayer()
	if svc == nil {
		return "", ErrNoReplica
	}
	// AcceptKeygen, not the socket's sessionAccept, which with no alias
	// would take a signing Session too.
	if err := svc.AcceptKeygen(ctx, id); err != nil {
		return "", toolError(err)
	}
	sum, err := s.keygenSession(id.String())
	if err != nil {
		return "", err
	}
	return toolJSON(sum)
}

// sessionAbortTool is session_abort: session.abort of an open keygen
// Session, with its reason.
func (s *server) sessionAbortTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		SessionID string `json:"session_id"`
		Reason    string `json:"reason"`
	}
	if decodeStrict(input, &in) != nil || in.SessionID == "" {
		return "", errors.New(`its input must be {"session_id": "<hex Session ID>", "reason": "<why>"}`)
	}
	if strings.TrimSpace(in.Reason) == "" {
		return "", errors.New("reason is required: say why, for the Group")
	}
	id, err := s.openKeygen(in.SessionID)
	if err != nil {
		return "", err
	}
	if err := s.sessionAbort(ctx, id, in.Reason, ""); err != nil {
		return "", toolError(err)
	}
	sum, ok := s.appliedSession(ctx, id.String(), func(got session.Summary) bool { return got.Status != session.Open })
	if !ok {
		return toolJSON(struct {
			SessionID string `json:"session_id"`
			Status    string `json:"status"`
		}{id.String(), session.Aborted})
	}
	return toolJSON(sum)
}

// sessionListTool is session_list: the keygen Sessions as they are when
// called, in start order.
func (s *server) sessionListTool(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct{}
	if len(bytes.TrimSpace(input)) > 0 && decodeStrict(input, &in) != nil {
		return "", errors.New("its input must be {}")
	}
	sums, err := s.sessionSummaries()
	if err != nil {
		return "", err
	}
	out := []session.Summary{}
	for _, sum := range sums {
		if sum.SignRequest == "" {
			out = append(out, sum)
		}
	}
	return toolJSON(out)
}

// openKeygen is the ID of the open keygen Session hexID names, refusing
// one that is not.
func (s *server) openKeygen(hexID string) (session.ID, error) {
	sum, err := s.keygenSession(hexID)
	if err != nil {
		return session.ID{}, err
	}
	if sum.Status != session.Open {
		return session.ID{}, fmt.Errorf("Session %s is %s, not open", sum.SessionID, sum.Status)
	}
	return session.ParseID(sum.SessionID)
}

// keygenSession is the keygen Session hexID names, refusing an ID that is
// none and a signing Session.
func (s *server) keygenSession(hexID string) (session.Summary, error) {
	id, err := session.ParseID(strings.ToLower(strings.TrimSpace(hexID)))
	if err != nil {
		return session.Summary{}, fmt.Errorf("session_id: %w", err)
	}
	sums, err := s.sessionSummaries()
	if err != nil {
		return session.Summary{}, err
	}
	for _, sum := range sums {
		if sum.SessionID != id.String() {
			continue
		}
		if sum.SignRequest != "" {
			return session.Summary{}, fmt.Errorf("Session %s is a signing Session: you act on keygen Sessions only (%w)", sum.SessionID, session.ErrNotKeygen)
		}
		return sum, nil
	}
	return session.Summary{}, fmt.Errorf("no Session %s: session_list lists the keygen Sessions (%w)", id, session.ErrUnknownSession)
}

// sessionSummaries are the served Group's Sessions in start order, as
// `session list` reads them, with AcceptedHere from this Node's Session
// layer, as sessionStatuses does not.
func (s *server) sessionSummaries() ([]session.Summary, error) {
	_, store, ok := s.current()
	if !ok {
		return nil, ErrNoReplica
	}
	rows, err := session.ReadRows(store, signreq.LookupMsgTypes)
	if err != nil {
		return nil, err
	}
	opts := []session.ReadOption{SignInfoOf(rows)}
	if rec, ok := s.slot.Current(); ok {
		opts = append(opts, session.WithRoster(rec.Roster()))
	}
	if ids, err := s.sessionsAccepted(); err == nil {
		opts = append(opts, session.WithAcceptedHere(ids))
	}
	return session.List(rows, opts...)
}
