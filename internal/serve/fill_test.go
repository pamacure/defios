package serve_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"defios.com/internal/config"
	"defios.com/internal/group"
	"defios.com/internal/key"
	"defios.com/internal/signreq"
	coslv1 "defios.com/proto/cosl/v1"
)

// generator is the secp256k1 generator, compressed: a Key with an
// Ethereum address, as network_fill's sender must be.
var generator, _ = hex.DecodeString("0279be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798")

// fakeEth is a JSON-RPC endpoint of Ethereum chain 1: pending nonce 5, tip
// 1 gwei, base fee 10 gwei, a 21000 gas estimate, and a balance of 1.5
// ETH.
func fakeEth(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		results := map[string]any{
			"eth_chainId":              "0x1",
			"eth_getTransactionCount":  "0x5",
			"eth_maxPriorityFeePerGas": "0x3b9aca00",
			"eth_getBlockByNumber":     map[string]any{"baseFeePerGas": "0x2540be400"},
			"eth_estimateGas":          "0x5208",
			"eth_getBalance":           "0x14d1120d7b160000",
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": results[req.Method]})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// fillPair is agentPair with alice's @auditor granted tools, the Key of
// generator minted, and alice's Network eth for Ethereum chain 1 at a fake
// endpoint. It returns the Key's Conversation ID.
func fillPair(t *testing.T, tools string) (a *node, provider *fakeProvider, conv []byte) {
	t.Helper()
	a, b, gid, provider := agentPair(t, "auditor")
	grantTools(t, a, "auditor", tools)
	path := a.paths.GroupConfigFile(group.ImplicitAlias)
	writeConfig(t, path, readFile(t, path)+"\n[networks.eth]\ntype = \"ethereum\"\nchain_id = 1\nrpc_urls = [\""+fakeEth(t)+"\"]\n\n[networks.btc]\ntype = \"bitcoin\"\nnetwork = \"mainnet\"\n")
	name := mintPublicKey(t, a, b, gid, generator)
	waitWorkspace(t, a, name)
	includeIn(t, a, name, "auditor")
	id := key.ConversationID("ecdsa", generator)
	return a, provider, id[:]
}

const partialEth = `[{"network":"eth","ethereum":{"to":"AAAAAAAAAAAAAAAAAAAAAAAAAAA=","value":"1000"}}]`

// sign fill completes a transaction from the Key's Network, which sign
// propose then takes, as `sign fill | sign propose` pipes it: a call is
// encoded, and the proposal carries its data. Bitcoin is refused with its
// own kind.
func TestSignFillCompletesForSignPropose(t *testing.T) {
	a, _, _ := fillPair(t, `["talk_write"]`)
	ctx := context.Background()
	ref := "ecdsa:" + hex.EncodeToString(generator)
	txs := []signreq.TxSpec{{Network: "eth", Ethereum: json.RawMessage(`{"to":"0x0000000000000000000000000000000000000000","value":"1000",` +
		`"call":{"signature":"approve(address,uint256)","args":["0x0000000000000000000000000000000000000001","7"]}}`)}}
	res, err := a.client().SignFill(ctx, ref, txs)
	if err != nil {
		t.Fatal(err)
	}
	if n := res.Notes[0]; len(n.Filled) != 5 || n.Chain != "ethereum chain 1" || n.Endpoint == "" || n.Call != "approve(address = 0x0000000000000000000000000000000000000001, uint256 = 7)" {
		t.Errorf("note %+v", n)
	}
	v, err := a.client().SignPropose(ctx, ref, signreq.Spec{Reason: "pay", Transactions: res.Transactions}, "")
	if err != nil {
		t.Fatal(err)
	}
	d := waitSign(t, a, v.MsgID, func(signreq.Detail) bool { return true })
	lines := strings.Join(d.Details[0].Lines, "\n")
	for _, want := range []string{"nonce 5", "gas_limit 21000", "max_fee_per_gas 21000000000", "max_priority_fee_per_gas 1000000000", "data 0x095ea7b3"} {
		if !strings.Contains(lines, want) {
			t.Errorf("proposed %s, lacking %q", lines, want)
		}
	}
}

// toolResult is the JSON a Tool answered, from the turn that carried it.
func toolResult(t *testing.T, turn string) map[string]any {
	t.Helper()
	m := regexp.MustCompile(`"content":"((?:[^"\\]|\\.)*)"`).FindStringSubmatch(turn)
	if m == nil {
		t.Fatalf("no tool result in %s", turn)
	}
	var text string
	json.Unmarshal([]byte(`"`+m[1]+`"`), &text)
	var v map[string]any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("tool result %q: %v", text, err)
	}
	return v
}

// An agent granted network_fill describes a contract call, fills it, and
// proposes the Draft it got by its id: what is proposed is what was filled,
// bytes and all, with nothing copied. network_fill is offered only in a Key's
// Conversation and, writing nothing, is not an acted line. A refused
// proposal leaves the Draft; a successful one uses it up, and an id that
// is no Draft's is refused.
func TestAnAgentFillsThenProposesTheDraft(t *testing.T) {
	a, provider, conv := fillPair(t, `["talk_write", "sign_propose", "network_fill"]`)
	var draft string
	provider.set(func(n int, w http.ResponseWriter, _ *http.Request) {
		streamParts(w)
		if n == 2 {
			draft, _ = toolResult(t, lastTurn(provider.seen()[1]))["draft"].(string)
		}
		switch n {
		case 1:
			endCall(w, "network_fill", `{"transactions":[{"network":"eth","ethereum":{"to":"0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48","value":"0",`+
				`"call":{"signature":"transfer(address to, uint256 amount)","args":["0x60d8c2D6A6B6d7e36D1b2f1E3b11a02f3B1309E5","100000"]}}}]}`)
		case 2:
			endCall(w, "sign_propose", `{"reason":" ","draft":"`+draft+`"}`) // refused: no reason
		case 3:
			endCall(w, "sign_propose", `{"reason":"pay invoice 7","draft":"nope"}`)
		case 4:
			endCall(w, "sign_propose", `{"reason":"pay invoice 7","draft":"`+draft+`","transactions":`+partialEth+`}`)
		case 5:
			endCall(w, "sign_propose", `{"reason":"pay invoice 7","draft":"`+draft+`"}`)
		case 6:
			endCall(w, "sign_propose", `{"reason":"pay invoice 7","draft":"`+draft+`"}`) // used up
		default:
			endTalkWrite(w, "proposed")
		}
	})
	chain, got := summonIn(t, a, conv, "@auditor pay invoice 7")
	if !strings.HasSuffix(got, "commit:proposed end") {
		t.Fatalf("events = %s", got)
	}
	calls := provider.seen()
	if calls[0].Tools != "talk_write sign_propose network_fill" {
		t.Errorf("tools offered %q", calls[0].Tools)
	}
	filled := toolResult(t, lastTurn(calls[1]))
	if draft == "" || filled["draft"] != draft {
		t.Fatalf("network_fill answered %s", lastTurn(calls[1]))
	}
	note := filled["notes"].([]any)[0].(map[string]any)
	if note["call"] != "transfer(address to = 0x60d8c2D6A6B6d7e36D1b2f1E3b11a02f3B1309E5, uint256 amount = 100000)" {
		t.Errorf("note %v", note)
	}
	for i, want := range map[int]string{2: "reason is required", 3: `no Draft \"nope\"`, 4: "transactions or a draft, not both", 6: "no Draft"} {
		if turn := lastTurn(calls[i]); !strings.Contains(turn, `"is_error":true`) || !strings.Contains(turn, want) {
			t.Errorf("call %d answered %s, want an error saying %s", i, turn, want)
		}
	}
	proposed := lastTurn(calls[5])
	if strings.Contains(proposed, `"is_error":true`) {
		t.Fatalf("sign_propose answered %s", proposed)
	}
	if got := actedWords(convTranscript(t, a, conv, chain)); len(got) != 1 || !strings.HasPrefix(got[0], "sign_propose ") {
		t.Fatalf("acted lines = %q", got)
	}
	d := waitSign(t, a, toolResult(t, proposed)["msg_id"].(string), func(signreq.Detail) bool { return true })
	raw, _ := json.Marshal(filled["transactions"].([]any)[0].(map[string]any)["ethereum"])
	var want, have coslv1.EthereumIntent
	if err := protojson.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if err := protojson.Unmarshal(d.Details[0].Intent, &have); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&want, &have) || len(have.Data) != 68 || have.Nonce != 5 {
		t.Errorf("proposed %v, filled %v", &have, &want)
	}
}

