package node

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"defios.com/internal/attach"
	"defios.com/internal/attachgrant"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/plugin"
	"defios.com/internal/serve"
	"defios.com/internal/vault"
)

// The host side of an Attach (ADR 0050): a served Group's control port,
// serving this Host to the Roster Nodes it holds an Attach grant for.

// ErrNotOverAttach: a call an Attach may not make. The host's passphrase,
// its secret values and Backups never cross the wire, and its lifecycle
// stays with its own machine.
var ErrNotOverAttach = attach.ErrNotOverAttach

// attachPolicy is how an Attach may call a method of Node.
type attachPolicy int

const (
	// attachRefused: never, with ErrNotOverAttach.
	attachRefused attachPolicy = iota + 1
	// attachNodeWide: freely; it names no Group.
	attachNodeWide
	// attachInGroup: its first argument is a Group alias, which must be
	// the served Group's: a grant in one Group grants nothing in another.
	attachInGroup
)

// attachPolicies holds every method of Node. One missing from it is
// refused, so a method added to Node stays off the wire until it is
// given a policy here.
var attachPolicies = map[string]attachPolicy{
	// The lifecycle and the passphrase stay with the host's own machine;
	// locking or switching would take it off the tailnet the Attach rides.
	"Check": attachRefused, "Unlock": attachRefused, "Lock": attachRefused, "Switch": attachRefused,
	"NewGroup": attachRefused, "Discover": attachRefused, "Propose": attachRefused,
	"Accept": attachRefused, "Decline": attachRefused,
	"RevealSecret": attachRefused, "Backup": attachRefused, "CheckPassphrase": attachRefused,
	"CheckPassphraseChange": attachRefused, "ChangePassphrase": attachRefused,

	"NodeID": attachNodeWide, "DisplayName": attachNodeWide, "Status": attachNodeWide,
	"Subscribe": attachNodeWide, "Groups": attachNodeWide, "GroupByID": attachNodeWide,
	"AgentProfiles": attachNodeWide, "AgentProfile": attachNodeWide, "AddAgentProfile": attachNodeWide,
	"EditAgentProfile": attachNodeWide, "DeleteAgentProfile": attachNodeWide, "AgentBrief": attachNodeWide,
	"SetAgentBrief": attachNodeWide, "Grant": attachNodeWide, "Revoke": attachNodeWide,
	"Liveries": attachNodeWide, "SetLivery": attachNodeWide, "FreeLiveries": attachNodeWide,
	"Plugins": attachNodeWide, "InstalledPlugins": attachNodeWide, "StagePluginInstall": attachNodeWide,
	"StagePluginUpdate": attachNodeWide, "RemovePlugin": attachNodeWide,

	"InspectGroup":  attachInGroup,
	"Conversations": attachInGroup, "ResolveConversation": attachInGroup, "Messages": attachInGroup,
	"Lean": attachInGroup, "Chat": attachInGroup, "Handles": attachInGroup, "Send": attachInGroup,
	"Cancel": attachInGroup, "Follow": attachInGroup, "Transcript": attachInGroup,
	"LiveTranscripts": attachInGroup, "LiveRuns": attachInGroup, "UnpostedRuns": attachInGroup,
	"ClearTranscripts": attachInGroup, "Outbox": attachInGroup, "DropQueued": attachInGroup,
	"Keys": attachInGroup, "InspectKey": attachInGroup, "SetKeyAlias": attachInGroup,
	"SetKeyNetworkType": attachInGroup, "StartKeygen": attachInGroup, "AcceptSession": attachInGroup,
	"AbortSession": attachInGroup, "Sessions": attachInGroup, "InspectSession": attachInGroup,
	"SignRequests": attachInGroup, "InspectSignRequest": attachInGroup, "FillTransactions": attachInGroup,
	"ProposeSignRequest": attachInGroup, "AcceptSignRequest": attachInGroup, "RefuseSignRequest": attachInGroup,
	"DeclineSignRequest": attachInGroup, "BroadcastSignRequest": attachInGroup,
	"IncludedAgents": attachInGroup, "IncludeAgent": attachInGroup, "ExcludeAgent": attachInGroup,
	"Providers": attachInGroup, "Provider": attachInGroup, "AddProvider": attachInGroup,
	"EditProvider": attachInGroup, "RemoveProvider": attachInGroup,
	"Secrets": attachInGroup, "Secret": attachInGroup, "SetSecret": attachInGroup, "RemoveSecret": attachInGroup,
	"Jobs": attachInGroup, "AddJob": attachInGroup, "EditJob": attachInGroup, "DeleteJob": attachInGroup,
	"Hooks": attachInGroup, "AddHook": attachInGroup, "EditHook": attachInGroup, "DeleteHook": attachInGroup,
	"Schedules": attachInGroup, "AddSchedule": attachInGroup, "EditSchedule": attachInGroup,
	"DeleteSchedule": attachInGroup, "GroupConfigTOML": attachInGroup, "SetGroupConfigTOML": attachInGroup,
	"RunJob":   attachInGroup,
	"Networks": attachInGroup, "Network": attachInGroup, "AddNetwork": attachInGroup,
	"EditNetwork": attachInGroup, "RemoveNetwork": attachInGroup, "KeyBalance": attachInGroup,
	"GroupSettings": attachInGroup, "EditGroupSettings": attachInGroup,
	"Usage": attachInGroup, "TokenUsage": attachInGroup,
	"MarkRead": attachInGroup, "SignRuns": attachInGroup, "TransferTx": attachInGroup,
	"SetIncludedAgents": attachInGroup, "ProviderModels": attachInGroup,
	"JobRuns": attachInGroup, "JobRun": attachInGroup,
}

