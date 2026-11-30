package shell

import "defios.com/internal/node"

// KeyBalanceView is the balance at each of a Key's addresses on a Network,
// read from the chains, or the Problem that stopped the read.
type KeyBalanceView struct {
	Balances []AddressBalance
	Problem  *Problem
}

// AddressBalance is the Key's balance on Network: Amount of Coin ("" when
// this device does not know an Ethereum chain's gas token), or the Error
// that Network's read gave.
type AddressBalance struct {
	Network, Address, Amount, Coin, Error string
}

// KeyBalance reads the balance of the Key of Conversation conv on each of
// its Networks of its Network type. A Bitcoin read scans the node's UTXO
// set and can take minutes. It writes nothing.
func (s *Shell) KeyBalance(conv string) KeyBalanceView { return s.talk.keyBalance(conv) }

func (t *talk) keyBalance(conv string) KeyBalanceView {
	a, ok := t.now()
	if !ok {
		return KeyBalanceView{Problem: problemOf(node.ErrNotServed)}
	}
	v, err := a.n.KeyBalance(t.ctx, a.group, conv, "")
	if err != nil {
		return KeyBalanceView{Problem: problemOf(err)}
	}
	out := KeyBalanceView{Balances: []AddressBalance{}}
	for _, b := range v.Balances {
		out.Balances = append(out.Balances, AddressBalance{Network: b.Network, Address: b.Address, Amount: b.Amount, Coin: b.Coin, Error: b.Error})
	}
	return out
}