// key_address gives the Conversation's Key and its address on each of the
// Node's Networks of its Network type alone: EIP-55 on Ethereum for an
// ECDSA Key with none set, bech32 P2WPKH on Bitcoin for one set to
// bitcoin (ADR 0046). With no Network of its type, it gives its type's own
// address, on no network. It is offered only in a Key's Conversation.
func TestKeyAddressShowsTheKeysAccountOnItsNetworkTypesNetworks(t *testing.T) {
	for _, c := range []struct {
		networkType, resolved, want string
		noBitcoin                   bool
	}{
		{"", "ethereum", `{\"network\":\"eth\",\"type\":\"ethereum\",\"address\":\"0x7E5F4552091A69125d5DfCb7b8C2659029395Bdf\"}`, false},
		{"bitcoin", "bitcoin", `{\"network\":\"btc\",\"type\":\"bitcoin\",\"address\":\"bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4\"}`, false},
		{"bitcoin", "bitcoin", `{\"type\":\"bitcoin\",\"address\":\"bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4\"}`, true},
	} {
		name := "network type " + c.networkType
		if c.noBitcoin {
			name += " without a Bitcoin Network"
		}
		t.Run(name, func(t *testing.T) {
			a, provider, conv := fillPair(t, `["talk_write", "key_address"]`)
			if c.noBitcoin {
				path := a.paths.GroupConfigFile(group.ImplicitAlias)
				body := readFile(t, path)
				const btc = "\n[networks.btc]\ntype = \"bitcoin\"\nnetwork = \"mainnet\"\n"
				if !strings.Contains(body, btc) {
					t.Fatalf("no btc Network in %s", body)
				}
				writeConfig(t, path, strings.Replace(body, btc, "", 1))
			}
			if c.networkType != "" {
				files, err := config.ConversationFiles(a.paths, group.ImplicitAlias)
				if err != nil || len(files) != 1 {
					t.Fatalf("conversation configs %v, %v", files, err)
				}
				if err := config.WriteKeyNetworkType(files[0], c.networkType); err != nil {
					t.Fatal(err)
				}
			}
			provider.set(func(n int, w http.ResponseWriter, _ *http.Request) {
				streamParts(w)
				if n == 1 {
					endCall(w, "key_address", `{}`)
					return
				}
				endTalkWrite(w, "noted")
			})
			ctx := context.Background()
			s, err := a.client().ConversationStream(ctx, conv)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			v, err := a.client().ConversationSend(ctx, "@auditor where do we receive?", conv)
			if err != nil {
				t.Fatal(err)
			}
			if got := summary(untilEnd(t, s, v.MsgID)); !strings.HasSuffix(got, "commit:noted end") {
				t.Fatalf("events = %s", got)
			}
			calls := provider.seen()
			if calls[0].Tools != "talk_write key_address" {
				t.Errorf("tools offered %q", calls[0].Tools)
			}
			got := lastTurn(calls[1])
			want := `{\"key\":\"ecdsa:` + hex.EncodeToString(generator) + `\",\"curve\":\"ecdsa\",\"public_key\":\"` + hex.EncodeToString(generator) +
				`\",\"network_type\":\"` + c.resolved + `\",\"networks\":[` + c.want + `]}`
			if !strings.Contains(got, want) || strings.Contains(got, `"is_error":true`) {
				t.Errorf("key_address answered %s, want %s", got, want)
			}
		})
	}
}

