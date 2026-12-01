package chainfill_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"defios.com/internal/btcrpc"
	"defios.com/internal/chainfill"
	"defios.com/internal/key"
	"defios.com/internal/network"
	"defios.com/internal/signreq"
)

// coldKey is another of the Group's Keys, used for Bitcoin: 2G.
var coldKey = key.Key{Curve: "ecdsa", PublicKey: mustHex("02c6047f9441ed7d6d3045406e95c07cd85c778e4b8cef3ca7abac09b95c709ee5")}

// btcBook names the sending Key hot and coldKey cold, both for Bitcoin.
var btcBook = &signreq.Book{Sender: ethKey, Keys: []signreq.BookKey{
	{Key: ethKey, Alias: "hot", Workspace: "ws-hot", NetworkType: network.Bitcoin},
	{Key: coldKey, Alias: "cold", Workspace: "ws-cold", NetworkType: network.Bitcoin},
}}

// btcNode is a fake Bitcoin Core endpoint on mainnet whose UTXO set holds
// coins (BTC amounts as it writes them) at the address scanned, paying
// ethKey's script, and whose fee estimate is estimate (BTC per kvB), or
// none for "".
func btcNode(t *testing.T, estimate string, coins ...string) (string, *[]call) {
	script := hex.EncodeToString(signreq.P2WPKHScript(ethKey.PublicKey))
	return rpc(t, func(m string, p []any) (any, string) {
		switch m {
		case "getblockchaininfo":
			return map[string]any{"chain": "main"}, ""
		case "scantxoutset":
			var unspents []json.RawMessage
			for i, c := range coins {
				unspents = append(unspents, json.RawMessage(`{"txid":"`+strings.Repeat(string(rune('a'+i)), 64)+`","vout":`+string(rune('0'+i))+`,"scriptPubKey":"`+script+`","amount":`+c+`,"height":800000}`))
			}
			raw, _ := json.Marshal(map[string]any{"success": true, "height": 870000, "unspents": unspents})
			return json.RawMessage(raw), ""
		case "estimatesmartfee":
			if estimate == "" {
				return json.RawMessage(`{"errors":["Insufficient data or no feerate found"],"blocks":0}`), ""
			}
			return json.RawMessage(`{"feerate":` + estimate + `,"blocks":6}`), ""
		}
		t.Errorf("called %s", m)
		return nil, "no such method"
	})
}