// The calls on a PluginStage a StagePlugin* call returned over an Attach,
// which names it by the ID that call returned beside it.
const (
	attachStageCommit = "PluginStage.Commit"
	attachStageClose  = "PluginStage.Close"
)

var (
	nodeType       = reflect.TypeFor[Node]()
	contextType    = reflect.TypeFor[context.Context]()
	errorType      = reflect.TypeFor[error]()
	passphraseType = reflect.TypeFor[Passphrase]()
)

// attachUnclassified is the methods of Node with no Attach policy.
func attachUnclassified() []string {
	var out []string
	for i := range nodeType.NumMethod() {
		if name := nodeType.Method(i).Name; attachPolicies[name] == 0 {
			out = append(out, name)
		}
	}
	return out
}

// attachHost serves one served Group's control port.
type attachHost struct {
	h     *Host
	alias string
	self  *identity.Node

	mu   sync.Mutex
	live map[*attach.Server]identity.ID
}

// serveAttaches answers l until ctx ends, then waits for every Attach on
// it to end.
func (h *Host) serveAttaches(ctx context.Context, l net.Listener, alias string, self *identity.Node) {
	a := &attachHost{h: h, alias: alias, self: self, live: map[*attach.Server]identity.ID{}}
	go a.watchGrants(ctx)
	var wg sync.WaitGroup
	for {
		conn, err := l.Accept()
		if err != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.handle(ctx, conn)
		}()
	}
	wg.Wait()
}

// watchGrants ends each live Attach whose grant is revoked. It checks
// every live Attach against the grants as they stand at each look, not
// against how they changed, so a grant and its revoke between two looks
// still end an Attach opened in between.
func (a *attachHost) watchGrants(ctx context.Context) {
	t := time.NewTicker(a.h.o.AttachRecheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.mu.Lock()
		live := len(a.live)
		a.mu.Unlock()
		if live == 0 {
			continue
		}
		// Grants that do not read grant nothing: every Attach ends.
		ids, err := attachgrant.List(a.h.p, a.alias)
		if err != nil {
			a.h.o.Logf("node: Attach grants: %v", err)
		}
		a.mu.Lock()
		var ended []*attach.Server
		for srv, who := range a.live {
			if err != nil || !slices.Contains(ids, who) {
				ended = append(ended, srv)
			}
		}
		a.mu.Unlock()
		for _, srv := range ended {
			srv.End(attach.ErrRevoked)
		}
	}
}

