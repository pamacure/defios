package session

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"defios.com/internal/cosl"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/keyalias"
	"defios.com/internal/network"
	coslv1 "defios.com/proto/cosl/v1"
)

// Summary is one `session list` row.
type Summary struct {
	SessionID string `json:"session_id"`
	Status    string `json:"status"`
	Curve     string `json:"curve"`
	T         uint32 `json:"t"`
	N         uint32 `json:"n"`
	// SignRequest is the msg_id of the sign.request a signing Session signs.
	SignRequest string `json:"sign_request,omitempty"`
	// ProposedAlias is the Key alias a keygen Session proposes, if valid. It
	// comes from another Node, so an invalid one is never shown (ADR 0033).
	ProposedAlias string `json:"proposed_alias,omitempty"`
	// ProposedNetworkType is the Network type it proposes for its Key, if
	// one of its curve's; any other is ignored (ADR 0044).
	ProposedNetworkType string `json:"proposed_network_type,omitempty"`
	// StartSeq and Started are where and when its session.start was
	// written; EndSeq and Ended, where and when the row that ended it was,
	// the complete that counts or the first abort: 0 and "" while open.
	StartSeq uint64 `json:"start_seq"`
	Started  string `json:"started"`
	EndSeq   uint64 `json:"end_seq,omitempty"`
	Ended    string `json:"ended,omitempty"`
	// StartedBy is the Node that wrote its session.start.
	StartedBy NodeRef `json:"started_by"`
	// Reason is an aborted Session's: the first abort's.
	Reason string `json:"reason,omitempty"`
	// AcceptedHere is whether this Node has given an open keygen Session
	// its local accept, which never reaches the log; nil when no serve of
	// this Group says (ADR 0049).
	AcceptedHere *bool `json:"accepted_here,omitempty"`
	// RunningOn are the participants that have written a round message for
	// an open keygen Session, in the order they first did: the only sign
	// on the log that another Node has accepted it (ADR 0049).
	RunningOn []NodeRef `json:"running_on,omitempty"`
}

// NodeRef names a Node: its ID, and its display name when the reader has
// the Roster.
type NodeRef struct {
	NodeID      string `json:"node_id"`
	DisplayName string `json:"display_name,omitempty"`
}

// Completion is one participant's session.complete, as `session inspect` shows it.
type Completion struct {
	Sender    string `json:"sender"`
	Curve     string `json:"curve"`
	PublicKey string `json:"public_key"`
	// Signatures are a signing Session's r||s||v hex, one per Digest.
	Signatures []string `json:"signatures,omitempty"`
}

// Detail is `session inspect`: the summary plus participants and completes seen.
type Detail struct {
	Summary
	Participants []string     `json:"participants"`
	Completes    []Completion `json:"completes"`
}

// ReadOption tunes how Sessions are read off replica rows.
type ReadOption func(*reading)

type reading struct {
	verify   verifier
	roster   *group.Roster
	accepted map[ID]bool // nil: not known
}

// WithSignInfo makes a signing Session complete only on a session.complete
// whose signatures verify against the Key and Digests lookup resolves. Without
// it, readers trust a complete row.
func WithSignInfo(lookup func(requestID [32]byte) (SignInfo, error)) ReadOption {
	return func(o *reading) {
		o.verify = func(r *rec, c seen) bool {
			info, err := lookup(r.signReq)
			return err == nil && info.verifies(c.signatures)
		}
	}
}

// WithRoster names the Nodes a Session shows by their display names.
func WithRoster(roster group.Roster) ReadOption {
	return func(o *reading) { o.roster = &roster }
}

// WithAcceptedHere sets AcceptedHere on each open keygen Session: true for
// those in ids, which this Node's serve says it has accepted.
func WithAcceptedHere(ids []ID) ReadOption {
	return func(o *reading) {
		o.accepted = map[ID]bool{}
		for _, id := range ids {
			o.accepted[id] = true
		}
	}
}