// network_list lists the Node's Networks with their parameters, and
// network_balance reads the Key's balance on each Network of its Network
// type, or on one named: Ethereum's in wei and whole ETH from the chain,
// here the Key's Network type, and a Bitcoin Network, of another type, is
// refused by name (ADR 0051).
func TestAnAgentListsNetworksAndReadsTheKeysBalance(t *testing.T) {
	a, provider, conv := fillPair(t, `["talk_write", "network_balance", "network_list"]`)
	provider.set(func(n int, w http.ResponseWriter, _ *http.Request) {
		streamParts(w)
		switch n {
		case 1:
			endCall(w, "network_list", `{}`)
		case 2:
			endCall(w, "network_balance", `{}`)
		case 3:
			endCall(w, "network_balance", `{"network":"btc"}`)
		case 4:
			endCall(w, "network_balance", `{"network":"nope"}`)
		default:
			endTalkWrite(w, "noted")
		}
	})
	_, got := summonIn(t, a, conv, "@auditor what do we hold?")
	if !strings.HasSuffix(got, "commit:noted end") {
		t.Fatalf("events = %s", got)
	}
	calls := provider.seen()
	if calls[0].Tools != "talk_write network_balance network_list" {
		t.Errorf("tools offered %q", calls[0].Tools)
	}
	nets := toolResult(t, lastTurn(calls[1]))["networks"].([]any)
	if len(nets) != 2 {
		t.Fatalf("network_list answered %s", lastTurn(calls[1]))
	}
	byAlias := map[string]map[string]any{}
	for _, n := range nets {
		byAlias[n.(map[string]any)["alias"].(string)] = n.(map[string]any)
	}
	if eth := byAlias["eth"]; eth["chain"] != "ethereum chain 1" || eth["chain_id"] != 1.0 || eth["confirmations"] != 1.0 || len(eth["rpc_urls"].([]any)) != 1 {
		t.Errorf("eth listed as %v", eth)
	}
	if btc := byAlias["btc"]; btc["network"] != "mainnet" || btc["curve"] != "ecdsa" || len(btc["rpc_urls"].([]any)) != 0 {
		t.Errorf("btc listed as %v", btc)
	}
	v := toolResult(t, lastTurn(calls[2]))
	bals := v["balances"].([]any)
	if v["network_type"] != "ethereum" || len(bals) != 1 {
		t.Fatalf("network_balance answered %s", lastTurn(calls[2]))
	}
	b := bals[0].(map[string]any)
	if b["network"] != "eth" || b["address"] != "0x7E5F4552091A69125d5DfCb7b8C2659029395Bdf" || b["balance"] != "1500000000000000000" ||
		b["unit"] != "wei" || b["amount"] != "1.5" || b["coin"] != "ETH" || b["endpoint"] == "" || b["error"] != nil {
		t.Errorf("balance %v", b)
	}
	// A front end reads the same balances through the Client.
	ref := "ecdsa:" + hex.EncodeToString(generator)
	got2, err := a.client().KeyBalance(context.Background(), ref, "")
	if err != nil || len(got2.Balances) != 1 || got2.Balances[0].Amount != "1.5" || got2.Balances[0].Coin != "ETH" {
		t.Errorf("KeyBalance = %+v, %v", got2, err)
	}
	if _, err := a.client().KeyBalance(context.Background(), ref, "btc"); err == nil || !strings.Contains(err.Error(), "Network type is ethereum") {
		t.Errorf("KeyBalance on btc: %v", err)
	}
	for i, want := range map[int]string{3: "btc is bitcoin, but this Key's Network type is ethereum", 4: `no such network: \"nope\"`} {
		if turn := lastTurn(calls[i]); !strings.Contains(turn, `"is_error":true`) || !strings.Contains(turn, want) {
			t.Errorf("call %d answered %s, want an error saying %s", i, turn, want)
		}
	}
}