// handle runs one connection: its handshake, then its calls until it
// ends, and logs it.
func (a *attachHost) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	// Until the handshake is done, a host that stops just closes conn;
	// after it, the Server tells the attacher why.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	rec, err := group.LoadAlias(a.h.p.GroupsDir(), a.alias)
	if err != nil || rec.Status() != group.Valid {
		return // no Roster yet: nothing may Attach
	}
	roster := map[identity.ID]ed25519.PublicKey{}
	for _, n := range rec.Roster().Nodes() {
		roster[n.NodeID] = n.AuthPublicKey
	}
	host := attach.Host{
		Group: rec.GroupID(),
		Alias: a.alias,
		Self:  a.self,
		Pinned: func(id identity.ID) (ed25519.PublicKey, bool) {
			k, ok := roster[id]
			return k, ok
		},
		Granted: func(id identity.ID) (bool, error) { return attachgrant.Granted(a.h.p, a.alias, id) },
	}
	start := time.Now()
	who, err := host.Accept(conn)
	if err != nil {
		var r *attach.Refusal
		if errors.As(err, &r) {
			a.log(who, !r.Verified, start, attach.ReasonOf(err))
		}
		return
	}
	if !stop() {
		a.log(who, false, start, attach.ReasonHostStopped)
		return
	}
	a.h.o.Logf("node: %s attached in Group %s", who, a.alias)
	srv := attach.NewServer(conn, EncodeAttachError)
	c := &attachConn{a: a, who: who, srv: srv, stages: map[uint64]*PluginStage{}}
	a.mu.Lock()
	a.live[srv] = who
	a.mu.Unlock()
	err = srv.Serve(ctx, c.call)
	a.mu.Lock()
	delete(a.live, srv)
	a.mu.Unlock()
	c.closeStages()
	reason := attach.ReasonOf(err)
	a.h.o.Logf("node: %s's Attach in Group %s ended: %s", who, a.alias, reason)
	a.log(who, false, start, reason)
}

// log appends an Attach by who, from start until now, to the attach log:
// unverified when who only claimed to be that Node.
func (a *attachHost) log(who identity.ID, unverified bool, start time.Time, reason string) {
	e := attach.Entry{NodeID: who.String(), Unverified: unverified, Start: start.UTC(), End: time.Now().UTC(), Reason: reason}
	if err := attach.AppendLog(a.h.p.AttachLogFile(a.alias), e); err != nil {
		a.h.o.Logf("node: attach log: %v", err)
	}
}

// attachConn is one open Attach.
type attachConn struct {
	a   *attachHost
	who identity.ID
	srv *attach.Server

	mu        sync.Mutex
	stages    map[uint64]*PluginStage
	nextStage uint64
}

// closeStages drops the Plugin stages the Attach left open.
func (c *attachConn) closeStages() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, s := range c.stages {
		s.Close()
		delete(c.stages, id)
	}
}

// call answers one call of the Attach, once its grant still holds.
func (c *attachConn) call(ctx context.Context, method string, args []json.RawMessage) (attach.Reply, error) {
	granted, err := attachgrant.Granted(c.a.h.p, c.a.alias, c.who)
	if err != nil {
		return attach.Reply{}, err
	}
	if !granted {
		c.srv.End(attach.ErrRevoked)
		return attach.Reply{}, attach.ErrRevoked
	}
	switch method {
	case attachStageCommit, attachStageClose:
		return c.stageCall(method, args)
	}
	policy := attachPolicies[method]
	if policy != attachNodeWide && policy != attachInGroup {
		return attach.Reply{}, fmt.Errorf("%w: %s", ErrNotOverAttach, method)
	}
	m := reflect.ValueOf(Node(c.a.h)).MethodByName(method)
	in, err := c.args(ctx, method, m.Type(), args, policy)
	if err != nil {
		return attach.Reply{}, err
	}
	if method == "StagePluginInstall" {
		if err := attachableSource(in[1].String()); err != nil {
			return attach.Reply{}, err
		}
	}
	out := m.Call(in)
	if n := len(out); n > 0 && m.Type().Out(n-1) == errorType {
		if err, _ := out[n-1].Interface().(error); err != nil {
			return attach.Reply{}, err
		}
		out = out[:n-1]
	}
	return c.reply(method, out)
}

// args decodes a call's arguments into m's parameters, giving the call's
// ctx where it takes one. A Passphrase is refused unless empty, and then
// is none: the host uses the one it holds.
func (c *attachConn) args(ctx context.Context, method string, mt reflect.Type, args []json.RawMessage, policy attachPolicy) ([]reflect.Value, error) {
	var in []reflect.Value
	w := 0
	for i := range mt.NumIn() {
		t := mt.In(i)
		if t == contextType {
			in = append(in, reflect.ValueOf(ctx))
			continue
		}
		if w >= len(args) {
			return nil, fmt.Errorf("attach: %s takes more than %d arguments", method, len(args))
		}
		raw := args[w]
		if t == passphraseType {
			var phrase string
			if err := json.Unmarshal(raw, &phrase); err != nil || phrase != "" {
				return nil, fmt.Errorf("%w: a passphrase; the host uses the one it holds", ErrNotOverAttach)
			}
			in = append(in, reflect.Zero(t))
		} else {
			v := reflect.New(t)
			if err := json.Unmarshal(raw, v.Interface()); err != nil {
				return nil, fmt.Errorf("attach: %s argument %d: %w", method, w, err)
			}
			if w == 0 && policy == attachInGroup && v.Elem().String() != c.a.alias {
				return nil, fmt.Errorf("%w: %q is not the Group this Attach is in", ErrUnknownGroup, v.Elem().String())
			}
			in = append(in, v.Elem())
		}
		w++
	}
	if w != len(args) {
		return nil, fmt.Errorf("attach: %s takes %d arguments, not %d", method, w, len(args))
	}
	return in, nil
}

