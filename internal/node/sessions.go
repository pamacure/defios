package node

import (
	"context"
	"strings"

	"defios.com/internal/cosl"
	"defios.com/internal/group"
	"defios.com/internal/keyalias"
	"defios.com/internal/network"
	"defios.com/internal/serve"
	"defios.com/internal/session"
	"defios.com/internal/signreq"
)

// Session failures a front end tells apart, besides ErrNotServed,
// NoReplicaError and NodesUnreachableError: session.ErrBadCurve,
// serve.ErrBadAlias (a Key alias invalid or taken here),
// session.ErrNotKeygen, session.ErrUnknownSession, session.ErrNotParticipant
// and raftx.ErrNotInserted.

// NodesUnreachableError: StartKeygen started nothing because these Roster
// Nodes are not reachable now, and a keygen needs every one live. It is
// worth a retry once they are up.
type NodesUnreachableError struct {
	Nodes []RosterNode // Reachable false, in Roster order
	Err   error
}

func (e *NodesUnreachableError) Error() string { return e.Err.Error() }
func (e *NodesUnreachableError) Unwrap() error { return e.Err }

// rosterNode is r as a front end sees it.
func rosterNode(r serve.RosterReach) RosterNode {
	return RosterNode{NodeID: r.NodeID.String(), DisplayName: r.DisplayName, Reachable: r.Reachable}
}

// Session is one Session as the replica holds it: a keygen's, or a Sign
// Request's signing.
type Session = session.Summary

// SessionDetail is a Session with its participants and completes.
type SessionDetail = session.Detail

// Keygen is a keygen Session to start: its curve, its threshold and the
// Key alias it proposes to every Node party to the Key, "" for none.
type Keygen struct {
	Curve string // ecdsa or eddsa
	T     int    // min signers; n is the Roster
	Alias string
	// NetworkType is the Network type to propose for the Key, one of its
	// curve's, or "" for none (ADR 0044).
	NetworkType string
	// JobRun is DEFIOS_JOB_RUN when an exec Job starts it, else "": serve
	// records the Session on that Job Run (ADR 0049).
	JobRun string
}

// StartKeygen starts a keygen Session in groupAlias, which must be served;
// this Node accepts it.
func (h *Host) StartKeygen(ctx context.Context, groupAlias string, k Keygen) (Session, error) {
	if k.Curve != "ecdsa" && k.Curve != "eddsa" {
		return Session{}, invalidf("curve must be ecdsa or eddsa")
	}
	if k.T < 1 {
		return Session{}, invalidf("t must be >= 1")
	}
	if k.NetworkType != "" && !session.FitsCurve(k.NetworkType, k.Curve) {
		return Session{}, invalidf("network type must be one of %s's: %s", k.Curve, strings.Join(curveNetworkTypes(k.Curve), ", "))
	}
	alias, err := storedAlias(k.Alias)
	if err != nil {
		return Session{}, err
	}
	api, err := h.reach(ctx, groupAlias)
	if err != nil {
		return Session{}, err
	}
	sum, err := api.SessionStart(ctx, k.Curve, k.T, alias, k.NetworkType, k.JobRun)
	return sum, wrapServed(err)
}

// curveNetworkTypes are the Network types whose Keys sign with curve.
func curveNetworkTypes(curve string) []string {
	var out []string
	for _, t := range network.Types() {
		if session.FitsCurve(t, curve) {
			out = append(out, t)
		}
	}
	return out
}

// AcceptSession accepts Session id here so this Node's engine may start,
// with alias as its own Key alias for the Key instead of the one proposed,
// unless "". jobRun is as Keygen.JobRun.
func (h *Host) AcceptSession(ctx context.Context, groupAlias, id, alias, jobRun string) error {
	sid, err := parseSessionID(id)
	if err != nil {
		return err
	}
	if alias, err = storedAlias(alias); err != nil {
		return err
	}
	api, err := h.reach(ctx, groupAlias)
	if err != nil {
		return err
	}
	return wrapServed(api.SessionAccept(ctx, sid, alias, jobRun))
}

// AbortSession appends session.abort for Session id, with reason. jobRun
// is as Keygen.JobRun.
func (h *Host) AbortSession(ctx context.Context, groupAlias, id, reason, jobRun string) error {
	sid, err := parseSessionID(id)
	if err != nil {
		return err
	}
	api, err := h.reach(ctx, groupAlias)
	if err != nil {
		return err
	}
	return wrapServed(api.SessionAbort(ctx, sid, reason, jobRun))
}

// Sessions lists groupAlias's Sessions in start order, from its replica.
// AcceptedHere is set only while groupAlias is served (ADR 0049).
func (h *Host) Sessions(ctx context.Context, groupAlias string) ([]Session, error) {
	rows, opts, err := h.sessionRows(ctx, groupAlias)
	if err != nil {
		return nil, err
	}
	return session.List(rows, opts...)
}

// InspectSession is Session id of groupAlias, from its replica.
func (h *Host) InspectSession(ctx context.Context, groupAlias, id string) (SessionDetail, error) {
	sid, err := parseSessionID(id)
	if err != nil {
		return SessionDetail{}, err
	}
	rows, opts, err := h.sessionRows(ctx, groupAlias)
	if err != nil {
		return SessionDetail{}, err
	}
	return session.Inspect(rows, sid, opts...)
}

// sessionRows are the rows groupAlias's Sessions are read off, the rounds
// of open ones among them, and the options the front ends read them with:
// the Roster's names, and what this Node accepted if a serve says.
func (h *Host) sessionRows(ctx context.Context, groupAlias string) ([]cosl.Row, []session.ReadOption, error) {
	store, err := h.replica(groupAlias)
	if err != nil {
		return nil, nil, err
	}
	defer store.Close()
	rows, err := session.ReadRows(store, signreq.LookupMsgTypes)
	if err != nil {
		return nil, nil, err
	}
	return rows, h.sessionOptions(ctx, groupAlias, rows), nil
}

// sessionOptions read Sessions off rows as a front end shows them. A Group
// not served, or a serve that does not answer, leaves AcceptedHere unset.
func (h *Host) sessionOptions(ctx context.Context, groupAlias string, rows []cosl.Row) []session.ReadOption {
	opts := []session.ReadOption{serve.SignInfoOf(rows)}
	if rec, err := group.LoadAlias(h.p.GroupsDir(), groupAlias); err == nil {
		opts = append(opts, session.WithRoster(rec.Roster()))
	}
	if api, err := h.reach(ctx, groupAlias); err == nil {
		if ids, err := api.SessionsAccepted(ctx); err == nil {
			opts = append(opts, session.WithAcceptedHere(ids))
		}
	}
	return opts
}

func parseSessionID(s string) (session.ID, error) {
	id, err := session.ParseID(strings.ToLower(s))
	if err != nil {
		return session.ID{}, &InvalidError{Err: err}
	}
	return id, nil
}

// storedAlias is a Key alias in stored form, "" for none.
func storedAlias(alias string) (string, error) {
	if alias == "" {
		return "", nil
	}
	stored, err := keyalias.Normalize(alias)
	if err != nil {
		return "", &InvalidError{Err: err}
	}
	return stored, nil
}
