package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"defios.com/internal/key"
	"defios.com/internal/keyalias"
	"defios.com/internal/node"
	"defios.com/internal/signreq"
)

func keyCommand(g *globals) *cobra.Command {
	var pass passphraseSource
	root := &cobra.Command{
		Use:   "key",
		Short: "List, inspect and name minted Keys",
		Long:  `Share presence is read from a running serve, which holds the unlocked Vault, or by opening the Vault with DEFIOS_PASSPHRASE or --passphrase-file. key does not prompt. Without either, share is no.`,
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List minted Keys: curve:hex, t, n, share present?",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runKeyList(cmd.Context(), g, pass) },
	}
	inspect := &cobra.Command{
		Use:   "inspect <key>",
		Short: "Show one Key: canonical hex, Conversation ID, minting Session, t, n, share",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runKeyInspect(cmd.Context(), g, pass, args[0])
		},
	}
	var clearAlias bool
	alias := &cobra.Command{
		Use:   "alias <key> <alias>",
		Short: "Set or rename a Key's alias, or remove it with --clear",
		Long:  `A Key alias is this Node's own label for a Key, kept as alias in the Key's Conversation config.toml: 1 to 63 characters, compared case-insensitively, unique in the Group on this Node. <key> is curve:hex, the Conversation ID or the alias. This needs no serve, but a running serve is asked whether the alias is waiting on a mint.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if clearAlias {
				return cobra.ExactArgs(1)(cmd, args)
			}
			return cobra.ExactArgs(2)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if clearAlias {
				return runKeyAlias(cmd.Context(), g, args[0], "", true)
			}
			return runKeyAlias(cmd.Context(), g, args[0], args[1], false)
		},
	}
	var balanceNetwork string
	balance := &cobra.Command{
		Use:   "balance <key>",
		Short: "Read a Key's balance on its Networks: BTC, SOL or an EVM chain's gas token",
		Long: `Reads the Key's balance from the chain on each of this Node's Networks of the Key's Network type,
or on the one --network names, through the Network's own endpoints, each checked to serve its chain first.
<key> is curve:hex, the Conversation ID or the alias. It needs the Group served, and writes nothing.

  ethereum  eth_getBalance at the latest block, in wei; ETH, or the gas token of a well-known chain whose own is another.
  solana    getBalance at the confirmed commitment, in lamports.
  bitcoin   scantxoutset over the Key's address: confirmed outputs only. It scans the node's whole
            UTXO set, which takes minutes on mainnet, and a hosted endpoint may not offer it.

Tokens (ERC-20, SPL) are not read. Reading every Network, one that fails prints its error and the
others still print; reading the one --network names, its failure is the command's.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runKeyBalance(cmd.Context(), g, args[0], balanceNetwork)
		},
	}
	balance.Flags().StringVar(&balanceNetwork, "network", "", "read only this Network, by alias")
	alias.Flags().BoolVar(&clearAlias, "clear", false, "remove the Key's alias")
	bindWriteGroupFlag(g, alias)
	pass.bind(list)
	pass.bind(inspect)
	bindGroupFlag(g, list)
	bindGroupFlag(g, inspect)
	root.AddCommand(list, inspect, alias, balance)
	return root
}

type keyView struct {
	Key string `json:"key"`
	// Alias is this Node's label for the Key; Key stays curve:hex (ADR 0033).
	Alias          string `json:"alias,omitempty"`
	Curve          string `json:"curve"`
	PublicKey      string `json:"public_key"`
	ConversationID string `json:"conversation_id"`
	// Workspace is its Conversation's Workspace name, as a Job's target
	// names it.
	Workspace string `json:"workspace"`
	SessionID string `json:"session_id"`
	T         int    `json:"t"`
	N         int    `json:"n"`
	Share     bool   `json:"share"`
	// NetworkType is what this Node uses the Key for (ADR 0044): an ECDSA
	// Key with none set is for Ethereum (ADR 0046).
	NetworkType string `json:"network_type"`
	// Addresses are where the Key funds and spends: its address on each
	// of its Conversation's Networks of its Network type, as key_address
	// gives them, or with none its type's own address, with no network.
	Addresses []signreq.NetworkAddress `json:"addresses"`
}

func runKeyList(ctx context.Context, g *globals, pass passphraseSource) error {
	h, alias, err := openGroup(g)
	if err != nil {
		return err
	}
	keys, err := h.Keys(ctx, alias, pass.from(g))
	if err != nil {
		return talkError(err)
	}
	views := make([]keyView, len(keys))
	for i, k := range keys {
		views[i] = viewOf(g, k)
	}
	if g.json {
		return g.emitJSON(views)
	}
	p := g.out()
	for _, v := range views {
		fmt.Fprintf(g.app.Stdout, "%s  t=%d n=%d  share=%s\n", v.shownAs(p), v.T, v.N, yesNo(v.Share))
	}
	return nil
}