// attachableSource refuses a Plugin source on the host's own filesystem:
// to an attacher it is a path on a machine it is not at.
func attachableSource(raw string) error {
	src, err := plugin.ParseSource(raw)
	if err != nil {
		return &InvalidError{Err: err}
	}
	if !src.Git() || strings.HasPrefix(strings.ToLower(src.URL), "file:") {
		return fmt.Errorf("%w: a Plugin from a path on the host; install it from a repository", ErrNotOverAttach)
	}
	return nil
}

// reply puts a call's results on the wire, opening a stream for one that
// returned one and keeping what the Attach must not see of another Group.
func (c *attachConn) reply(method string, out []reflect.Value) (attach.Reply, error) {
	var rep attach.Reply
	for _, v := range out {
		var res any = v.Interface()
		switch r := res.(type) {
		case <-chan Event:
			rep.Events = func(ctx context.Context, send func(json.RawMessage) error) error {
				for ev := range r {
					if err := sendJSON(send, ev); err != nil {
						return err
					}
				}
				return nil
			}
			continue
		case *ChainStream:
			rep.Events = func(ctx context.Context, send func(json.RawMessage) error) error {
				defer r.Close()
				stop := context.AfterFunc(ctx, func() { r.Close() })
				defer stop()
				for {
					ev, err := r.Next()
					if err != nil {
						if ctx.Err() != nil {
							return nil
						}
						return err
					}
					if err := sendJSON(send, ev); err != nil {
						return err
					}
				}
			}
			continue
		case *PluginStage:
			c.mu.Lock()
			c.nextStage++
			id := c.nextStage
			c.stages[id] = r
			c.mu.Unlock()
			raw, err := json.Marshal(r)
			if err != nil {
				return attach.Reply{}, err
			}
			rep.Result = append(rep.Result, raw, json.RawMessage(strconv.FormatUint(id, 10)))
			continue
		case []GroupSummary:
			res = slices.DeleteFunc(r, func(g GroupSummary) bool { return g.Alias != c.a.alias })
		}
		if method == "GroupByID" && res != c.a.alias {
			return attach.Reply{}, fmt.Errorf("%w: no Group by that ID is in this Attach", ErrUnknownGroup)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			return attach.Reply{}, fmt.Errorf("attach: %s: %w", method, err)
		}
		rep.Result = append(rep.Result, raw)
	}
	return rep, nil
}

// sendJSON sends v as one event of a stream.
func sendJSON(send func(json.RawMessage) error, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return send(raw)
}

// stageCall commits or closes a PluginStage this Attach was given.
func (c *attachConn) stageCall(method string, args []json.RawMessage) (attach.Reply, error) {
	var id uint64
	if len(args) != 1 || json.Unmarshal(args[0], &id) != nil {
		return attach.Reply{}, fmt.Errorf("attach: %s takes a stage ID", method)
	}
	c.mu.Lock()
	s := c.stages[id]
	delete(c.stages, id)
	c.mu.Unlock()
	if s == nil {
		return attach.Reply{}, fmt.Errorf("attach: no Plugin stage %d on this Attach", id)
	}
	if method == attachStageClose {
		s.Close()
		return attach.Reply{}, nil
	}
	defer s.Close()
	return attach.Reply{}, s.Commit()
}

// Errors a front end tells apart, under the codes they cross an Attach
// with. Sentinels decode to an error that Is the sentinel and keeps the
// host's message.
var attachSentinels = []struct {
	code string
	err  error
}{
	{"no_node", ErrNoNode},
	{"unknown_group", ErrUnknownGroup},
	{"served_elsewhere", ErrServedElsewhere},
	{"unlocked", ErrUnlocked},
	{"locked", ErrLocked},
	{"no_passphrase", ErrNoPassphrase},
	{"hosted", ErrHosted},
	{"unknown_profile", ErrUnknownProfile},
	{"profile_exists", ErrProfileExists},
	{"profile_unchanged", ErrProfileUnchanged},
	{"no_free_livery", ErrNoFreeLivery},
	{"bad_passphrase", vault.ErrBadPassphrase},
	{"vault_busy", vault.ErrBusy},
	{"stream_ended", serve.ErrStreamEnded},
	{"already_defined", ErrAlreadyDefined},
	{"not_defined", ErrNotDefined},
	{"no_job", ErrNoJob},
	{"no_job_run", ErrNoJobRun},
}

