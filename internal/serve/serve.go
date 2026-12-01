// Package serve is the long-running process: it holds the unlocked Vault,
// speaks to other Nodes over tsnet, and to the local CLI over a unix socket
// (docs/spec/mvp.md §1, §3.5, §4.1, §6.1).
package serve

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"defios.com/internal/btcrpc"
	"defios.com/internal/config"
	"defios.com/internal/cosl"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/nodedir"
	"defios.com/internal/outbox"
	"defios.com/internal/raftx"
	"defios.com/internal/session"
	"defios.com/internal/signreq"
	"defios.com/internal/talk"
	"defios.com/internal/vault"
	groupv1 "defios.com/proto/group/v1"
)

// Ports on tsnet (§4.1). Raft and the forward gate are raftx's.
const (
	RaftPort      = raftx.RaftPort
	ForwardPort   = raftx.ForwardPort
	FormationPort = 4634
	// AttachPort is the control port an Attach drives a Node over (ADR
	// 0050). Options.Attach serves it.
	AttachPort = 4635
)

// ErrAlreadyRunning means another serve has the socket bound.
var ErrAlreadyRunning = errors.New("serve: another serve is already running on this data dir")

// Peer is one machine on the tailnet as the control plane reports it.
type Peer struct {
	Hostname string
	IP       string // tailnet IPv4
	Online   bool
}

// Tailnet is the slice of tsnet.Server this package uses. The production
// adapter is NewTsnet; tests substitute a loopback fake.
type Tailnet interface {
	Up(ctx context.Context) error
	Listen(network, addr string) (net.Listener, error)
	Dial(ctx context.Context, network, addr string) (net.Conn, error) // "<tsnet hostname>:<port>"
	HTTPClient() *http.Client
	Peers(ctx context.Context) ([]Peer, error)
	Close() error
}

// Options is everything Run needs; the Vault has already been unlocked
// into Node by the caller.
type Options struct {
	Paths nodedir.Paths
	// Alias is the Group this serve serves; it keys the Group's storage
	// subtree and shares file (ADR 0007). Empty defaults to the implicit
	// Group (group.ImplicitAlias).
	Alias   string
	Node    *identity.Node
	Config  config.Config
	Tailnet Tailnet
	Logf    func(format string, args ...any)
	// Preparams are the unlocked Vault's ECDSA preparams, passed into
	// engine Start. Vault is that same unlocked file, used to write shares.
	// SessionWaitingFor overrides the 2-minute wait when non-zero.
	// NewEngine nil means this serve does not run Sessions.
	Preparams         []byte
	Vault             *vault.Store
	SessionWaitingFor time.Duration
	NewEngine         func() session.Engine
	// NewSigner is the signing engine; nil means this serve does not sign.
	NewSigner func() session.Engine
	// Getenv and Secrets resolve a config.toml's "$NAME" references: the
	// serve's environment, else the Group's Secrets in the Vault, read at
	// each use so a `secret set` needs no restart (ADR 0013). nil Getenv is
	// os.Getenv; nil Secrets is none.
	Getenv  func(string) string
	Secrets func() (map[string]string, error)
	// AgentBackoff is the wait before an agent's first retry, doubling
	// after each; zero is a second (ADR 0015).
	AgentBackoff time.Duration
	// OnProposal hears each Group proposal another Node delivered and
	// this Node now holds pending; OnAccept each acceptance this Node
	// holds, its own included, with the Group's status after it. Either
	// may be nil. They are called on the request's goroutine.
	OnProposal func(group.Proposal)
	OnAccept   func(gid group.ID, node identity.ID, status group.Status)
	// OnChain hears every chain event of every Conversation (nil conv for
	// Group-level talk), Trigger firings and Jobs' ends among them, whether
	// or not anyone watches it there. It is called under the chains' lock,
	// so it must not block or call the serve.
	OnChain func(conv []byte, ev ChainEvent)
	// OnTalk hears each app.freeform the replica applies after it starts,
	// any Node's, in seq order; OnSession each Session whose status moved
	// with it, one that starts included. OnOutbox hears this Node's Outbox
	// each time what it holds queued changes, oldest first, under the
	// Outbox's lock: it must not call the Outbox. Any may be nil.
	OnTalk    func(conv []byte, m talk.Message)
	OnSession func(session.Summary)
	OnOutbox  func(queued []cosl.Signed)
	// OnKeyAlias hears that this Node wrote a minted Key's alias or Network
	// type to its Workspace config, which no row of the replica marks. May
	// be nil.
	OnKeyAlias func()
	// OnSignRequest hears each Sign Request the replica holds whose status,
	// stances, Session or Broadcast Receipts moved after it starts, one
	// proposed included, and one whose deadline passed (expired, which no
	// message marks). Stance is this Node's. A restore tells what it moved.
	OnSignRequest func(signreq.Summary)
	// OnHookRun hears a firing of this Node's Hooks on a Sign Request each
	// time its Job Runs change: fired, then as each Job starts and ends. It
	// is called under the runs' lock, so it must not block or call the
	// serve.
	OnHookRun func(HookRun)
	// MCPCallTimeout bounds an MCP Server's start and each call of its
	// tools; zero is DefaultMCPCallTimeout (ADR 0030).
	MCPCallTimeout time.Duration
	// ManualBroadcast keeps this Node from broadcasting what it signs on its
	// own: only `sign broadcast` does (tests of it). It still watches what
	// it broadcast (ADR 0045).
	ManualBroadcast bool
	// Profiles are this Node's Agent Profiles as the profile_ Tools read
	// and write them (ADR 0048); nil, and those Tools refuse.
	Profiles Profiles
	// Providers are the served Group's Providers as provider_list and
	// provider_models read them (ADR 0048); nil, and those Tools refuse.
	Providers Providers
	// SecretNames are the served Group's Secret names as secret_list reads
	// them (ADR 0048), never a value or its source; nil, and it refuses.
	SecretNames func(context.Context) ([]string, error)
	// Attach serves the Attach control port (ADR 0050) on l, a listener on
	// the tailnet only, until ctx ends as this serve stops; l is closed
	// then. nil, and the port is not bound.
	Attach func(ctx context.Context, l net.Listener)
}

