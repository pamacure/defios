package signreq

import "testing"

// An EVM balance is in ETH unless its chain is a well-known one whose gas
// token is another: an unknown chain reads as ETH, not as a bare number.
func TestGasTokenIsETHUnlessAWellKnownChainsIsAnother(t *testing.T) {
	for id, want := range map[uint64]string{1: "ETH", 8453: "ETH", 11155111: "ETH", 999999: "ETH", 137: "POL", 56: "BNB", 43114: "AVAX", 100: "xDAI"} {
		if got := GasToken(id); got != want {
			t.Errorf("chain %d: %s, want %s", id, got, want)
		}
	}
}