// An agent in one Key's Conversation pays another of the Group's Keys
// with nothing copied: key_list names it, network_fill takes it by its
// alias and the amount in ETH, and fills in its address and the value in
// wei. Its lines, and sign inspect's for the proposed request, mark the
// recipient as that Key and give the value in ETH (ADR 0052, 0053).
func TestAnAgentPaysAnotherKeyByItsAlias(t *testing.T) {
	a, b, gid, provider := agentPair(t, "auditor")
	grantTools(t, a, "auditor", `["talk_write", "key_list", "network_fill", "sign_propose"]`)
	path := a.paths.GroupConfigFile(group.ImplicitAlias)
	writeConfig(t, path, readFile(t, path)+"\n[networks.eth]\ntype = \"ethereum\"\nchain_id = 1\nrpc_urls = [\""+fakeEth(t)+"\"]\n")
	from := mintPublicKey(t, a, b, gid, generator)
	waitWorkspace(t, a, from)
	includeIn(t, a, from, "auditor")
	to := mintPublicKey(t, a, b, gid, twoG)
	waitWorkspace(t, a, to)
	if err := config.WriteKeyAlias(a.paths.ConversationConfigFile(group.ImplicitAlias, to), "treasury"); err != nil {
		t.Fatal(err)
	}
	const treasury = "0x2B5AD5c4795c026514f8317c7a215E218DcCD6cF" // 2G's address

	var draft string
	provider.set(func(n int, w http.ResponseWriter, _ *http.Request) {
		streamParts(w)
		switch n {
		case 1:
			endCall(w, "key_list", `{}`)
		case 2:
			endCall(w, "network_fill", `{"transactions":[{"network":"eth","ethereum":{"to":{"key":"treasury"},"amount":"0.1"}}]}`)
		case 3:
			draft, _ = toolResult(t, lastTurn(provider.seen()[2]))["draft"].(string)
			endCall(w, "sign_propose", `{"reason":"top up treasury","draft":"`+draft+`"}`)
		default:
			endTalkWrite(w, "proposed")
		}
	})
	conv := key.ConversationID("ecdsa", generator)
	if _, got := summonIn(t, a, conv[:], "@auditor send 0.1 ETH to treasury"); !strings.HasSuffix(got, "commit:proposed end") {
		t.Fatalf("events = %s", got)
	}
	calls := provider.seen()
	if listed := lastTurn(calls[1]); !strings.Contains(listed, `\"alias\":\"treasury\"`) || !strings.Contains(listed, treasury) {
		t.Errorf("key_list in a Key's Conversation answered %s", listed)
	}
	filled := toolResult(t, lastTurn(calls[2]))
	note := filled["notes"].([]any)[0].(map[string]any)
	var lines []string
	for _, l := range note["lines"].([]any) {
		lines = append(lines, l.(string))
	}
	want := []string{"to " + treasury + " (Key treasury)", "value 100000000000000000 wei (0.1 ETH)"}
	for _, w := range want {
		if !strings.Contains(strings.Join(lines, "\n"), w) {
			t.Errorf("network_fill's lines lack %q:\n%s", w, strings.Join(lines, "\n"))
		}
	}
	proposed := lastTurn(calls[3])
	if strings.Contains(proposed, `"is_error":true`) {
		t.Fatalf("sign_propose answered %s", proposed)
	}
	d := waitSign(t, a, toolResult(t, proposed)["msg_id"].(string), func(signreq.Detail) bool { return true })
	for _, w := range want {
		if !strings.Contains(strings.Join(d.Details[0].Lines, "\n"), w) {
			t.Errorf("sign inspect's lines lack %q:\n%s", w, strings.Join(d.Details[0].Lines, "\n"))
		}
	}
}