func runKeyInspect(ctx context.Context, g *globals, pass passphraseSource, query string) error {
	h, alias, err := openGroup(g)
	if err != nil {
		return err
	}
	k, err := h.InspectKey(ctx, alias, query, pass.from(g))
	if err != nil {
		return keyLookupError(err)
	}
	v := viewOf(g, k)
	if g.json {
		return g.emitJSON(v)
	}
	fmt.Fprintf(g.app.Stdout, "key %s\npublic_key %s\nconversation %s\nworkspace %s\nsession %s\ncurve %s\nnetwork_type %s\nt %d\nn %d\nshare %s\n",
		v.shownAs(g.out()), v.PublicKey, v.ConversationID, v.Workspace, v.SessionID, v.Curve, v.NetworkType, v.T, v.N, yesNo(v.Share))
	for _, a := range v.Addresses {
		if a.Network == "" {
			fmt.Fprintf(g.app.Stdout, "address %s\n", a.Address) // no Network of its type
		} else {
			fmt.Fprintf(g.app.Stdout, "address %s %s\n", a.Network, a.Address)
		}
	}
	return nil
}

// from is the passphrase given by DEFIOS_PASSPHRASE or --passphrase-file,
// read only if the library needs it; key never prompts.
func (s passphraseSource) from(g *globals) node.Passphrase {
	return func() (string, bool, error) { return s.provided(g) }
}

// runKeyAlias sets, renames or clears the alias of the Key query names. It
// needs no serve: the alias is this Node's alone (ADR 0033).
func runKeyAlias(ctx context.Context, g *globals, query, alias string, remove bool) error {
	if !remove {
		var err error
		if alias, err = keyalias.Normalize(alias); err != nil {
			return exitUsagef("%w", err)
		}
	}
	h, groupAlias, err := openGroup(g)
	if err != nil {
		return err
	}
	k, err := h.SetKeyAlias(ctx, groupAlias, query, alias)
	var taken *node.KeyAliasTakenError
	switch {
	case errors.As(err, &taken):
		return exitUsagef("%v", err)
	case err != nil:
		return keyLookupError(err)
	}
	v := keyView{Key: k.Key, Alias: k.Alias}
	if g.json {
		return g.emitJSON(struct {
			Key   string `json:"key"`
			Alias string `json:"alias,omitempty"`
		}{v.Key, v.Alias})
	}
	fmt.Fprintln(g.app.Stdout, v.shownAs(palette{})) // a mutating verb's confirmation stays plain
	return nil
}

// keyLookupError gives a failed Key lookup its exit code: an ambiguous
// query is usage; the rest as talkError has it.
func keyLookupError(err error) error {
	if errors.Is(err, key.ErrAmbiguous) {
		return exitUsagef("%w", err)
	}
	return talkError(err)
}

// shownAs is how text output names the Key: its alias with curve:hex beside it,
// for an alias is local and easily edited and must not hide which Key this is
// (ADR 0033).
func (v keyView) shownAs(p palette) string {
	if v.Alias == "" {
		return p.primary(v.Key)
	}
	return p.primary(v.Alias) + "  " + v.Key
}

// viewOf is k as key prints it, warning when its config.toml did not read,
// or its addresses could not be made:
// naming a Key by curve:hex reads no Workspace, so listing one must not
// fail on one (ADR 0033).
func viewOf(g *globals, k node.Key) keyView {
	warn := func(err error) {
		fmt.Fprintf(g.app.Stderr, "%s %v\n", paletteFor(g.app.Stderr, g.app.Getenv).caution("warning:"), err)
	}
	if k.AliasErr != nil {
		warn(k.AliasErr)
	}
	if k.AddressesErr != nil && k.AddressesErr != k.AliasErr {
		warn(k.AddressesErr)
	}
	return keyView{
		Key: k.Key, Alias: k.Alias, Curve: k.Curve, PublicKey: k.PublicKey,
		ConversationID: k.ConversationID, Workspace: k.Workspace, SessionID: k.SessionID,
		T: k.T, N: k.N, Share: k.Share, NetworkType: k.NetworkType, Addresses: k.Addresses,
	}
}

// runKeyBalance prints the balance of the Key query names on alias, or on
// each of its Networks of its type with alias "", read by the serving
// process (ADR 0051).
func runKeyBalance(ctx context.Context, g *globals, query, alias string) error {
	h, err := openNode(g)
	if err != nil {
		return err
	}
	v, err := h.KeyBalance(ctx, node.ServedGroup, query, alias)
	if err != nil {
		return signError(err)
	}
	failed := slices.ContainsFunc(v.Balances, func(b node.NetworkBalance) bool { return b.Error != "" })
	if g.json {
		if err := g.emitJSON(v); err != nil || !failed {
			return err
		}
		return exitOperational(errors.New("some balances could not be read"))
	}
	p := g.out()
	for _, b := range v.Balances {
		if b.Error != "" {
			fmt.Fprintf(g.app.Stdout, "%s  %s  %s  error: %s\n", p.primary(b.Network), b.Chain, b.Address, b.Error)
			continue
		}
		amount := b.Amount
		if b.Coin != "" {
			amount += " " + b.Coin
		}
		at := ""
		if b.Height != 0 {
			at = fmt.Sprintf("  at block %d", b.Height)
		}
		fmt.Fprintf(g.app.Stdout, "%s  %s  %s  %s (%s %s)%s\n", p.primary(b.Network), b.Chain, b.Address, amount, b.Balance, b.Unit, at)
	}
	if failed {
		return exitOperational(errors.New("some balances could not be read"))
	}
	return nil
}
