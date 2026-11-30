package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"defios.com/internal/engine/tssl"
	"defios.com/internal/identity"
	"defios.com/internal/keyalias"
	"defios.com/internal/node"
	"defios.com/internal/raftx"
	"defios.com/internal/serve"
	"defios.com/internal/session"
)

func sessionCommand(g *globals) *cobra.Command {
	root := &cobra.Command{
		Use:   "session",
		Short: "Start, accept, abort, and inspect keygen Sessions",
	}
	var (
		curve       string
		t           int
		alias       string
		networkType string
	)
	start := &cobra.Command{
		Use:   "start",
		Short: "Start a keygen Session (requires serve); this Node accepts it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSessionStart(cmd, g, curve, t, alias, networkType)
		},
	}
	start.Flags().StringVar(&curve, "curve", "", "ecdsa or eddsa")
	start.Flags().IntVar(&t, "t", 2, "min signers; n is the Roster")
	start.Flags().StringVar(&alias, "alias", "", "Key alias to propose to every Node party to the Key")
	start.Flags().StringVar(&networkType, "network-type", "", "Network type to propose the Key is used for: bitcoin or ethereum (ecdsa), solana (eddsa)")
	root.AddCommand(start)

	var ownAlias string
	accept := &cobra.Command{
		Use:   "accept <session-id>",
		Short: "Accept a keygen Session locally so this Node's engine may start (requires serve)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSessionAccept(cmd, g, args[0], ownAlias)
		},
	}
	accept.Flags().StringVar(&ownAlias, "alias", "", "this Node's own Key alias for the Key, instead of the one proposed")
	root.AddCommand(accept)

	var reason string
	abort := &cobra.Command{
		Use:   "abort <session-id>",
		Short: "Append session.abort (requires serve)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSessionAbort(cmd, g, args[0], reason)
		},
	}
	abort.Flags().StringVar(&reason, "reason", "", "why the Session is aborted")
	root.AddCommand(abort)

	list := &cobra.Command{
		Use:   "list",
		Short: "List Sessions on this replica: id, status, curve, t, n",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return runSessionList(g) },
	}
	bindGroupFlag(g, list)
	root.AddCommand(list)
	inspect := &cobra.Command{
		Use:   "inspect <session-id>",
		Short: "Show one Session's participants, status, and completes",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runSessionInspect(g, args[0]) },
	}
	bindGroupFlag(g, inspect)
	root.AddCommand(inspect)
	return root
}

func runSessionStart(cmd *cobra.Command, g *globals, curve string, t int, alias, networkType string) error {
	if curve != "ecdsa" && curve != "eddsa" {
		return exitUsagef("--curve must be ecdsa or eddsa")
	}
	if t < 1 {
		return exitUsagef("--t must be >= 1")
	}
	if cmd.Flags().Changed("network-type") && !session.FitsCurve(networkType, curve) {
		return exitUsagef("--network-type %q is not a Network type of %s", networkType, curve)
	}
	alias, err := aliasFlag(cmd, alias)
	if err != nil {
		return err
	}
	h, err := openNode(g)
	if err != nil {
		return err
	}
	sum, err := h.StartKeygen(cmd.Context(), node.ServedGroup, node.Keygen{Curve: curve, T: t, Alias: alias, NetworkType: networkType, JobRun: g.app.Getenv("DEFIOS_JOB_RUN")})
	if err != nil {
		return sessionCallError(err)
	}
	if g.json {
		return g.emitJSON(sum)
	}
	fmt.Fprintf(g.app.Stdout, "started %s  %s  t=%d n=%d%s\n", sum.SessionID, sum.Curve, sum.T, sum.N, proposedSuffix(palette{}, sum)) // a mutating verb's confirmation stays plain
	return nil
}

func runSessionAccept(cmd *cobra.Command, g *globals, hexID, alias string) error {
	id, err := parseSessionID(hexID)
	if err != nil {
		return err
	}
	if alias, err = aliasFlag(cmd, alias); err != nil {
		return err
	}
	h, err := openNode(g)
	if err != nil {
		return err
	}
	if err := h.AcceptSession(cmd.Context(), node.ServedGroup, id.String(), alias, g.app.Getenv("DEFIOS_JOB_RUN")); err != nil {
		return sessionCallError(err)
	}
	if g.json {
		return g.emitJSON(struct {
			SessionID string `json:"session_id"`
		}{SessionID: id.String()})
	}
	fmt.Fprintf(g.app.Stdout, "accepted %s\n", id)
	return nil
}