func readingOf(opts []ReadOption) reading {
	var o reading
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// List reads Sessions off replica rows, in start order. A Session's
// RunningOn is read off the rows' tss.session messages, which ReadRows
// gives with the rest.
func List(rows []cosl.Row, opts ...ReadOption) ([]Summary, error) {
	o := readingOf(opts)
	recs, err := parse(rows, o.verify)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.summary(o))
	}
	return out, nil
}

// Inspect reads one Session. ErrUnknownSession when id never started.
func Inspect(rows []cosl.Row, id ID, opts ...ReadOption) (Detail, error) {
	o := readingOf(opts)
	recs, err := parse(rows, o.verify)
	if err != nil {
		return Detail{}, err
	}
	r := find(recs, id)
	if r == nil {
		return Detail{}, ErrUnknownSession
	}
	return r.detail(o), nil
}

// ReadRows reads off store the rows of types and the tss.session rows
// since the earliest start of a keygen Session still open, in seq order:
// what List needs to show which Nodes run it. Only one keygen is open at a
// time, so this is about one keygen's rounds and any signing traffic
// beside it; with none open, no round is read (ADR 0014).
func ReadRows(store *cosl.Store, types []uint32) ([]cosl.Row, error) {
	rows, err := store.Log(cosl.Query{MsgTypes: types})
	if err != nil {
		return nil, err
	}
	recs, err := parse(rows, nil)
	if err != nil {
		return nil, err
	}
	var since uint64
	open := false
	for _, r := range recs {
		if !r.isSign && r.status == Open && (!open || r.startSeq < since) {
			since, open = r.startSeq, true
		}
	}
	if !open {
		return rows, nil
	}
	rounds, err := store.Log(cosl.Query{MsgTypes: []uint32{cosl.TypeTssSession}, AfterSeq: since})
	if err != nil {
		return nil, err
	}
	merged := make([]cosl.Row, 0, len(rows)+len(rounds))
	merged = append(merged, rows...)
	merged = append(merged, rounds...)
	slices.SortFunc(merged, func(a, b cosl.Row) int { return cmp.Compare(a.Seq, b.Seq) })
	return merged, nil
}

// Signatures are the signatures a signing Session for the sign.request
// requestID completed with: the first session.complete that counts. ok is
// false when no such Session has completed.
func Signatures(rows []cosl.Row, requestID [32]byte, opts ...ReadOption) (sigs [][]byte, ok bool) {
	recs, err := parse(rows, readingOf(opts).verify)
	if err != nil {
		return nil, false
	}
	for _, r := range recs {
		if !r.isSign || r.signReq != requestID || !r.agreed {
			continue
		}
		for _, c := range r.completes {
			if c.seq == r.completeSeq {
				return cloneAll(c.signatures), true
			}
		}
	}
	return nil, false
}

// SignedSession is a signing Session that completed: the sign.request it
// signed, the Node that started it, its signers, and when the complete
// that counts was written.
type SignedSession struct {
	Request   [32]byte
	Starter   identity.ID
	Signers   []identity.ID
	Completed time.Time
}

// SignedSessions are the signing Sessions in rows that completed, in start
// order: what a Node broadcasts once signed (ADR 0045).
func SignedSessions(rows []cosl.Row, opts ...ReadOption) ([]SignedSession, error) {
	recs, err := parse(rows, readingOf(opts).verify)
	if err != nil {
		return nil, err
	}
	var out []SignedSession
	seen := map[[32]byte]bool{}
	for _, r := range recs {
		if !r.isSign || !r.agreed || seen[r.signReq] {
			continue
		}
		seen[r.signReq] = true
		for _, c := range r.completes {
			if c.seq == r.completeSeq {
				out = append(out, SignedSession{Request: r.signReq, Starter: r.sender, Signers: slices.Clone(r.participants), Completed: time.Unix(0, c.at)})
			}
		}
	}
	return out, nil
}