// Run binds the socket and answers the local API at once, then joins the
// tailnet and serves formation HTTP. Returns when ctx is done or a
// listener fails.
func Run(ctx context.Context, o Options) error {
	r, err := Start(ctx, o)
	if err != nil {
		return err
	}
	return r.Wait()
}

// Running is a serve Start began: it serves until its ctx is done or a
// listener fails.
type Running struct {
	s    *server
	done chan struct{}
	err  error // set before done closes
}

// Done is closed once the serve has stopped and cleaned up.
func (r *Running) Done() <-chan struct{} { return r.done }

// Wait blocks until the serve stops and returns why: nil when its ctx
// ended it.
func (r *Running) Wait() error {
	<-r.done
	return r.err
}

// Start binds the socket and answers the local API before it returns, so a
// socket another serve holds is reported as ErrAlreadyRunning to the
// caller. Joining the tailnet and everything after it runs in the
// background until ctx is done; Wait reports how it ended.
func Start(ctx context.Context, o Options) (*Running, error) {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.Alias == "" {
		o.Alias = group.ImplicitAlias
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	self, err := group.SignIdentity(o.Node, o.Config.DisplayName, o.Config.Hostname)
	if err != nil {
		return nil, err
	}
	socket, err := bindSocket(o.Paths.Socket)
	if err != nil {
		return nil, err
	}
	slot, err := group.OpenSlot(o.Paths.GroupsDir(), o.Alias, o.Node)
	if err != nil {
		socket.Close()
		return nil, fmt.Errorf("serve: %w", err)
	}

	s := &server{opts: o, self: self, slot: slot, ctx: ctx, started: time.Now(), chainCalls: make(chan chainCall), signNudge: make(chan struct{}, 1),
		mcp: newMCPServers(o.Logf)}
	s.chains.onEvent = o.OnChain
	s.jobRuns.onChange = o.OnHookRun
	localSrv := &http.Server{Handler: s.localHandler()}
	errc := make(chan error, 2)
	go func() { errc <- localSrv.Serve(socket) }()
	o.Logf("serve: node %s listening on %s; joining tailnet as %s", o.Node.NodeID, o.Paths.Socket, o.Config.Hostname)
	s.logStatus("resumed")

	r := &Running{s: s, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		defer socket.Close()
		r.err = s.serve(ctx, localSrv, errc)
	}()
	return r, nil
}

// serve joins the tailnet and serves formation HTTP beside the local API
// until ctx is done or a listener fails, then shuts everything down.
func (s *server) serve(ctx context.Context, localSrv *http.Server, errc chan error) error {
	o := s.opts
	var err error
	if err := o.Tailnet.Up(ctx); err != nil {
		localSrv.Close()
		return fmt.Errorf("serve: tailnet: %w", err)
	}
	defer o.Tailnet.Close()
	formation, err := o.Tailnet.Listen("tcp", fmt.Sprintf(":%d", FormationPort))
	if err != nil {
		localSrv.Close()
		return fmt.Errorf("serve: formation listener: %w", err)
	}
	defer formation.Close()
	formationSrv := &http.Server{Handler: s.formationHandler()}
	go func() { errc <- formationSrv.Serve(formation) }()
	if o.Attach != nil {
		attach, err := o.Tailnet.Listen("tcp", fmt.Sprintf(":%d", AttachPort))
		if err != nil {
			formationSrv.Close()
			localSrv.Close()
			return fmt.Errorf("serve: attach listener: %w", err)
		}
		attachCtx, stopAttach := context.WithCancel(ctx)
		attachDone := make(chan struct{})
		go func() {
			defer close(attachDone)
			o.Attach(attachCtx, attach)
		}()
		defer func() {
			stopAttach()
			attach.Close()
			<-attachDone
		}()
	}
	s.tailnetUp.Store(true)
	o.Logf("serve: tailnet up; formation HTTP on :%d", FormationPort)
	s.startReplica() // a valid Group from before this serve started resumes Raft

	select {
	case <-ctx.Done():
		err = nil
	case err = <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	formationSrv.Shutdown(shutdownCtx)
	localSrv.Shutdown(shutdownCtx)
	s.stopReplica()
	s.mcp.close() // the chains that use them have ended
	return err
}

// server is the running state behind both HTTP handlers.
type server struct {
	opts      Options
	self      *groupv1.Identity // signed once at startup
	slot      *group.Slot       // the Current Group this serve serves (§1.2)
	tailnetUp atomic.Bool       // set once Up and the formation listener succeed
	ctx       context.Context   // Run's, set before any handler runs; bounds the join
	started   time.Time         // when Run began, for `node usage` uptime

	holds  aliasHolds   // Key aliases waiting on a mint, from session accept --alias
	drafts drafts       // what network_fill completed, for sign_propose (ADR 0043)
	coins  btcrpc.Coins // the Bitcoin coins scans found, for network_fill (ADR 0056)

	replicaMu sync.Mutex
	replica   *raftx.Replica // nil until the Group is valid
	store     *cosl.Store    // the replica's COSL
	outbox    *outbox.Outbox // what this Node wrote with no leader known (ADR 0025)

	outboxCancel context.CancelFunc
	outboxDone   chan struct{}
	outboxUnlock func() // releases the Outbox's lock once the replica stops

	sessions      *session.Service
	sessionCancel context.CancelFunc
	sessionDone   chan struct{}

	watchCancel context.CancelFunc // stops watchWorkspaces, keepPruned, runChains, keepHooks and keepSchedules
	watchDone   chan struct{}

	chains     chainHub       // this Node's chains of agents, and their watchers
	jobRuns    jobRuns        // this Node's Triggers' Job Runs (ADR 0040)
	signNudge  chan struct{}  // the Outbox changed, so this Node's stance may have moved
	chainCalls chan chainCall // to the replica's chain runner

	mcp *mcpServers // the MCP Server processes agents' runs use (ADR 0030)
}

// bindSocket listens on path with mode 0600. A live listener there means
// another serve; a dead socket file is replaced.
func bindSocket(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("serve: %w", err)
	}
	if IsUp(path) {
		return nil, ErrAlreadyRunning
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("serve: %w", err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("serve: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, fmt.Errorf("serve: %w", err)
	}
	return l, nil
}
