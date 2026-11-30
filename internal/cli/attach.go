package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"defios.com/internal/attach"
	"defios.com/internal/attachgrant"
	"defios.com/internal/identity"
	"defios.com/internal/nodedir"
)

// attachCommand is `attach`: the Nodes this Node lets Attach to it, per
// Group (ADR 0050). Grants are written here and nowhere else (see
// grantAttach). It works without serve.
func attachCommand(g *globals) *cobra.Command {
	root := &cobra.Command{
		Use:   "attach",
		Short: "Let other Nodes of a Group's Roster Attach to this Node",
		Long: `An Attach grant lets one other Node of a Group's Roster drive this Node over that Group's
tailnet, acting as this Node, from the desktop app. A Node starts with none, sharing a Roster
grants nothing, and a grant in one Group grants nothing in another. Grant only a Node whose
machine you trust with this one: anyone at that Node, unlocked, can drive this Node.`,
	}
	grant := &cobra.Command{
		Use:   "grant <node>",
		Short: "Let a Roster Node, by Node ID or display name, Attach to this Node",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runAttachGrant(g, args[0]) },
	}
	bindGroupFlag(g, grant)
	revoke := &cobra.Command{
		Use:   "revoke <node>",
		Short: "Take back a Node's Attach grant, by Node ID or display name",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return runAttachRevoke(g, args[0]) },
	}
	bindGroupFlag(g, revoke)
	list := &cobra.Command{
		Use:   "list",
		Short: "List the Nodes that may Attach to this Node in the Group",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return runAttachList(g) },
	}
	bindGroupFlag(g, list)
	log := &cobra.Command{
		Use:   "log",
		Short: "Show each Attach to this Node in the Group, oldest first: who, when, and how it ended",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return runAttachLog(g) },
	}
	bindGroupFlag(g, log)
	root.AddCommand(grant, revoke, list, log)
	return root
}

// attachGrantRow is one Attach grant as list shows it, and as grant and
// revoke report one under --json with changed.
type attachGrantRow struct {
	NodeID      string `json:"node_id"`
	DisplayName string `json:"display_name"`
	Changed     *bool  `json:"changed,omitempty"`
}

func runAttachGrant(g *globals, name string) error {
	alias, err := g.resolveAlias()
	if err != nil {
		return err
	}
	n, changed, err := grantAttach(g.paths(), alias, name)
	if err != nil {
		return err
	}
	if g.json {
		return g.emitJSON(attachGrantRow{NodeID: n.NodeID.String(), DisplayName: n.DisplayName, Changed: &changed})
	}
	if !changed {
		fmt.Fprintf(g.app.Stdout, "%s (%s) already may Attach to this Node in Group %s\n", n.DisplayName, n.NodeID, alias)
		return nil
	}
	fmt.Fprintf(g.app.Stdout, "%s (%s) may now Attach to this Node in Group %s\n", n.DisplayName, n.NodeID, alias)
	return nil
}

func runAttachRevoke(g *globals, name string) error {
	alias, err := g.resolveAlias()
	if err != nil {
		return err
	}
	id, changed, err := revokeAttach(g.paths(), alias, name)
	if err != nil {
		return err
	}
	names, err := rosterNames(g.paths(), alias)
	if err != nil {
		return err
	}
	if g.json {
		return g.emitJSON(attachGrantRow{NodeID: id.String(), DisplayName: names[id], Changed: &changed})
	}
	who := id.String()
	if names[id] != "" {
		who = fmt.Sprintf("%s (%s)", names[id], id)
	}
	if !changed {
		fmt.Fprintf(g.app.Stdout, "%s holds no Attach grant in Group %s\n", who, alias)
		return nil
	}
	fmt.Fprintf(g.app.Stdout, "%s may no longer Attach to this Node in Group %s\n", who, alias)
	return nil
}

func runAttachList(g *globals) error {
	alias, err := g.resolveAlias()
	if err != nil {
		return err
	}
	ids, err := attachgrant.List(g.paths(), alias)
	if err != nil {
		return exitOperational(err)
	}
	names, err := rosterNames(g.paths(), alias)
	if err != nil {
		return err
	}
	rows := make([]attachGrantRow, len(ids))
	for i, id := range ids {
		rows[i] = attachGrantRow{NodeID: id.String(), DisplayName: names[id]}
	}
	if g.json {
		return g.emitJSON(rows)
	}
	p := g.out()
	for _, r := range rows {
		fmt.Fprintf(g.app.Stdout, "%s  %s\n", p.primary(r.NodeID), r.DisplayName)
	}
	return nil
}

// attachLogRow is one Attach as log shows it.
type attachLogRow struct {
	NodeID string `json:"node_id"`
	// DisplayName is the Roster's for NodeID, none when Unverified: a
	// caller that never signed is not named as the Node it claimed.
	DisplayName string    `json:"display_name"`
	Unverified  bool      `json:"unverified,omitempty"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Reason      string    `json:"reason"`
}

func runAttachLog(g *globals) error {
	alias, err := g.resolveAlias()
	if err != nil {
		return err
	}
	entries, err := attach.ReadLog(g.paths().AttachLogFile(alias))
	if err != nil {
		return exitOperational(err)
	}
	names, err := rosterNames(g.paths(), alias)
	if err != nil {
		return err
	}
	rows := make([]attachLogRow, len(entries))
	for i, e := range entries {
		rows[i] = attachLogRow{NodeID: e.NodeID, Unverified: e.Unverified, Start: e.Start, End: e.End, Reason: e.Reason}
		if id, err := identity.ParseID(e.NodeID); err == nil && !e.Unverified {
			rows[i].DisplayName = names[id]
		}
	}
	if g.json {
		return emitJSONL(g, rows)
	}
	p := g.out()
	for _, r := range rows {
		name := r.DisplayName
		if r.Unverified {
			name = p.dim("(claimed, unverified)")
		}
		fmt.Fprintf(g.app.Stdout, "%s  %s  %s  %s  %s\n", p.primary(r.NodeID), name, p.dim(utc(r.Start)), p.dim(utc(r.End)), p.status(r.Reason))
	}
	return nil
}

// rosterNames is each Roster Node's display name in Group alias; none for
// a Group not yet formed.
func rosterNames(p nodedir.Paths, alias string) (map[identity.ID]string, error) {
	roster, _, err := loadRoster(p, alias)
	if err != nil {
		return nil, err
	}
	names := map[identity.ID]string{}
	for _, n := range roster.Nodes() {
		names[n.NodeID] = n.DisplayName
	}
	return names, nil
}