// rec is one Session reconstructed from the replica.
type rec struct {
	id           ID
	sender       identity.ID
	createdAt    int64
	startSeq     uint64
	curve        string
	t, n         uint32
	participants []identity.ID
	boxes        []*coslv1.SealedBox
	isSign       bool // a signing Session; signReq is the sign.request's msg_id
	signReq      [32]byte
	dup          bool // a signing start for a request that already has one
	proposal     proposal
	abortAt      []uint64
	abortedAt    int64 // the first abort's created_at
	abortReason  string
	completes    []seen
	completeSeq  uint64
	agreed       bool
	conflict     bool
	rounds       []round
	status       string
	reason       string
	valid        bool
	invalid      string
}

type seen struct {
	seq        uint64
	at         int64    // its created_at
	hash       [32]byte // the row's EnvelopeHash
	sender     identity.ID
	curve      string
	publicKey  []byte
	signatures [][]byte
}

type round struct {
	seq    uint64
	sender identity.ID
	msg    *coslv1.TssSession
}

// gate is the key of this Node's local accept: a signing Session is accepted
// per request, before any Session exists, so the request's msg_id stands in
// for the Session id. A duplicate start has no accept of its own.
func (r *rec) gate() ID {
	if r.isSign && !r.dup {
		return ID(r.signReq)
	}
	return r.id
}

func (r *rec) summary(o reading) Summary {
	sum := Summary{
		SessionID: r.id.String(), Status: r.status, Curve: r.curve, T: r.t, N: r.n, ProposedAlias: r.proposal.alias,
		ProposedNetworkType: r.proposal.networkType,
		StartSeq:            r.startSeq, Started: rfc3339(r.createdAt),
		StartedBy: o.ref(r.sender),
		Reason:    r.reason,
	}
	if r.status == Open && !r.isSign {
		if o.accepted != nil {
			here := o.accepted[r.id]
			sum.AcceptedHere = &here
		}
		for _, id := range r.runningOn() {
			sum.RunningOn = append(sum.RunningOn, o.ref(id))
		}
	}
	switch r.status {
	case Complete:
		for _, c := range r.completes {
			if c.seq == r.completeSeq {
				sum.EndSeq, sum.Ended = c.seq, rfc3339(c.at)
			}
		}
	case Aborted:
		sum.EndSeq, sum.Ended = r.abortAt[0], rfc3339(r.abortedAt)
	}
	if r.isSign {
		sum.SignRequest = hex.EncodeToString(r.signReq[:])
	}
	return sum
}

// runningOn are the participants that have written a round for r, in the
// order they first did.
func (r *rec) runningOn() []identity.ID {
	var out []identity.ID
	for _, rd := range r.rounds {
		if slices.Contains(r.participants, rd.sender) && !slices.Contains(out, rd.sender) {
			out = append(out, rd.sender)
		}
	}
	return out
}

// ref names id, by its display name when the Roster is known.
func (o reading) ref(id identity.ID) NodeRef {
	ref := NodeRef{NodeID: id.String()}
	if o.roster != nil {
		if n, ok := o.roster.Lookup(id); ok {
			ref.DisplayName = n.DisplayName
		}
	}
	return ref
}

// rfc3339 is created_at (Unix nanoseconds) as the readers write a time.
func rfc3339(createdAt int64) string {
	return time.Unix(0, createdAt).UTC().Format(time.RFC3339)
}

func (r *rec) detail(o reading) Detail {
	parts := make([]string, len(r.participants))
	for i, id := range r.participants {
		parts[i] = id.String()
	}
	completes := make([]Completion, len(r.completes))
	for i, c := range r.completes {
		completes[i] = Completion{
			Sender:    c.sender.String(),
			Curve:     c.curve,
			PublicKey: hex.EncodeToString(c.publicKey),
		}
		for _, sig := range c.signatures {
			completes[i].Signatures = append(completes[i].Signatures, hex.EncodeToString(sig))
		}
	}
	return Detail{Summary: r.summary(o), Participants: parts, Completes: completes}
}

