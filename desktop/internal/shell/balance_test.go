package shell_test

import "testing"

// The About panel reads the Key's balance on each of its Networks from
// the Node, by Network, to show under each address.
func TestKeyBalanceReadsTheKeysBalanceOnEachNetwork(t *testing.T) {
	r := newRig(t, "alpha")
	s, k := keyServed(t, r)
	v := s.KeyBalance(k.ConversationID)
	if v.Problem != nil || len(v.Balances) != 1 {
		t.Fatalf("balance: %+v", v)
	}
	if b := v.Balances[0]; b.Network != "eth" || b.Amount != "1.5" || b.Coin != "ETH" || b.Error != "" {
		t.Errorf("balance on eth: %+v", b)
	}
}