// Typed errors whose fields cross an Attach as the error's Detail.
var attachTyped = []struct {
	code string
	zero func() error
}{
	{"vault_leftover", func() error { return &vault.LeftoverError{} }},
	{"no_replica", func() error { return &NoReplicaError{} }},
	{"livery_taken", func() error { return &LiveryTakenError{} }},
	{"no_headscale_url", func() error { return &NoHeadscaleURLError{} }},
	{"key_alias_taken", func() error { return &KeyAliasTakenError{} }},
	{"profile_included", func() error { return &ProfileIncludedError{} }},
	{"job_not_included", func() error { return &JobNotIncludedError{} }},
	{"misplaced", func() error { return &MisplacedError{} }},
	{"plugin_granted", func() error { return &PluginGrantedError{} }},
	{"chain_not_found", func() error { return &ChainNotFoundError{} }},
}

// Typed errors that wrap another error, which crosses as their message:
// encode gives the Detail of their other fields, decode the error back.
var attachWrapping = []struct {
	code   string
	encode func(error) (json.RawMessage, bool)
	decode func(msg string, detail json.RawMessage) error
}{
	{"invalid",
		func(err error) (json.RawMessage, bool) {
			var e *InvalidError
			if !errors.As(err, &e) {
				return nil, false
			}
			raw, _ := json.Marshal(e.Field)
			return raw, true
		},
		func(msg string, detail json.RawMessage) error {
			e := &InvalidError{Err: errors.New(msg)}
			json.Unmarshal(detail, &e.Field)
			return e
		}},
	{"config",
		func(err error) (json.RawMessage, bool) {
			var e *ConfigError
			return nil, errors.As(err, &e)
		},
		func(msg string, _ json.RawMessage) error { return &ConfigError{Err: errors.New(msg)} }},
	{"nodes_unreachable",
		func(err error) (json.RawMessage, bool) {
			var e *NodesUnreachableError
			if !errors.As(err, &e) {
				return nil, false
			}
			raw, _ := json.Marshal(e.Nodes)
			return raw, true
		},
		func(msg string, detail json.RawMessage) error {
			e := &NodesUnreachableError{Err: errors.New(msg)}
			json.Unmarshal(detail, &e.Nodes)
			return e
		}},
}

// EncodeAttachError is err as it crosses an Attach: under the code of the
// typed error it is, if any, so DecodeAttachError gives that error back.
func EncodeAttachError(err error) *attach.WireError {
	for _, t := range attachWrapping {
		if detail, ok := t.encode(err); ok {
			return &attach.WireError{Code: t.code, Message: err.Error(), Detail: detail}
		}
	}
	for _, t := range attachTyped {
		target := reflect.New(reflect.TypeOf(t.zero()))
		if errors.As(err, target.Interface()) {
			detail, jerr := json.Marshal(target.Elem().Interface())
			if jerr == nil {
				return &attach.WireError{Code: t.code, Message: err.Error(), Detail: detail}
			}
		}
	}
	for _, s := range attachSentinels {
		if errors.Is(err, s.err) {
			return &attach.WireError{Code: s.code, Message: err.Error()}
		}
	}
	return attach.EncodeError(err)
}

// DecodeAttachError is the error w stands for, as EncodeAttachError put
// it on the wire.
func DecodeAttachError(w *attach.WireError) error {
	for _, t := range attachWrapping {
		if t.code == w.Code {
			return t.decode(w.Message, w.Detail)
		}
	}
	for _, t := range attachTyped {
		if t.code == w.Code {
			e := t.zero()
			if json.Unmarshal(w.Detail, e) == nil {
				return e
			}
		}
	}
	for _, s := range attachSentinels {
		if s.code == w.Code {
			return &wireSentinel{msg: w.Message, err: s.err}
		}
	}
	if err := w.Err(); err != w {
		return &wireSentinel{msg: w.Message, err: err}
	}
	return w
}

// wireSentinel is a sentinel error from the host, with its message.
type wireSentinel struct {
	msg string
	err error
}

func (e *wireSentinel) Error() string { return e.msg }
func (e *wireSentinel) Unwrap() error { return e.err }