func runSessionAbort(cmd *cobra.Command, g *globals, hexID, reason string) error {
	id, err := parseSessionID(hexID)
	if err != nil {
		return err
	}
	h, err := openNode(g)
	if err != nil {
		return err
	}
	if err := h.AbortSession(cmd.Context(), node.ServedGroup, id.String(), reason, g.app.Getenv("DEFIOS_JOB_RUN")); err != nil {
		return sessionCallError(err)
	}
	if g.json {
		return g.emitJSON(struct {
			SessionID string `json:"session_id"`
			Reason    string `json:"reason,omitempty"`
		}{SessionID: id.String(), Reason: reason})
	}
	fmt.Fprintf(g.app.Stdout, "aborted %s\n", id)
	return nil
}

func runSessionList(g *globals) error {
	h, alias, err := openGroup(g)
	if err != nil {
		return err
	}
	list, err := h.Sessions(context.Background(), alias)
	if err != nil {
		return talkError(err)
	}
	if g.json {
		return g.emitJSON(list)
	}
	p := g.out()
	for _, s := range list {
		fmt.Fprintf(g.app.Stdout, "%s  %s  %s  t=%d n=%d%s%s\n", p.primary(s.SessionID), p.status(s.Status), s.Curve, s.T, s.N, proposedSuffix(p, s), progressSuffix(p, s))
	}
	return nil
}

func runSessionInspect(g *globals, hexID string) error {
	id, err := parseSessionID(hexID)
	if err != nil {
		return err
	}
	h, alias, err := openGroup(g)
	if err != nil {
		return err
	}
	detail, err := h.InspectSession(context.Background(), alias, id.String())
	if err != nil {
		return talkError(err)
	}
	if g.json {
		return g.emitJSON(detail)
	}
	p := g.out()
	fmt.Fprintf(g.app.Stdout, "session %s\nstatus %s\ncurve %s\nt %d\nn %d\n", p.primary(detail.SessionID), p.status(detail.Status), detail.Curve, detail.T, detail.N)
	if detail.ProposedAlias != "" {
		fmt.Fprintf(g.app.Stdout, "proposed_alias %s\n", p.primary(detail.ProposedAlias))
	}
	if detail.ProposedNetworkType != "" {
		fmt.Fprintf(g.app.Stdout, "proposed_network_type %s\n", detail.ProposedNetworkType)
	}
	fmt.Fprintf(g.app.Stdout, "started_by %s\n", p.primary(nodeName(detail.StartedBy)))
	if detail.AcceptedHere != nil {
		fmt.Fprintf(g.app.Stdout, "accepted_here %s\n", p.yesNo(*detail.AcceptedHere))
	}
	if detail.Reason != "" {
		fmt.Fprintf(g.app.Stdout, "reason %s\n", detail.Reason)
	}
	if len(detail.RunningOn) > 0 {
		fmt.Fprintf(g.app.Stdout, "running_on\n")
		for _, n := range detail.RunningOn {
			if n.DisplayName != "" {
				fmt.Fprintf(g.app.Stdout, "  %s %s\n", n.NodeID, n.DisplayName)
			} else {
				fmt.Fprintf(g.app.Stdout, "  %s\n", n.NodeID)
			}
		}
	}
	fmt.Fprintf(g.app.Stdout, "participants\n")
	for _, part := range detail.Participants {
		fmt.Fprintf(g.app.Stdout, "  %s\n", part)
	}
	fmt.Fprintf(g.app.Stdout, "completes\n")
	if len(detail.Completes) == 0 {
		fmt.Fprintf(g.app.Stdout, "  none\n")
		return nil
	}
	for _, c := range detail.Completes {
		fmt.Fprintf(g.app.Stdout, "  %s %s:%s\n", c.Sender, c.Curve, c.PublicKey)
	}
	return nil
}

// aliasFlag is --alias in stored form, or a usage error. Set but empty is
// refused, not taken for no flag at all.
func aliasFlag(cmd *cobra.Command, alias string) (string, error) {
	if !cmd.Flags().Changed("alias") {
		return "", nil
	}
	stored, err := keyalias.Normalize(alias)
	if err != nil {
		return "", exitUsagef("%w", err)
	}
	return stored, nil
}