// fakeBitcoind is a Bitcoin Core endpoint on mainnet whose UTXO set holds
// two coins paying pk's P2WPKH script, 0.003 and 0.0005 BTC, and whose fee
// estimate is 5 sat/vB. scanned gets each address scanned.
func fakeBitcoind(t *testing.T, pk []byte, scanned chan<- string) string {
	t.Helper()
	script := hex.EncodeToString(signreq.P2WPKHScript(pk))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params []any           `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		var result any
		switch req.Method {
		case "getblockchaininfo":
			result = map[string]any{"chain": "main"}
		case "scantxoutset":
			descs, _ := req.Params[1].([]any)
			scanned <- descs[0].(string)
			result = json.RawMessage(`{"success":true,"height":870000,"unspents":[` +
				`{"txid":"` + strings.Repeat("aa", 32) + `","vout":0,"scriptPubKey":"` + script + `","amount":0.003},` +
				`{"txid":"` + strings.Repeat("bb", 32) + `","vout":1,"scriptPubKey":"` + script + `","amount":0.0005}]}`)
		case "estimatesmartfee":
			result = json.RawMessage(`{"feerate":0.00005,"blocks":6}`)
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// An agent in one Bitcoin Key's Conversation pays another of the Group's
// Keys with nothing copied: it names the Key by alias and the amount in
// BTC, and network_fill finds the paying Key's coins, the fee and change.
// Its lines, and sign inspect's, name both Keys and give the fee rate
// (ADR 0053, 0054).
func TestAnAgentPaysAnotherBitcoinKeyByItsAlias(t *testing.T) {
	a, b, gid, provider := agentPair(t, "auditor")
	grantTools(t, a, "auditor", `["talk_write", "key_list", "network_fill", "sign_propose"]`)
	scanned := make(chan string, 4)
	path := a.paths.GroupConfigFile(group.ImplicitAlias)
	writeConfig(t, path, readFile(t, path)+"\n[networks.btc]\ntype = \"bitcoin\"\nnetwork = \"mainnet\"\nrpc_urls = [\""+fakeBitcoind(t, generator, scanned)+"\"]\n")
	for pk, alias := range map[string]string{hex.EncodeToString(generator): "hot", hex.EncodeToString(twoG): "cold"} {
		raw, _ := hex.DecodeString(pk)
		name := mintPublicKey(t, a, b, gid, raw)
		waitWorkspace(t, a, name)
		if alias == "hot" {
			includeIn(t, a, name, "auditor")
		}
		file := a.paths.ConversationConfigFile(group.ImplicitAlias, name)
		if err := config.WriteKeyAlias(file, alias); err != nil {
			t.Fatal(err)
		}
		if err := config.WriteKeyNetworkType(file, "bitcoin"); err != nil {
			t.Fatal(err)
		}
	}
	hot, _ := signreq.BitcoinAddress("mainnet", generator)
	cold, _ := signreq.BitcoinAddress("mainnet", twoG)

	provider.set(func(n int, w http.ResponseWriter, _ *http.Request) {
		streamParts(w)
		switch n {
		case 1:
			endCall(w, "network_fill", `{"transactions":[{"network":"btc","bitcoin":{"outputs":[{"to":{"key":"cold"},"amount":"0.002"}]}}]}`)
		case 2:
			draft, _ := toolResult(t, lastTurn(provider.seen()[1]))["draft"].(string)
			endCall(w, "sign_propose", `{"reason":"move 0.002 BTC to cold","draft":"`+draft+`"}`)
		default:
			endTalkWrite(w, "proposed")
		}
	})
	conv := key.ConversationID("ecdsa", generator)
	if _, got := summonIn(t, a, conv[:], "@auditor send 0.002 BTC to cold"); !strings.HasSuffix(got, "commit:proposed end") {
		t.Fatalf("events = %s", got)
	}
	if got := <-scanned; got != "addr("+hot+")" {
		t.Errorf("scanned %s, want the paying Key's address %s", got, hot)
	}
	calls := provider.seen()
	filled := toolResult(t, lastTurn(calls[1]))
	note := filled["notes"].([]any)[0].(map[string]any)
	var lines []string
	for _, l := range note["lines"].([]any) {
		lines = append(lines, l.(string))
	}
	// The 0.003 BTC coin alone pays 0.002 and 141 vB × 5 sat/vB; the rest
	// is change to hot.
	want := []string{
		"input 0 " + strings.Repeat("aa", 32) + ":0 300000 sats",
		"output 0 " + cold + " (Key cold) 200000 sats (0.002 BTC)",
		"output 1 " + hot + " (Key hot) 99295 sats (0.00099295 BTC)",
		"fee 705 sats (0.00000705 BTC), about 5.0 sat/vB at an estimated 141 vB",
	}
	for _, w := range want {
		if !strings.Contains(strings.Join(lines, "\n"), w) {
			t.Errorf("network_fill's lines lack %q:\n%s", w, strings.Join(lines, "\n"))
		}
	}
	proposed := lastTurn(calls[2])
	if strings.Contains(proposed, `"is_error":true`) {
		t.Fatalf("sign_propose answered %s", proposed)
	}
	d := waitSign(t, a, toolResult(t, proposed)["msg_id"].(string), func(signreq.Detail) bool { return true })
	for _, w := range want {
		if !strings.Contains(strings.Join(d.Details[0].Lines, "\n"), w) {
			t.Errorf("sign inspect's lines lack %q:\n%s", w, strings.Join(d.Details[0].Lines, "\n"))
		}
	}
}
