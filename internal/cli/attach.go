package cli

import (
	"fmt"

	"github.com/spf13/cobra"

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
	root.AddCommand(grant, revoke, list)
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
