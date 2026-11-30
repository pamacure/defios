package serve

import (
	"context"
	"net/http"
)

type keyBalanceRequest struct {
	Key     string `json:"key"`
	Network string `json:"network,omitempty"`
}

func (s *server) balanceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/key/balance", func(w http.ResponseWriter, r *http.Request) {
		var req keyBalanceRequest
		if !s.readLocal(w, r, &req) {
			return
		}
		v, err := s.keyBalances(r.Context(), req.Key, req.Network)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, v)
	})
}

// KeyBalance is the balance of the Key keyQuery names on its Network
// alias, or on each of its Network type with alias "", read from the
// chain (ADR 0051). A Bitcoin read scans the UTXO set and can take
// minutes, so only ctx bounds it.
func (c Client) KeyBalance(ctx context.Context, keyQuery, alias string) (KeyBalances, error) {
	var v KeyBalances
	err := c.doUntimed(ctx, "/v1/key/balance", keyBalanceRequest{Key: keyQuery, Network: alias}, &v)
	return v, err
}

// KeyBalance is Client.KeyBalance in this process.
func (r *Running) KeyBalance(ctx context.Context, keyQuery, alias string) (KeyBalances, error) {
	if err := r.tailnet(); err != nil {
		return KeyBalances{}, err
	}
	return r.s.keyBalances(ctx, keyQuery, alias)
}