// verifier says whether a signing Session's session.complete carries valid
// signatures. Nil trusts the row, as the read-only listings do.
type verifier func(r *rec, c seen) bool

func parse(rows []cosl.Row, verify verifier) ([]*rec, error) {
	f := newFold()
	if err := f.add(rows); err != nil {
		return nil, err
	}
	return f.settle(verify), nil
}

// fold is Sessions read off replica rows so far. Rows added in several
// batches, in seq order, give what one batch of them all gives, so serve
// keeps one between wakes and adds only rows it has not seen (ADR 0014).
type fold struct {
	order []ID
	by    map[ID]*rec
	head  uint64 // the seq of the last row added
}

func newFold() *fold { return &fold{by: map[ID]*rec{}} }

// add folds rows in. An error leaves the fold part-way through a row, so
// the caller discards it.
func (f *fold) add(rows []cosl.Row) error {
	for _, row := range rows {
		f.head = row.Seq
		env, err := row.Decode()
		if err != nil {
			return err
		}
		msg, err := cosl.DecodePayload(env.MsgType, env.Payload)
		if err != nil {
			continue // unknown or undecodable; readers skip
		}
		switch p := msg.(type) {
		case *coslv1.SessionStart:
			id, ok := idBytes(p.SessionId)
			if !ok {
				continue
			}
			if _, exists := f.by[id]; exists {
				continue
			}
			r := &rec{
				id:        id,
				sender:    row.Sender,
				createdAt: row.CreatedAt,
				startSeq:  row.Seq,
				curve:     p.Curve,
				t:         p.T,
				n:         p.N,
				boxes:     p.NonceBoxes,
				status:    Open,
			}
			if req, ok := idBytes(p.SignRequestId); ok {
				r.isSign, r.signReq = true, req
			} else {
				r.proposal = proposalOf(string(p.ProposedAlias), string(p.ProposedNetworkType), p.Curve)
			}
			for _, raw := range p.Participants {
				pid, ok := idBytes(raw)
				if !ok {
					continue
				}
				r.participants = append(r.participants, identity.ID(pid))
			}
			f.by[id] = r
			f.order = append(f.order, id)
		case *coslv1.SessionAbort:
			id, ok := idBytes(p.SessionId)
			if !ok {
				continue
			}
			r := f.by[id]
			if r == nil {
				continue
			}
			if r.abortReason == "" {
				r.abortReason = p.Reason
			}
			if len(r.abortAt) == 0 {
				r.abortedAt = row.CreatedAt
			}
			r.abortAt = append(r.abortAt, row.Seq)
		case *coslv1.SessionComplete:
			id, ok := idBytes(p.SessionId)
			if !ok {
				continue
			}
			r := f.by[id]
			if r == nil {
				continue
			}
			r.completes = append(r.completes, seen{
				seq: row.Seq, at: row.CreatedAt, hash: row.EnvelopeHash, sender: row.Sender, curve: p.Curve, publicKey: append([]byte(nil), p.PublicKey...),
				signatures: cloneAll(p.Signatures),
			})
		case *coslv1.TssSession:
			id, ok := idBytes(p.SessionId)
			if !ok {
				continue
			}
			r := f.by[id]
			if r == nil {
				continue
			}
			r.rounds = append(r.rounds, round{seq: row.Seq, sender: row.Sender, msg: p})
		}
	}
	return nil
}

// settle works out every Session's status afresh and returns them in start
// order. A Session no longer open drops its rounds: no engine is fed them
// again, and they are most of what a Session's rows weigh. (A Key whose
// completes later disagree goes back to Open without them, and is given up
// on its conflict before any engine could want them.)
func (f *fold) settle(verify verifier) []*rec {
	out := make([]*rec, 0, len(f.order))
	for _, id := range f.order {
		r := f.by[id]
		r.reset()
		r.recompute(verify)
		if r.status != Open {
			r.rounds = nil
		}
		out = append(out, r)
	}
	return out
}

