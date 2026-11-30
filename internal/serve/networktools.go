package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"defios.com/internal/agent"
	"defios.com/internal/btcrpc"
	"defios.com/internal/config"
	"defios.com/internal/ethrpc"
	"defios.com/internal/network"
	"defios.com/internal/secret"
	"defios.com/internal/signreq"
	"defios.com/internal/solrpc"
)

// The network_ Tools' descriptions and input schemas (ADR 0051).
const (
	networkListDescription = "List your Node's Networks in force here, as JSON: each with its alias, type (bitcoin, ethereum or solana), chain, the curve its Keys sign with, " +
		"its identity (ethereum chain_id, bitcoin network, solana cluster and optional genesis_hash), an ethereum Network's confirmations (blocks deep a transaction must be to count as confirmed), " +
		`and its rpc_urls as written: a "$NAME" is a Secret holding the URL, never shown. ` +
		"Networks are your Node's own: another Node may call a chain by another alias, or lack it. In a Key's Conversation, these are that Conversation's own Networks over the Group's. Read-only."
	networkBalanceDescription = "Read the balance of this Conversation's Key in its chain's own coin, as JSON: BTC on Bitcoin, SOL on Solana, and on an Ethereum (EVM) Network its gas token, " +
		"ETH on Ethereum mainnet and most L2s but another coin on some chains. Give network, one of your Node's Networks by alias, or leave it out to read every Network of the Key's Network type. " +
		"Per Network: the Key's address, balance in the smallest unit (satoshi, lamport or wei) as a decimal string, amount in whole coins of 8, 9 or 18 decimals, " +
		"coin (BTC, SOL, or an EVM chain's gas token: ETH unless it is a well-known chain whose own is another, such as POL, BNB, AVAX or xDAI), and the endpoint read. " +
		"Bitcoin counts only confirmed unspent outputs, as of the block height given, and scans the node's whole UTXO set, which can take minutes; an endpoint that does not offer scantxoutset cannot read it. " +
		"Solana is as of the latest confirmed block, Ethereum the latest block. Tokens (ERC-20, SPL) are not read. " +
		"Reading every Network, one that fails gives its error in place of a balance. Read-only."
)

var (
	// networkListSchema is network_list's input: none.
	networkListSchema = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	// networkBalanceSchema is network_balance's input: network optional.
	networkBalanceSchema = json.RawMessage(`{"type":"object","properties":{` +
		`"network":{"type":"string","description":"One of your Node's Networks, by alias, of the Key's Network type; unset reads every one of that type."}},` +
		`"additionalProperties":false}`)
)

// networkTool is the network_ Tool name in conv, nil conv being
// Group-level talk, if name is one; network_fill is in agentTools.
func (s *server) networkTool(name string, conv []byte) (agent.Tool, bool) {
	switch name {
	case config.ToolNetworkList:
		return agent.Tool{Name: name, Description: networkListDescription, Schema: networkListSchema, Call: s.networkListTool(conv)}, true
	case config.ToolNetworkBalance:
		return agent.Tool{Name: name, Description: networkBalanceDescription, Schema: networkBalanceSchema, Call: s.networkBalanceTool(conv)}, true
	}
	return agent.Tool{}, false
}

// networkView is one Network as network_list gives it: its RPC URLs as
// written, a "$NAME" never resolved, which would show a Secret.
type networkView struct {
	Alias       string `json:"alias"`
	Type        string `json:"type"`
	Chain       string `json:"chain"`
	Curve       string `json:"curve"`
	ChainID     uint64 `json:"chain_id,omitempty"`
	Network     string `json:"network,omitempty"`
	Cluster     string `json:"cluster,omitempty"`
	GenesisHash string `json:"genesis_hash,omitempty"`
	// Confirmations is the ethereum depth in force.
	Confirmations uint64   `json:"confirmations,omitempty"`
	RPCURLs       []string `json:"rpc_urls"`
}

