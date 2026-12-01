package btcrpc

import (
	"context"
	"sync"

	"defios.com/internal/jsonrpc"
)

// Coins remembers the coins each scan found, by bitcoin network and
// address, so a later read need not scan again (ADR 0056). A remembered
// coin is used only once its endpoint says it is still unspent, so a stale
// one is dropped rather than spent; a coin received since the scan is
// missing until the next one. A nil *Coins remembers nothing: every read
// scans. It is safe for concurrent use.
type Coins struct {
	mu   sync.Mutex
	seen map[coinsKey]scanned
}

type coinsKey struct{ network, address string }

type scanned struct {
	coins  []Unspent
	height uint64
}

// Scan is e.Unspents, on network, remembered.
func (c *Coins) Scan(ctx context.Context, e Endpoint, network, address string) ([]Unspent, uint64, error) {
	coins, height, err := e.Unspents(ctx, address)
	if err != nil {
		return nil, 0, err
	}
	c.put(network, address, coins, height)
	return coins, height, nil
}

// Unspents are address's coins on network: those the last scan found that
// e says are still unspent, mempool included, with remembered set and the
// height of that scan; or, with none remembered, a fresh Scan's.
func (c *Coins) Unspents(ctx context.Context, e Endpoint, network, address string) (coins []Unspent, height uint64, remembered bool, err error) {
	s, ok := c.get(network, address)
	if !ok {
		coins, height, err = c.Scan(ctx, e, network, address)
		return coins, height, false, err
	}
	for _, u := range s.coins {
		unspent, err := e.Unspent(ctx, u.Txid, u.Vout)
		if err != nil {
			return nil, 0, false, err
		}
		if unspent {
			coins = append(coins, u)
		}
	}
	if len(coins) < len(s.coins) {
		c.put(network, address, coins, s.height)
	}
	return coins, s.height, true, nil
}

func (c *Coins) get(network, address string) (scanned, bool) {
	if c == nil {
		return scanned{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.seen[coinsKey{network, address}]
	return s, ok
}

func (c *Coins) put(network, address string, coins []Unspent, height uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[coinsKey]scanned{}
	}
	c.seen[coinsKey{network, address}] = scanned{coins: coins, height: height}
}

// Unspent reports whether output vout of txid is in e's UTXO set and not
// spent by a transaction in its mempool (gettxout). It reads one entry,
// with no scan.
func (e Endpoint) Unspent(ctx context.Context, txid string, vout uint32) (bool, error) {
	var out *struct{}
	if err := jsonrpc.Call(ctx, e.URL, "gettxout", []any{txid, vout, true}, &out); err != nil {
		return false, err
	}
	return out != nil, nil
}
