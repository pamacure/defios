// Package attachgrant reads a Node's Attach grants (ADR 0050): for each of
// its Groups, the Node IDs of that Group's Roster it lets Attach to it.
//
// It only reads them. Only `defios attach grant|revoke` writes them, from
// internal/cli, which serve cannot import, so nothing a front end reaches,
// over an Attach or not, holds a way to write one.
package attachgrant

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"defios.com/internal/identity"
	"defios.com/internal/nodedir"
)

// File is attach-grants.json: the granted Node IDs, as hex.
type File struct {
	Nodes []string `json:"nodes"`
}

// List is the Node IDs granted in Group alias, sorted. A Group with no
// file grants none.
func List(p nodedir.Paths, alias string) ([]identity.ID, error) {
	path := p.AttachGrantsFile(alias)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("attachgrant: %s: %w", path, err)
	}
	ids := make([]identity.ID, 0, len(f.Nodes))
	for _, s := range f.Nodes {
		id, err := identity.ParseID(s)
		if err != nil {
			return nil, fmt.Errorf("attachgrant: %s: %w", path, err)
		}
		ids = append(ids, id)
	}
	SortIDs(ids)
	return slices.Compact(ids), nil
}

// Granted reports whether node holds an Attach grant in Group alias.
func Granted(p nodedir.Paths, alias string, node identity.ID) (bool, error) {
	ids, err := List(p, alias)
	return slices.Contains(ids, node), err
}

// Watcher tells a running serve when Group alias's grants change, so it can
// end an Attach whose grant was revoked.
type Watcher struct {
	p     nodedir.Paths
	alias string
	last  []identity.ID
}

// NewWatcher watches Group alias's grants as they now stand.
func NewWatcher(p nodedir.Paths, alias string) (*Watcher, error) {
	ids, err := List(p, alias)
	return &Watcher{p: p, alias: alias, last: ids}, err
}

// Changed rereads the grants and reports whether they differ from when it
// last looked, with what they now are. A file that does not read is an
// error, and the grants it last read stay as the ones to compare against.
func (w *Watcher) Changed() ([]identity.ID, bool, error) {
	ids, err := List(w.p, w.alias)
	if err != nil {
		return w.last, false, err
	}
	if slices.Equal(ids, w.last) {
		return ids, false, nil
	}
	w.last = ids
	return ids, true, nil
}

// SortIDs sorts ids as raw bytes, the order List gives.
func SortIDs(ids []identity.ID) {
	slices.SortFunc(ids, func(a, b identity.ID) int { return bytes.Compare(a[:], b[:]) })
}
