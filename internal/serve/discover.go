package serve

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"defios.com/internal/group"
	"defios.com/internal/identity"
	groupv1 "defios.com/proto/group/v1"
)

const (
	identityFetchTimeout = 5 * time.Second
	identityMaxBytes     = 64 << 10
)

// servingHeader names, beside a Node's Identity, the Group its serve holds
// now, pending or valid, and is absent while it holds none. A Node shows
// the same Identity in each of its Groups, so the Identity alone cannot
// say whether the Node that answers is serving this one (ADR 0047).
const servingHeader = "Defios-Serving-Group"

// discovered is one tailnet peer whose Identity verified: the Roster view
// of it, the signed wire Identity a proposal carries, where it was, and
// the Group it serves, if it holds one.
type discovered struct {
	group.RosterNode
	identity *groupv1.Identity
	peer     Peer
	serving  group.ID
	holds    bool // serving is set
}

// in reports whether this is roster's Node, with the keys the Roster
// pinned, and serving roster's Group now.
func (d discovered) in(roster group.Roster) bool {
	n, ok := roster.Lookup(d.NodeID)
	return ok && sameKeys(n, d.RosterNode) && d.holds && d.serving == roster.GroupID()
}

// discover fetches the Identity of every reachable tailnet peer (§6.1) and
// keeps the Nodes that verify. Unreachable peers are skipped; an Identity
// whose Node ID is not derived from its auth public key is rejected and not
// listed (§11.3).
func (s *server) discover(ctx context.Context) ([]discovered, error) {
	return s.discoverPeers(ctx, s.opts.Logf, false)
}

// discoverPeers is discover reporting each peer that fails to logf, and
// with onlineOnly skipping the peers the control plane reports offline.
func (s *server) discoverPeers(ctx context.Context, logf func(string, ...any), onlineOnly bool) ([]discovered, error) {
	peers, err := s.opts.Tailnet.Peers(ctx)
	if err != nil {
		return nil, fmt.Errorf("serve: listing peers: %w", err)
	}
	client := s.opts.Tailnet.HTTPClient()

	var mu sync.Mutex
	var found []discovered
	var wg sync.WaitGroup
	for _, p := range peers {
		if onlineOnly && !p.Online {
			continue
		}
		wg.Add(1)
		go func(p Peer) {
			defer wg.Done()
			d, err := fetchIdentity(ctx, client, p)
			if err != nil {
				logf("serve: peer %s (%s): %v", p.Hostname, p.IP, err)
				return
			}
			mu.Lock()
			found = append(found, d)
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	slices.SortFunc(found, func(a, b discovered) int { return bytes.Compare(a.NodeID[:], b.NodeID[:]) })
	return found, nil
}

// locate discovers and indexes by Node ID. A Node answers on one machine
// per Group it has joined, so where several answer for one Node, the one
// prefer accepts is kept (ADR 0047).
func (s *server) locate(ctx context.Context, prefer func(discovered) bool) (map[identity.ID]discovered, error) {
	found, err := s.discover(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[identity.ID]discovered, len(found))
	for _, d := range found {
		if had, ok := byID[d.NodeID]; ok && (prefer(had) || !prefer(d)) {
			continue
		}
		byID[d.NodeID] = d
	}
	return byID, nil
}

// free: a proposal goes where the Node serves no Group yet.
func free(d discovered) bool { return !d.holds }

func fetchIdentity(ctx context.Context, client *http.Client, p Peer) (discovered, error) {
	ctx, cancel := context.WithTimeout(ctx, identityFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, formationURL(p, "/v1/identity"), nil)
	if err != nil {
		return discovered{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return discovered{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return discovered{}, fmt.Errorf("identity: %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, identityMaxBytes))
	if err != nil {
		return discovered{}, err
	}
	id := new(groupv1.Identity)
	if err := proto.Unmarshal(raw, id); err != nil {
		return discovered{}, fmt.Errorf("identity: %w", err)
	}
	n, err := group.VerifyIdentity(id)
	if err != nil {
		return discovered{}, err
	}
	d := discovered{RosterNode: n, identity: id, peer: p}
	if h := resp.Header.Get(servingHeader); h != "" {
		gid, err := group.ParseID(h)
		if err != nil {
			return discovered{}, fmt.Errorf("identity: %s: %w", servingHeader, err)
		}
		d.serving, d.holds = gid, true
	}
	return d, nil
}

// formationURL addresses path on p's formation port.
func formationURL(p Peer, path string) string {
	return "http://" + net.JoinHostPort(p.IP, strconv.Itoa(FormationPort)) + path
}