// networkListTool is network_list in conv: the Networks in force there,
// the Group's in Group-level talk, as they are when called.
func (s *server) networkListTool(conv []byte) func(context.Context, json.RawMessage) (string, error) {
	return func(_ context.Context, input json.RawMessage) (string, error) {
		dec := json.NewDecoder(bytes.NewReader(input))
		dec.DisallowUnknownFields()
		var in struct{}
		if len(bytes.TrimSpace(input)) > 0 && dec.Decode(&in) != nil {
			return "", errors.New("its input must be {}")
		}
		_, store, running := s.current()
		if !running {
			return "", ErrNoReplica
		}
		e, err := s.load(store, conv)
		if err != nil {
			return "", toolError(err)
		}
		nets, err := e.Networks()
		if err != nil {
			return "", toolError(err)
		}
		v := struct {
			Networks []networkView `json:"networks"`
		}{Networks: []networkView{}}
		for _, n := range nets {
			nv := networkView{Alias: n.Alias, Type: n.Type, Chain: n.Chain().String(), Curve: n.Curve(), ChainID: n.ChainID,
				Network: n.BitcoinNetwork, Cluster: n.Cluster, GenesisHash: n.GenesisHash, RPCURLs: n.RPCURLs}
			if n.Type == network.Ethereum {
				nv.Confirmations = n.Depth()
			}
			if nv.RPCURLs == nil {
				nv.RPCURLs = []string{}
			}
			v.Networks = append(v.Networks, nv)
		}
		return toolJSON(v)
	}
}