func btcAddr(t *testing.T, k key.Key) string {
	a, err := signreq.BitcoinAddress("mainnet", k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// A payment to another Key by its alias, in BTC, is completed from the
// Key's own coins, largest first, with change back to the Key at the
// estimated fee rate; what is filled is a request the Key can sign, and
// its lines name both Keys and give the fee rate (ADR 0054).
func TestABitcoinPaymentIsFilledFromTheKeysCoins(t *testing.T) {
	url, calls := btcNode(t, "0.0001", "0.005", "0.02", "0.0001") // 10 sat/vB
	in := txs(t, `[{"network":"btc","bitcoin":{"outputs":[{"to":{"key":"cold"},"amount":"0.01"}]}}]`)
	res, err := chainfill.Fill(context.Background(), ethKey, nets, in, at(url), btcBook, nil)
	if err != nil {
		t.Fatal(err)
	}
	var intent struct {
		Network string `json:"network"`
		Inputs  []struct {
			Txid       string `json:"txid"`
			AmountSats string `json:"amountSats"`
		} `json:"inputs"`
		Outputs []struct {
			Address    string `json:"address"`
			AmountSats string `json:"amountSats"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(res.Transactions[0].Bitcoin, &intent); err != nil {
		t.Fatal(err)
	}
	// One input of 2000000 sats pays 1000000 and a fee of 141 vB × 10.
	if intent.Network != "mainnet" || len(intent.Inputs) != 1 || intent.Inputs[0].AmountSats != "2000000" || intent.Inputs[0].Txid != strings.Repeat("b", 64) ||
		len(intent.Outputs) != 2 || intent.Outputs[0].Address != btcAddr(t, coldKey) || intent.Outputs[0].AmountSats != "1000000" ||
		intent.Outputs[1].Address != btcAddr(t, ethKey) || intent.Outputs[1].AmountSats != "998590" {
		t.Fatalf("filled %s", res.Transactions[0].Bitcoin)
	}
	n := res.Notes[0]
	if strings.Join(n.Filled, ",") != "network,inputs,change" || n.Endpoint == "" {
		t.Errorf("note %+v", n)
	}
	lines := strings.Join(n.Lines, "\n")
	for _, want := range []string{
		"output 0 " + btcAddr(t, coldKey) + " (Key cold) 1000000 sats (0.01 BTC)",
		"output 1 " + btcAddr(t, ethKey) + " (Key hot) 998590 sats (0.0099859 BTC)",
		"fee 1410 sats (0.0000141 BTC), about 10.0 sat/vB at an estimated 141 vB",
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("lines lack %q:\n%s", want, lines)
		}
	}
	req, err := signreq.Build(signreq.Spec{Reason: "r", Transactions: res.Transactions}, nets, btcBook)
	if err != nil {
		t.Fatal(err)
	}
	if err := signreq.Validate(req, ethKey); err != nil {
		t.Fatalf("the filled request is not valid: %v", err)
	}
	if len(*calls) != 3 { // the chain check, the scan and the estimate
		t.Errorf("calls %+v", *calls)
	}
}

// A fee rate given is used and nothing is estimated; two transactions do
// not spend the same coin; change too small to be worth an output goes to
// the fee.
func TestBitcoinCoinsAreSpentOnceAndChangeIsNeverDust(t *testing.T) {
	url, calls := btcNode(t, "", "0.0002", "0.0001")
	to := btcAddr(t, coldKey)
	in := txs(t, `[{"network":"btc","bitcoin":{"feeRate":"2","outputs":[{"to":"`+to+`","amountSats":"19500"}]}},`+
		`{"network":"btc","bitcoin":{"feeRate":"1","outputs":[{"to":"`+to+`","amount":"0.00005"}]}}]`)
	res, err := chainfill.Fill(context.Background(), ethKey, nets, in, at(url), btcBook, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range *calls {
		if c.Method == "estimatesmartfee" {
			t.Error("estimated with a fee rate given")
		}
	}
	first, second := string(res.Transactions[0].Bitcoin), string(res.Transactions[1].Bitcoin)
	// The first spends the 20000-sat coin: 500 sats over is less than change
	// would cost plus dust, so it is the fee. The second spends the other.
	if !strings.Contains(first, strings.Repeat("a", 64)) || strings.Contains(first, strings.Repeat("b", 64)) || strings.Count(first, `"address"`) != 1 {
		t.Errorf("first %s", first)
	}
	if !strings.Contains(second, strings.Repeat("b", 64)) || strings.Contains(second, strings.Repeat("a", 64)) || strings.Count(second, `"address"`) != 2 {
		t.Errorf("second %s", second)
	}
	if !strings.Contains(strings.Join(res.Notes[0].Lines, "\n"), "fee 500 sats") {
		t.Errorf("lines %v", res.Notes[0].Lines)
	}
}

// What cannot be filled says why, and what to give.
func TestABitcoinFillThatCannotBeDoneSaysWhy(t *testing.T) {
	to := btcAddr(t, coldKey)
	for name, c := range map[string]struct {
		estimate, in, want string
	}{
		"short":       {"0.00001", `{"outputs":[{"to":"` + to + `","amount":"1"}]}`, "short of the 100000000 sats"},
		"no estimate": {"", `{"outputs":[{"to":"` + to + `","amount":"0.001"}]}`, "give feeRate"},
		"too high":    {"0.02", `{"outputs":[{"to":"` + to + `","amount":"0.001"}]}`, "above 1000: give feeRate"},
		"no outputs":  {"0.0001", `{}`, "give the outputs"},
		"bad rate":    {"0.0001", `{"feeRate":5,"outputs":[{"to":"` + to + `","amount":"0.001"}]}`, "feeRate must be a string"},
		"rate cap":    {"0.0001", `{"feeRate":"1001","outputs":[{"to":"` + to + `","amount":"0.001"}]}`, "outside 1 to 1000"},
		"other net":   {"0.0001", `{"outputs":[{"to":"tb1qw508d6qejxtdg4y5r3zarvary0c5xdqv9l8g","amount":"0.001"}]}`, "output 0"},
		"inputs+rate": {"0.0001", `{"feeRate":"2","inputs":[{"txid":"` + strings.Repeat("a", 64) + `","vout":0,"amountSats":"1","scriptPubkey":"AA=="}],"outputs":[{"to":"` + to + `","amountSats":"1"}]}`, "with inputs given"},
	} {
		url, _ := btcNode(t, c.estimate, "0.01")
		_, err := chainfill.Fill(context.Background(), ethKey, nets, txs(t, `[{"network":"btc","bitcoin":`+c.in+`}]`), at(url), btcBook, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want an error saying %q", name, err, c.want)
		}
	}
	// Inputs given are the caller's: only the network is filled.
	url, calls := btcNode(t, "0.0001")
	res, err := chainfill.Fill(context.Background(), ethKey, nets, txs(t, `[{"network":"btc","bitcoin":{"inputs":[{"txid":"`+strings.Repeat("a", 64)+
		`","vout":0,"amountSats":"5000","scriptPubkey":"AA=="}],"outputs":[{"to":"`+to+`","amountSats":"4000"}]}}]`), at(url), btcBook, nil)
	if err != nil || strings.Join(res.Notes[0].Filled, ",") != "network" || len(*calls) != 0 {
		t.Errorf("inputs given: %+v, %v, calls %v", res, err, *calls)
	}
}

// A fill pays from the coins an earlier scan found, asking gettxout of
// each rather than scanning again; when those still unspent cannot pay,
// it scans afresh and pays from what it finds (ADR 0056).
func TestABitcoinFillPaysFromRememberedCoinsAndScansWhenTheyFallShort(t *testing.T) {
	script := hex.EncodeToString(signreq.P2WPKHScript(ethKey.PublicKey))
	coin := func(txid string, btc string) json.RawMessage {
		return json.RawMessage(`{"txid":"` + txid + `","vout":0,"scriptPubKey":"` + script + `","amount":` + btc + `}`)
	}
	old, fresh := strings.Repeat("a", 64), strings.Repeat("b", 64)
	utxos := []json.RawMessage{coin(old, "0.02")}
	spent := map[string]bool{}
	url, calls := rpc(t, func(m string, p []any) (any, string) {
		switch m {
		case "getblockchaininfo":
			return map[string]any{"chain": "main"}, ""
		case "scantxoutset":
			raw, _ := json.Marshal(map[string]any{"success": true, "height": 870000, "unspents": utxos})
			return json.RawMessage(raw), ""
		case "gettxout":
			if spent[p[0].(string)] {
				return nil, ""
			}
			return json.RawMessage(`{"confirmations":3}`), ""
		}
		t.Errorf("called %s", m)
		return nil, "no such method"
	})
	in := `[{"network":"btc","bitcoin":{"feeRate":"1","outputs":[{"to":{"key":"cold"},"amount":"0.01"}]}}]`
	var coins btcrpc.Coins
	fill := func() string {
		t.Helper()
		*calls = nil
		res, err := chainfill.Fill(context.Background(), ethKey, nets, txs(t, in), at(url), btcBook, &coins)
		if err != nil {
			t.Fatal(err)
		}
		return string(res.Transactions[0].Bitcoin)
	}

	if got := fill(); !strings.Contains(got, old) || !slices.Contains(methods(*calls), "scantxoutset") {
		t.Fatalf("first fill %s, calls %v", got, methods(*calls))
	}
	if got := fill(); !strings.Contains(got, old) || strings.Join(methods(*calls), ",") != "getblockchaininfo,gettxout" {
		t.Fatalf("second fill %s, calls %v", got, methods(*calls))
	}
	// The remembered coin is spent and another has arrived: a scan finds it.
	spent[old], utxos = true, []json.RawMessage{coin(fresh, "0.03")}
	if got := fill(); !strings.Contains(got, fresh) || strings.Join(methods(*calls), ",") != "getblockchaininfo,gettxout,getblockchaininfo,scantxoutset" {
		t.Fatalf("third fill %s, calls %v", got, methods(*calls))
	}
}