// proposedSuffix ends a one-line Session with the Key alias and Network
// type it proposes.
func proposedSuffix(p palette, s session.Summary) string {
	out := ""
	if s.ProposedAlias != "" {
		out += "  proposed_alias=" + p.primary(s.ProposedAlias)
	}
	if s.ProposedNetworkType != "" {
		out += "  proposed_network_type=" + s.ProposedNetworkType
	}
	return out
}

// progressSuffix ends a one-line Session with who started it, whether this
// Node accepted it and which Nodes run it, while open, and why it was
// aborted (ADR 0049). The reason, free text, comes last.
func progressSuffix(p palette, s session.Summary) string {
	out := "  started_by=" + p.primary(nodeName(s.StartedBy))
	if s.AcceptedHere != nil {
		out += "  accepted_here=" + p.yesNo(*s.AcceptedHere)
	}
	if len(s.RunningOn) > 0 {
		names := make([]string, len(s.RunningOn))
		for i, n := range s.RunningOn {
			names[i] = nodeName(n)
		}
		out += "  running_on=" + strings.Join(names, ",")
	}
	if s.Reason != "" {
		out += "  reason=" + s.Reason
	}
	return out
}

// nodeName is a Node's display name, or its ID's first 8 hex when the
// reader has no Roster to name it by.
func nodeName(n session.NodeRef) string {
	if n.DisplayName != "" {
		return n.DisplayName
	}
	if len(n.NodeID) > 8 {
		return n.NodeID[:8]
	}
	return n.NodeID
}

func parseSessionID(s string) (session.ID, error) {
	id, err := session.ParseID(strings.ToLower(s))
	if err != nil {
		return session.ID{}, exitUsagef("%w", err)
	}
	return id, nil
}

// openGroup opens this Node and resolves the Group a read verb targets.
func openGroup(g *globals) (*node.Host, string, error) {
	h, err := openNode(g)
	if err != nil {
		return nil, "", err
	}
	alias, err := g.resolveAlias()
	if err != nil {
		return nil, "", err
	}
	return h, alias, nil
}

// sessionCallError maps a serve failure onto an exit code.
func sessionCallError(err error) error {
	var invalid *node.InvalidError
	switch {
	case errors.As(err, &invalid):
		return exitUsagef("%v", err)
	case errors.Is(err, session.ErrBadCurve), errors.Is(err, session.ErrBadNetworkType), errors.Is(err, serve.ErrBadAlias), errors.Is(err, session.ErrNotKeygen):
		return exitUsagef("%w", err)
	case errors.Is(err, raftx.ErrNotInserted):
		return &ExitError{Code: ExitProtocol, Err: err}
	}
	return serveError(err)
}

// sessionTimeout reads DEFIOS_SESSION_TIMEOUT, the test hook for the
// §7.4 wait. Empty means the default.
func sessionTimeout(getenv func(string) string) (time.Duration, error) {
	v := getenv("DEFIOS_SESSION_TIMEOUT")
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("DEFIOS_SESSION_TIMEOUT %q is not a positive duration", v)
	}
	return d, nil
}

// sessionEngine reads DEFIOS_SESSION_ENGINE. Empty is the tss-lib adapter,
// which runs ecdsa or eddsa from the Session's curve. "unavailable" refuses
// Start. "exchange" is the trivial round engine the local-accept test drives.
func sessionEngine(getenv func(string) string, self identity.ID) (func() session.Engine, error) {
	switch getenv("DEFIOS_SESSION_ENGINE") {
	case "", "tss":
		return func() session.Engine { return tssl.New([32]byte(self)) }, nil
	case "unavailable":
		return func() session.Engine { return session.Unavailable{} }, nil
	case "exchange":
		return func() session.Engine { return session.NewExchangeEngine([32]byte(self)) }, nil
	default:
		return nil, fmt.Errorf("DEFIOS_SESSION_ENGINE %q is unknown", getenv("DEFIOS_SESSION_ENGINE"))
	}
}

// signEngine is the signing engine for the same DEFIOS_SESSION_ENGINE
// setting. Only the tss-lib adapter signs; the test engines do not.
func signEngine(getenv func(string) string, self identity.ID) func() session.Engine {
	switch getenv("DEFIOS_SESSION_ENGINE") {
	case "", "tss":
		return func() session.Engine { return tssl.NewSigner([32]byte(self)) }
	}
	return nil
}