// reset clears what is worked out on each pass rather than folded from
// rows: serve's recs outlive a wake.
func (r *rec) reset() {
	r.reason = ""
	r.dup, r.valid, r.invalid = false, false, ""
}

func (r *rec) recompute(verify verifier) {
	if r.isSign {
		r.agreed, r.completeSeq = signed(r, verify)
	} else {
		r.agreed, r.completeSeq, r.conflict = agreement(r)
	}
	switch {
	case r.agreed:
		r.status = Complete
	case len(r.abortAt) > 0:
		r.status = Aborted
		r.reason = r.abortReason
	default:
		r.status = Open
	}
}

// signed reports whether a signer has completed with valid signatures. A
// signature proves itself, so the first one that verifies completes the
// Session: no n-of-n agreement (docs/adr/0010-signing-session-semantics.md).
func signed(r *rec, verify verifier) (bool, uint64) {
	for _, c := range r.completes {
		if !slices.Contains(r.participants, c.sender) || len(c.signatures) == 0 {
			continue
		}
		if verify != nil && !verify(r, c) {
			continue
		}
		return true, c.seq
	}
	return false, 0
}

func cloneAll(in [][]byte) [][]byte {
	out := make([][]byte, len(in))
	for i, b := range in {
		out[i] = append([]byte(nil), b...)
	}
	return out
}

// agreement reports whether n distinct participants have completed with
// the same curve and public key as each other and as the start. conflict
// is a complete that disagrees; the Session is not a Key.
func agreement(r *rec) (agreed bool, at uint64, conflict bool) {
	if r.n == 0 || len(r.completes) == 0 {
		return false, 0, false
	}
	var curve string
	var pk []byte
	seen := map[identity.ID]struct{}{}
	for _, c := range r.completes {
		if c.curve != r.curve {
			return false, 0, true
		}
		if pk == nil {
			curve, pk = c.curve, c.publicKey
		} else if c.curve != curve || !bytes.Equal(c.publicKey, pk) {
			return false, 0, true
		}
		if _, ok := seen[c.sender]; ok {
			continue
		}
		seen[c.sender] = struct{}{}
		if len(seen) == int(r.n) {
			at = c.seq
		}
	}
	return len(seen) == int(r.n), at, false
}

// proposal is what a keygen session.start says of its Key: a Key alias in
// the form it is stored, or invalid when it held something that cannot be
// one; and a Network type of its curve, or "" for none or one that is not.
type proposal struct {
	alias       string
	invalid     bool
	networkType string
}

func proposalOf(raw, networkType, curve string) proposal {
	var p proposal
	if raw != "" {
		var err error
		p.alias, err = keyalias.Normalize(raw)
		p.invalid = err != nil
	}
	if FitsCurve(networkType, curve) {
		p.networkType = networkType
	}
	return p
}

// FitsCurve reports whether networkType is a Network type whose Keys sign
// with curve.
func FitsCurve(networkType, curve string) bool {
	return slices.Contains(network.Types(), networkType) && (network.Chain{Type: networkType}).Curve() == curve
}

// Completed is a Key the replica has minted: n session.complete rows agree
// on curve and canonical public key.
type Completed struct {
	SessionID ID
	Curve     string
	PublicKey []byte
	T, N      int
	// ProposedAlias is the valid Key alias its keygen proposed, if any.
	// ProposalInvalid is a proposal that could not be one, which is not shown.
	ProposedAlias   string
	ProposalInvalid bool
	// ProposedNetworkType is the Network type its keygen proposed, if one
	// of its curve's.
	ProposedNetworkType string
}

