package btcrpc_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"defios.com/internal/btcrpc"
)

var (
	raw  = []byte{1, 2, 3}
	txid = [32]byte{0xab, 0x01}
	// the txid as Bitcoin Core writes it: hex in display order
	txidHex = hex.EncodeToString(txid[:])
)

// node is a fake Bitcoin Core JSON-RPC endpoint on mainnet; handler
// answers per method.
func node(t *testing.T, handler func(method string, params []any) (result any, rpcErr string)) string {
	t.Helper()
	return nodeOn(t, "main", handler)
}

// nodeOn is node on the chain getblockchaininfo names chain.
func nodeOn(t *testing.T, chain string, handler func(method string, params []any) (result any, rpcErr string)) string {
	t.Helper()
	inner := handler
	handler = func(method string, params []any) (any, string) {
		if method == "getblockchaininfo" {
			return map[string]any{"chain": chain, "blocks": 1}, ""
		}
		return inner(method, params)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params []any           `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		res, rpcErr := handler(req.Method, req.Params)
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != "" {
			resp["error"] = map[string]any{"code": -26, "message": rpcErr}
		} else {
			resp["result"] = res
		}
		json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestSendSubmitsTheTransactionAsHex(t *testing.T) {
	var got any
	url := node(t, func(m string, p []any) (any, string) {
		got = p[0]
		return txidHex, ""
	})
	known, err := btcrpc.Send(context.Background(), []string{url}, "mainnet", raw, txid)
	if err != nil || known {
		t.Fatalf("known=%v err=%v", known, err)
	}
	if got != "010203" {
		t.Errorf("sent %v", got)
	}
}

func TestSendRejectsAMismatchedTxid(t *testing.T) {
	url := node(t, func(string, []any) (any, string) { return strings.Repeat("00", 32), "" })
	if _, err := btcrpc.Send(context.Background(), []string{url}, "mainnet", raw, txid); err == nil {
		t.Fatal("a node returning another txid must be an error")
	}
}

// A node that already has the transaction, in its mempool or in a block,
// makes a repeat broadcast a success.
func TestSendIsIdempotent(t *testing.T) {
	inMempool := node(t, func(m string, p []any) (any, string) {
		if m == "sendrawtransaction" {
			return nil, "txn-already-in-mempool"
		}
		if m == "getrawtransaction" && p[0] == txidHex {
			return "010203", ""
		}
		return nil, "unexpected " + m
	})
	if known, err := btcrpc.Send(context.Background(), []string{inMempool}, "mainnet", raw, txid); err != nil || !known {
		t.Fatalf("mempool: known=%v err=%v", known, err)
	}
	// Mined, on a node with no txindex: getrawtransaction cannot find it.
	mined := node(t, func(m string, p []any) (any, string) {
		if m == "sendrawtransaction" {
			return nil, "Transaction already in block chain"
		}
		return nil, "No such mempool or blockchain transaction"
	})
	if known, err := btcrpc.Send(context.Background(), []string{mined}, "mainnet", raw, txid); err != nil || !known {
		t.Fatalf("mined: known=%v err=%v", known, err)
	}
}

func TestSendReportsRejectionAndFallsBackAcrossUrls(t *testing.T) {
	rejecting := node(t, func(m string, p []any) (any, string) {
		if m == "sendrawtransaction" {
			return nil, "bad-txns-inputs-missingorspent"
		}
		return nil, "No such mempool or blockchain transaction"
	})
	_, err := btcrpc.Send(context.Background(), []string{rejecting}, "mainnet", raw, txid)
	if err == nil || !strings.Contains(err.Error(), "bad-txns-inputs-missingorspent") {
		t.Fatalf("err = %v", err)
	}
	accepting := node(t, func(string, []any) (any, string) { return txidHex, "" })
	if known, err := btcrpc.Send(context.Background(), []string{"wss://x", rejecting, accepting}, "mainnet", raw, txid); err != nil || known {
		t.Fatalf("known=%v err=%v", known, err)
	}
	if _, err := btcrpc.Send(context.Background(), []string{"wss://x"}, "mainnet", raw, txid); err == nil {
		t.Fatal("no http url must be an error")
	}
}

// Send asks each node which chain it is on (getblockchaininfo's chain): a
// node on another is skipped with an error, and the next is tried.
func TestSendSkipsANodeOnAnotherChain(t *testing.T) {
	sent := 0
	accept := func(m string, _ []any) (any, string) {
		if m == "sendrawtransaction" {
			sent++
		}
		return txidHex, ""
	}
	testnet := nodeOn(t, "test", accept)
	if known, err := btcrpc.Send(context.Background(), []string{testnet, node(t, accept)}, "mainnet", raw, txid); err != nil || known || sent != 1 {
		t.Fatalf("known=%v err=%v sent=%d", known, err, sent)
	}
	_, err := btcrpc.Send(context.Background(), []string{testnet}, "mainnet", raw, txid)
	if err == nil || !strings.Contains(err.Error(), "test") || sent != 1 {
		t.Fatalf("err = %v, sent %d", err, sent)
	}
	for network, chain := range map[string]string{"testnet": "test", "signet": "signet", "regtest": "regtest"} {
		if _, err := btcrpc.Send(context.Background(), []string{nodeOn(t, chain, accept)}, network, raw, txid); err != nil {
			t.Errorf("%s on a %q node: %v", network, chain, err)
		}
	}
	if _, err := btcrpc.Send(context.Background(), []string{nodeOn(t, "testnet4", accept)}, "testnet", raw, txid); err != nil {
		t.Errorf("testnet on testnet4: %v", err)
	}
}

// Unspents scans the UTXO set for the address's descriptor and gives each
// output in it, its amount in satoshis exactly, and the height scanned at;
// an address that could close the descriptor is refused before any call.
func TestUnspentsScansTheUTXOSetForTheAddress(t *testing.T) {
	var params []any
	url := node(t, func(m string, p []any) (any, string) {
		if m != "scantxoutset" {
			t.Errorf("called %s", m)
		}
		params = p
		return json.RawMessage(`{"success":true,"height":870000,"total_amount":0.29000001,"unspents":[` +
			`{"txid":"` + strings.Repeat("AB", 32) + `","vout":1,"scriptPubKey":"0014751e76e8199196d454941c45d1b3a323f1433bd6","amount":0.29,"height":869000},` +
			`{"txid":"` + strings.Repeat("cd", 32) + `","vout":0,"scriptPubKey":"0014751e76e8199196d454941c45d1b3a323f1433bd6","amount":0.00000001,"height":869001}]}`), ""
	})
	var outs []btcrpc.Unspent
	var height uint64
	err := btcrpc.Use(context.Background(), []string{url}, "mainnet", func(e btcrpc.Endpoint) (err error) {
		outs, height, err = e.Unspents(context.Background(), "bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4")
		return err
	})
	if err != nil || height != 870000 || len(outs) != 2 ||
		outs[0].Txid != strings.Repeat("ab", 32) || outs[0].Vout != 1 || outs[0].AmountSats != 29000000 || len(outs[0].ScriptPubKey) != 22 || outs[1].AmountSats != 1 {
		t.Errorf("unspents %+v, %v", outs, err)
	}
	if descs, _ := params[1].([]any); params[0] != "start" || len(descs) != 1 || descs[0] != "addr(bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4)" {
		t.Errorf("params %v", params)
	}
	if _, _, err := (btcrpc.Endpoint{URL: url}).Unspents(context.Background(), "bc1q)#x"); err == nil {
		t.Error("an address with a ) must be refused")
	}
}

// FeeRate is estimatesmartfee's BTC per kvB in sat/vB, exactly; a node with
// too little data to estimate is an error saying so.
func TestFeeRateIsInSatPerVByte(t *testing.T) {
	answer := `{"feerate":0.00012345,"blocks":6}`
	url := node(t, func(m string, p []any) (any, string) {
		if m != "estimatesmartfee" || len(p) != 1 || p[0] != float64(6) {
			t.Errorf("called %s %v", m, p)
		}
		return json.RawMessage(answer), ""
	})
	rate, err := (btcrpc.Endpoint{URL: url}).FeeRate(context.Background(), 6)
	if err != nil || rate.FloatString(3) != "12.345" {
		t.Fatalf("rate %v, %v", rate, err)
	}
	answer = `{"errors":["Insufficient data or no feerate found"],"blocks":0}`
	if _, err := (btcrpc.Endpoint{URL: url}).FeeRate(context.Background(), 6); err == nil || !strings.Contains(err.Error(), "Insufficient data") {
		t.Fatalf("err = %v", err)
	}
}

// Coins remembers a scan's coins: a later read asks gettxout of each
// instead of scanning, and drops one spent since (mempool included); a
// nil Coins scans every time (ADR 0056).
func TestCoinsRemembersAScanAndDropsWhatIsSpentSince(t *testing.T) {
	const addr = "bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4"
	spent := strings.Repeat("cd", 32)
	var scans int
	var asked []any
	url := node(t, func(m string, p []any) (any, string) {
		switch m {
		case "scantxoutset":
			scans++
			return json.RawMessage(`{"success":true,"height":870000,"unspents":[` +
				`{"txid":"` + strings.Repeat("ab", 32) + `","vout":1,"scriptPubKey":"00","amount":0.29},` +
				`{"txid":"` + spent + `","vout":0,"scriptPubKey":"00","amount":0.01}]}`), ""
		case "gettxout":
			asked = append(asked, p...)
			if p[0] == spent {
				return nil, ""
			}
			return json.RawMessage(`{"confirmations":5}`), ""
		}
		t.Errorf("called %s", m)
		return nil, "no such method"
	})
	e := btcrpc.Endpoint{URL: url}
	ctx := context.Background()

	var none *btcrpc.Coins
	if _, _, remembered, err := none.Unspents(ctx, e, "mainnet", addr); err != nil || remembered || scans != 1 {
		t.Fatalf("nil Coins: remembered %v, %d scans, %v", remembered, scans, err)
	}

	var c btcrpc.Coins
	if _, _, remembered, err := c.Unspents(ctx, e, "mainnet", addr); err != nil || remembered || scans != 2 {
		t.Fatalf("first read: remembered %v, %d scans, %v", remembered, scans, err)
	}
	outs, height, remembered, err := c.Unspents(ctx, e, "mainnet", addr)
	if err != nil || !remembered || scans != 2 || height != 870000 || len(outs) != 1 || outs[0].Txid != strings.Repeat("ab", 32) {
		t.Fatalf("second read: %+v at %d, remembered %v, %d scans, %v", outs, height, remembered, scans, err)
	}
	if len(asked) != 6 || asked[1] != float64(1) || asked[2] != true {
		t.Errorf("gettxout params %v", asked)
	}
	// The spent coin is forgotten: the next read asks only of the other.
	asked = nil
	if _, _, _, err := c.Unspents(ctx, e, "mainnet", addr); err != nil || len(asked) != 3 {
		t.Errorf("third read asked %v, %v", asked, err)
	}
	// Another network's coins at the same address are not these.
	if _, _, remembered, _ := c.Unspents(ctx, e, "signet", addr); remembered {
		t.Error("remembered across networks")
	}
}