// NetworkBalance is a Key's balance on one Network, as network_balance
// and KeyBalance give it: Error in place of the balance when it could not
// be read.
type NetworkBalance struct {
	Network string `json:"network"`
	Chain   string `json:"chain"`
	Address string `json:"address"`
	// Balance is in Unit, the coin's smallest (satoshi, lamport or wei),
	// in decimal; Amount is in whole Coin.
	Balance string `json:"balance,omitempty"`
	Unit    string `json:"unit,omitempty"`
	Amount  string `json:"amount,omitempty"`
	Coin    string `json:"coin,omitempty"`
	// Height is the Bitcoin block the UTXO set was scanned at.
	Height   uint64 `json:"height,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	Error    string `json:"error,omitempty"`
}

// KeyBalances is a Key's balance on Networks of its Network type.
type KeyBalances struct {
	Key         string           `json:"key"`
	NetworkType string           `json:"network_type"`
	Balances    []NetworkBalance `json:"balances"`
}

// networkBalanceTool is network_balance in conv: its Key's balances, as
// keyBalances reads them.
func (s *server) networkBalanceTool(conv []byte) func(context.Context, json.RawMessage) (string, error) {
	return func(ctx context.Context, input json.RawMessage) (string, error) {
		var in struct {
			Network string `json:"network"`
		}
		dec := json.NewDecoder(bytes.NewReader(input))
		dec.DisallowUnknownFields()
		if len(bytes.TrimSpace(input)) > 0 && dec.Decode(&in) != nil {
			return "", errors.New(`its input must be {"network": "<optional Network alias>"}`)
		}
		v, err := s.keyBalances(ctx, conversationKey(conv), in.Network)
		if err != nil {
			return "", toolError(err)
		}
		return toolJSON(v)
	}
}

// keyBalances is the balance of the Key keyQuery names on alias, one of
// this Node's Networks of the Key's Network type in its Conversation, or
// with alias "" on each, read from the chain when called (ADR 0051).
// Reading each, one that fails carries its error; reading alias, its
// failure is the error.
func (s *server) keyBalances(ctx context.Context, keyQuery, alias string) (KeyBalances, error) {
	_, store, running := s.current()
	if !running {
		return KeyBalances{}, ErrNoReplica
	}
	k, _, e, err := s.keyConfig(store, keyQuery)
	if err != nil {
		return KeyBalances{}, err
	}
	nets, err := e.Networks()
	if err != nil {
		return KeyBalances{}, err
	}
	typ := e.KeyNetworkType(k.Curve)
	var read []network.Network
	var aliases []string
	for _, n := range nets {
		if n.Type == typ {
			aliases = append(aliases, n.Alias)
			if alias == "" || n.Alias == alias {
				read = append(read, n)
			}
		}
	}
	if len(read) == 0 {
		return KeyBalances{}, noBalanceNetwork(alias, typ, aliases, nets)
	}
	r := &secret.Resolver{Group: s.opts.Alias, Getenv: s.opts.Getenv, Vault: s.opts.Secrets}
	v := KeyBalances{Key: k.Ref(), NetworkType: typ}
	for _, n := range read {
		b, err := keyBalance(ctx, r, n, k.PublicKey)
		if err != nil && alias != "" {
			return KeyBalances{}, err
		}
		if err != nil {
			b.Error = err.Error()
		}
		v.Balances = append(v.Balances, b)
	}
	return v, nil
}

// noBalanceNetwork is why network_balance has no Network to read: the
// alias asked for is none of the Key's Network type typ, whose Networks
// are aliases, or there is none of that type.
func noBalanceNetwork(alias, typ string, aliases []string, nets []network.Network) error {
	if alias == "" {
		return fmt.Errorf("%w %s Network: this Key's Network type is %s; add one with network add", network.ErrNoChain, typ, typ)
	}
	for _, n := range nets {
		if n.Alias == alias {
			return fmt.Errorf("%w of this Key's Network type: %s is %s, but this Key's Network type is %s; its %s Networks are %s",
				network.ErrUnknown, alias, n.Type, typ, typ, strings.Join(aliases, ", "))
		}
	}
	return fmt.Errorf("%w: %q; this Key's %s Networks are %s", network.ErrUnknown, alias, typ, strings.Join(aliases, ", "))
}

// keyBalance is the balance of the Key of publicKey on n, read from n's
// endpoints through r. Its Network, chain and address are set even when
// the read fails.
func keyBalance(ctx context.Context, r *secret.Resolver, n network.Network, publicKey []byte) (NetworkBalance, error) {
	v := NetworkBalance{Network: n.Alias, Chain: n.Chain().String()}
	addrs, err := signreq.KeyAddresses(publicKey, n.Type, []network.Network{n})
	if err != nil {
		return v, err
	}
	v.Address = addrs[0].Address
	urls, err := rpcURLs(r, n)
	if err != nil {
		return v, err
	}
	var base *big.Int
	var decimals int
	switch n.Type {
	case network.Ethereum:
		v.Unit, v.Coin, decimals = "wei", gasToken(n.ChainID), 18
		err = ethrpc.Use(ctx, urls, n.ChainID, func(e ethrpc.Endpoint) error {
			b, err := e.Balance(ctx, v.Address)
			base, v.Endpoint = b, e.String()
			return err
		})
	case network.Solana:
		v.Unit, v.Coin, decimals = "lamport", "SOL", 9
		err = solrpc.Use(ctx, urls, n.GenesisHash, func(e solrpc.Endpoint) error {
			b, err := e.Balance(ctx, v.Address)
			base, v.Endpoint = new(big.Int).SetUint64(b), e.String()
			return err
		})
	case network.Bitcoin:
		v.Unit, v.Coin, decimals = "satoshi", "BTC", 8
		err = btcrpc.Use(ctx, urls, n.BitcoinNetwork, func(e btcrpc.Endpoint) error {
			b, height, err := e.Balance(ctx, v.Address)
			base, v.Height, v.Endpoint = new(big.Int).SetUint64(b), height, e.String()
			return err
		})
	default:
		err = fmt.Errorf("network %s: no balance for type %q", n.Alias, n.Type)
	}
	if err != nil {
		v.Unit, v.Coin, v.Height, v.Endpoint = "", "", 0, ""
		return v, fmt.Errorf("network %s: %w", n.Alias, err)
	}
	v.Balance, v.Amount = base.String(), wholeUnits(base, decimals)
	return v, nil
}

// otherGasTokens are the gas tokens of well-known EVM chains whose gas
// token is not ETH, by chain id.
var otherGasTokens = map[uint64]string{56: "BNB", 100: "xDAI", 137: "POL", 43114: "AVAX"}

// gasToken names the gas token of EVM chain chainID: ETH, the gas token
// of Ethereum and most chains like it, unless it is a well-known chain
// whose own is another.
func gasToken(chainID uint64) string {
	if t, ok := otherGasTokens[chainID]; ok {
		return t
	}
	return "ETH"
}

// wholeUnits is base smallest units as whole coins of decimals places, in
// decimal with no trailing zeros: 1500000000 lamports is "1.5".
func wholeUnits(base *big.Int, decimals int) string {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	whole, frac := new(big.Int).QuoRem(base, scale, new(big.Int))
	if frac.Sign() == 0 {
		return whole.String()
	}
	digits := frac.String()
	f := strings.TrimRight(strings.Repeat("0", decimals-len(digits))+digits, "0")
	return whole.String() + "." + f
}