// CompletedSessions reads minted Keys off the replica. There is no keys table.
func CompletedSessions(rows []cosl.Row) ([]Completed, error) {
	recs, err := parse(rows, nil)
	if err != nil {
		return nil, err
	}
	var out []Completed
	for _, r := range recs {
		if r.isSign || r.status != Complete || len(r.completes) == 0 {
			continue
		}
		out = append(out, Completed{
			SessionID: r.id,
			Curve:     r.curve,
			PublicKey: append([]byte(nil), r.completes[0].publicKey...),
			T:         int(r.t),
			N:         int(r.n),

			ProposedAlias:       r.proposal.alias,
			ProposalInvalid:     r.proposal.invalid,
			ProposedNetworkType: r.proposal.networkType,
		})
	}
	return out, nil
}

// validate is Key policy (§7.1), not a COSL commit rule. An invalid start
// still occupies the one-open slot until it is aborted.
func (r *rec) validate(roster group.Roster) {
	ids := roster.NodeIDs()
	n := len(ids)
	switch {
	case r.curve != "ecdsa" && r.curve != "eddsa":
		r.invalid = fmt.Sprintf("curve %q is not ecdsa or eddsa", r.curve)
	case int(r.n) != n || len(r.participants) != n:
		r.invalid = "participants are not the roster"
	case !(2*int(r.t) > n && int(r.t) <= n):
		r.invalid = fmt.Sprintf("t=%d is not valid for n=%d", r.t, n)
	default:
		for i, id := range ids {
			if r.participants[i] != id {
				r.invalid = "participants are not the roster"
				return
			}
		}
		if !boxesMatch(r.boxes, ids) {
			r.invalid = "nonce boxes do not match the roster"
			return
		}
		r.valid = true
	}
}

func boxesMatch(boxes []*coslv1.SealedBox, ids []identity.ID) bool {
	if len(boxes) != len(ids) {
		return false
	}
	seen := map[identity.ID]struct{}{}
	for _, b := range boxes {
		id, ok := idBytes(b.To)
		if !ok {
			return false
		}
		if len(b.EphemeralPublicKey) != 32 || len(b.Nonce) != 24 || len(b.Ciphertext) == 0 {
			return false
		}
		seen[identity.ID(id)] = struct{}{}
	}
	if len(seen) != len(ids) {
		return false
	}
	for _, id := range ids {
		if _, ok := seen[id]; !ok {
			return false
		}
	}
	return true
}

// plan walks start, abort, and completing rows in seq order. runnable is
// the one open valid Session that may drive an engine. need is every still-
// open Session the layer must abort, with the reason.
func plan(recs []*rec) (runnable *ID, need map[ID]string) {
	need = map[ID]string{}
	type ev struct {
		seq  uint64
		kind int // 1 start, 2 abort, 3 complete
		id   ID
	}
	evs := make([]ev, 0, 2*len(recs))
	by := make(map[ID]*rec, len(recs))
	for _, r := range recs {
		by[r.id] = r
		evs = append(evs, ev{r.startSeq, 1, r.id})
		for _, seq := range r.abortAt {
			evs = append(evs, ev{seq, 2, r.id})
		}
		if r.agreed {
			evs = append(evs, ev{r.completeSeq, 3, r.id})
		}
	}
	slices.SortStableFunc(evs, func(a, b ev) int { return cmp.Compare(a.seq, b.seq) })

	var slot ID
	var have bool
	for _, e := range evs {
		switch e.kind {
		case 1:
			r := by[e.id]
			switch {
			case have:
				need[e.id] = "another session is open"
			case !r.valid:
				need[e.id] = r.invalid
				slot, have = e.id, true
			default:
				slot, have = e.id, true
			}
		case 2, 3:
			delete(need, e.id)
			if have && slot == e.id {
				have = false
			}
		}
	}
	if have && by[slot].valid && need[slot] == "" {
		id := slot
		runnable = &id
	}
	return runnable, need
}

func find(recs []*rec, id ID) *rec {
	for _, r := range recs {
		if r.id == id {
			return r
		}
	}
	return nil
}

func idBytes(b []byte) (ID, bool) {
	if len(b) != 32 {
		return ID{}, false
	}
	var id ID
	copy(id[:], b)
	return id, true
}
