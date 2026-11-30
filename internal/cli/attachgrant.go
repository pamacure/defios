package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"defios.com/internal/attachgrant"
	"defios.com/internal/group"
	"defios.com/internal/identity"
	"defios.com/internal/nodedir"
)

// The writers of Attach grants live here, in internal/cli, and nowhere
// else (ADR 0050). serve cannot import this package, since this package
// imports serve, so neither a front end nor an Attach nor a Tool holds a
// way to grant. attachgrant only reads.

// grantAttach lets the Node name names, a Node ID or a display name on
// Group alias's Roster, Attach to this Node in that Group. It returns that
// Roster Node, and whether the grants changed: granting one already
// granted changes nothing. A Node not on the Roster, this Node itself and
// a Group with no Roster yet are refused with a usage exit.
func grantAttach(p nodedir.Paths, alias, name string) (group.RosterNode, bool, error) {
	roster, formed, err := loadRoster(p, alias)
	if err != nil {
		return group.RosterNode{}, false, err
	}
	if !formed {
		return group.RosterNode{}, false, exitUsagef("Group %s has no Roster yet", alias)
	}
	n, err := resolveRosterNode(roster, alias, name)
	if err != nil {
		return group.RosterNode{}, false, err
	}
	self, err := identity.ReadFile(p.IdentityFile())
	if err != nil {
		return n, false, exitOperational(err)
	}
	if n.NodeID == self.NodeID {
		return n, false, exitUsagef("%s is this Node; a Node does not Attach to itself", name)
	}
	ids, err := attachgrant.List(p, alias)
	if err != nil {
		return n, false, exitOperational(err)
	}
	if slices.Contains(ids, n.NodeID) {
		return n, false, nil
	}
	ids = append(ids, n.NodeID)
	attachgrant.SortIDs(ids)
	return n, true, writeAttachGrants(p.AttachGrantsFile(alias), ids)
}

// revokeAttach takes back the Attach grant in Group alias of the Node name
// names, and returns its ID and whether the grants changed: revoking one
// not granted changes nothing. A Node ID needs no Roster, so a grant can
// be revoked whatever the Roster says; a display name is looked up on it.
func revokeAttach(p nodedir.Paths, alias, name string) (identity.ID, bool, error) {
	id, err := identity.ParseID(name)
	if err != nil {
		roster, _, err := loadRoster(p, alias)
		if err != nil {
			return identity.ID{}, false, err
		}
		n, err := resolveRosterNode(roster, alias, name)
		if err != nil {
			return identity.ID{}, false, err
		}
		id = n.NodeID
	}
	ids, err := attachgrant.List(p, alias)
	if err != nil {
		return id, false, exitOperational(err)
	}
	if !slices.Contains(ids, id) {
		return id, false, nil
	}
	ids = slices.DeleteFunc(ids, func(x identity.ID) bool { return x == id })
	return id, true, writeAttachGrants(p.AttachGrantsFile(alias), ids)
}

// loadRoster is Group alias's Roster, and whether the Group is formed: one
// with no Record yet has an empty Roster.
func loadRoster(p nodedir.Paths, alias string) (group.Roster, bool, error) {
	rec, err := group.LoadAlias(p.GroupsDir(), alias)
	if errors.Is(err, group.ErrNoGroup) {
		return group.Roster{}, false, nil
	} else if err != nil {
		return group.Roster{}, false, exitOperational(err)
	}
	return rec.Roster(), true, nil
}

// resolveRosterNode is the Roster Node name names: a Node ID, else the one
// Node with that display name.
func resolveRosterNode(roster group.Roster, alias, name string) (group.RosterNode, error) {
	if id, err := identity.ParseID(name); err == nil {
		if n, ok := roster.Lookup(id); ok {
			return n, nil
		}
		return group.RosterNode{}, exitUsagef("Node %s is not on Group %s's Roster", name, alias)
	}
	var found []group.RosterNode
	for _, n := range roster.Nodes() {
		if n.DisplayName == name {
			found = append(found, n)
		}
	}
	switch len(found) {
	case 0:
		return group.RosterNode{}, exitUsagef("no Node on Group %s's Roster is named %q", alias, name)
	case 1:
		return found[0], nil
	}
	return group.RosterNode{}, exitUsagef("%d Nodes on Group %s's Roster are named %q; give the Node ID", len(found), alias, name)
}

// writeAttachGrants replaces path with ids through a synced temp file and
// a rename, so no reader, a Backup or serve among them, sees half a file.
func writeAttachGrants(path string, ids []identity.ID) error {
	f := attachgrant.File{Nodes: make([]string, len(ids))}
	for i, id := range ids {
		f.Nodes[i] = id.String()
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return exitOperational(err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return exitOperational(err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return exitOperational(err)
	}
	if _, err = tmp.Write(append(raw, '\n')); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return exitOperational(err)
	}
	return nil
}
