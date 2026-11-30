package signreq

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"

	"defios.com/internal/base58"
	"defios.com/internal/key"
	coslv1 "defios.com/proto/cosl/v1"
)

// The Group's Keys as the Book tests name them: an Ethereum treasury (the
// secp256k1 generator G), an unnamed Ethereum Key (2G), a Solana payroll
// Key, and a Bitcoin Key (3G).
var (
	treasuryKey = key.Key{Curve: "ecdsa", PublicKey: mustHex("0279be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798")}
	twoGKey     = key.Key{Curve: "ecdsa", PublicKey: mustHex("02c6047f9441ed7d6d3045406e95c07cd85c778e4b8cef3ca7abac09b95c709ee5")}
	payrollKey  = key.Key{Curve: "eddsa", PublicKey: bytes.Repeat([]byte{7}, 32)}
	coldKey     = key.Key{Curve: "ecdsa", PublicKey: mustHex("02f9308a019258c31049344f85f89d5229b531c845836f99b08601f113bce036f9")}
	book        = &Book{Sender: eddsaKey, Keys: []BookKey{
		{Key: treasuryKey, Alias: "treasury", Workspace: "ws-treasury", NetworkType: "ethereum"},
		{Key: twoGKey, Workspace: "ws-two", NetworkType: "ethereum"},
		{Key: payrollKey, Alias: "payroll", Workspace: "ws-payroll", NetworkType: "solana"},
		{Key: coldKey, Alias: "cold", Workspace: "ws-cold", NetworkType: "bitcoin"},
	}}
)

const (
	treasuryAddr = "0x7E5F4552091A69125d5DfCb7b8C2659029395Bdf" // G's address
	twoGAddr     = "0x2B5AD5c4795c026514f8317c7a215E218DcCD6cF" // 2G's
)

func buildWith(t *testing.T, b *Book, txs ...TxSpec) (*Detail, error) {
	t.Helper()
	r, err := Build(Spec{Reason: "r", Transactions: txs}, nets, b)
	if err != nil {
		return nil, err
	}
	d := &Detail{}
	for _, tx := range r.Transactions {
		d.Details = append(d.Details, TxDetail{Lines: Describe(tx, b)})
	}
	return d, nil
}

func lines(d *Detail) string {
	var out []string
	for _, td := range d.Details {
		out = append(out, td.Lines...)
	}
	return strings.Join(out, "\n")
}

// An Ethereum recipient given by Key alias or Workspace name is that Key's
// address, filled in by the Node, and an amount in whole coins is its value
// in wei, exactly. The decoded lines mark the recipient as the Key and
// give the value in ETH too (ADR 0053).
func TestAnEthereumTransferNamesItsRecipientByKey(t *testing.T) {
	for _, ref := range []string{"treasury", "ws-treasury"} {
		r, err := Build(Spec{Reason: "r", Transactions: []TxSpec{{Network: "eth",
			Ethereum: json.RawMessage(`{"to":{"key":"` + ref + `"},"amount":"0.1","chainId":"1","nonce":"0","gasLimit":"21000","maxFeePerGas":"1"}`)}}}, nets, book)
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		in := r.Transactions[0].GetEthereum()
		if got := "0x" + strings.ToLower(treasuryAddr[2:]); "0x"+hex.EncodeToString(in.To) != got || in.Value != "100000000000000000" {
			t.Fatalf("%s: to 0x%x, value %s", ref, in.To, in.Value)
		}
		got := strings.Join(Describe(r.Transactions[0], book), "\n")
		for _, want := range []string{"to " + treasuryAddr + " (Key treasury)", "value 100000000000000000 wei (0.1 ETH)"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: lines lack %q:\n%s", ref, want, got)
			}
		}
	}
	// A Key with no alias is shown by its Workspace name, and an address
	// of no Key as none.
	d, err := buildWith(t, book,
		TxSpec{Network: "eth", Ethereum: json.RawMessage(`{"to":"` + twoGAddr + `","value":"5"}`)},
		TxSpec{Network: "eth", Ethereum: json.RawMessage(`{"to":"` + alice + `","value":"5"}`)})
	if err != nil {
		t.Fatal(err)
	}
	polygon := &coslv1.SignTransaction{Intent: &coslv1.SignTransaction_Ethereum{Ethereum: &coslv1.EthereumIntent{ChainId: 137, To: mustHex(twoGAddr[2:]), Value: "5"}}}
	if got := lines(d) + "\n" + strings.Join(Describe(polygon, book), "\n"); !strings.Contains(got, twoGAddr+" (Key ws-two)") || !strings.Contains(got, "value 5 wei (0.000000000000000005 POL)") ||
		!strings.Contains(got, alice+" (not a Key of this Group)") {
		t.Errorf("lines:\n%s", got)
	}
	// With no Book, nothing is marked.
	d, err = buildWith(t, nil, TxSpec{Network: "eth", Ethereum: json.RawMessage(`{"to":"` + alice + `","value":"5"}`)})
	if err != nil || strings.Contains(lines(d), "Key") {
		t.Errorf("unmarked lines: %v\n%s", err, lines(d))
	}
}

// What cannot be resolved exactly is refused, never guessed.
func TestARecipientOrAmountThatIsNotExactIsRefused(t *testing.T) {
	same := &Book{Keys: append(append([]BookKey{}, book.Keys...), BookKey{Key: twoGKey, Alias: "treasury", Workspace: "ws-other", NetworkType: "ethereum"})}
	for name, c := range map[string]struct {
		b      *Book
		intent string
		want   string
	}{
		"unknown Key":       {book, `{"to":{"key":"nobody"},"value":"1"}`, `no Key of this Group has the Key alias or Workspace name "nobody"`},
		"no Book":           {nil, `{"to":{"key":"treasury"},"value":"1"}`, "not known here"},
		"other type":        {book, `{"to":{"key":"payroll"},"value":"1"}`, "Key payroll is for solana, not ethereum"},
		"shared alias":      {same, `{"to":{"key":"treasury"},"value":"1"}`, "name the Key by its Workspace name"},
		"bad ref":           {book, `{"to":{"name":"treasury"},"value":"1"}`, `{"key":`},
		"amount and value":  {book, `{"to":"` + alice + `","amount":"1","value":"1"}`, "not both"},
		"number amount":     {book, `{"to":"` + alice + `","amount":0.1}`, "so it is not rounded"},
		"too many places":   {book, `{"to":"` + alice + `","amount":"0.0000000000000000001"}`, "more than 18 decimal places"},
		"exponent":          {book, `{"to":"` + alice + `","amount":"1e18"}`, "no sign or exponent"},
		"negative":          {book, `{"to":"` + alice + `","amount":"-1"}`, "no sign or exponent"},
		"bad checksum held": {book, `{"to":"0x7E5F4552091A69125d5DfCb7b8C2659029395BDF","value":"1"}`, "EIP-55"},
	} {
		_, err := Build(Spec{Reason: "r", Transactions: []TxSpec{{Network: "eth", Ethereum: json.RawMessage(c.intent)}}}, nets, c.b)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want ErrInvalid saying %q", name, err, c.want)
		}
	}
}

// A Solana transfer instruction is the System Program transfer from the
// proposing Key, its recipient by Key or address and its amount in SOL or
// lamports; the lines read it back, marked (ADR 0053).
func TestASolanaTransferIsExpandedFromTheProposingKey(t *testing.T) {
	payroll := base58.Encode(payrollKey.PublicKey)
	for name, ix := range map[string]string{
		"by Key, in SOL":          `{"transfer":{"to":{"key":"payroll"},"amount":"1.5"}}`,
		"by address, in lamports": `{"transfer":{"to":"` + payroll + `","lamports":"1500000000"}}`,
	} {
		r, err := Build(Spec{Reason: "r", Transactions: []TxSpec{{Network: "sol",
			Solana: json.RawMessage(`{"feePayer":"` + b58 + `","recentBlockhash":"` + b58of(3) + `","instructions":[` + ix + `]}`)}}}, nets, book)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := r.Transactions[0].GetSolana().Instructions[0]
		want := SystemTransfer(b58, payroll, 1_500_000_000)
		if raw, _ := json.Marshal(want); got.ProgramId != SystemProgram || len(got.Accounts) != 2 || got.Accounts[0].Pubkey != b58 || !got.Accounts[0].Signer ||
			got.Accounts[1].Pubkey != payroll || !got.Accounts[1].Writable || got.Accounts[1].Signer || !strings.Contains(string(raw), "AgAAAAAvaFkAAAAA") {
			t.Fatalf("%s: %+v", name, got)
		}
		lines := strings.Join(Describe(r.Transactions[0], book), "\n")
		if !strings.Contains(lines, "transfer 1500000000 lamports (1.5 SOL) from "+b58+" to "+payroll+" (Key payroll)") ||
			!strings.Contains(lines, "account "+b58+" signer writable (not a Key of this Group)") {
			t.Errorf("%s: lines:\n%s", name, lines)
		}
	}
	for name, c := range map[string]struct {
		b    *Book
		ix   string
		want string
	}{
		"no sender":       {&Book{Keys: book.Keys}, `{"transfer":{"to":{"key":"payroll"},"amount":"1"}}`, "needs the proposing Key"},
		"other type":      {book, `{"transfer":{"to":{"key":"treasury"},"amount":"1"}}`, "Key treasury is for ethereum, not solana"},
		"both amounts":    {book, `{"transfer":{"to":"` + payroll + `","amount":"1","lamports":"1"}}`, "not both"},
		"neither amount":  {book, `{"transfer":{"to":"` + payroll + `"}}`, "not both"},
		"too many places": {book, `{"transfer":{"to":"` + payroll + `","amount":"0.0000000001"}}`, "more than 9 decimal places"},
		"bad address":     {book, `{"transfer":{"to":"0OIl","amount":"1"}}`, "is not a Solana address"},
		"extra field":     {book, `{"transfer":{"to":"` + payroll + `","amount":"1","from":"x"}}`, "a transfer is"},
		"not alone":       {book, `{"transfer":{"to":"` + payroll + `","amount":"1"},"programId":"` + b58 + `"}`, "give transfer alone"},
	} {
		_, err := Build(Spec{Reason: "r", Transactions: []TxSpec{{Network: "sol", Solana: json.RawMessage(`{"instructions":[` + c.ix + `]}`)}}}, nets, c.b)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want ErrInvalid saying %q", name, err, c.want)
		}
	}
}

// A Bitcoin output to one of the Group's Keys is marked, with its amount in
// BTC too.
func TestABitcoinOutputIsMarked(t *testing.T) {
	tx := btcTx()
	addr, err := BitcoinAddress("mainnet", coldKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	tx.GetBitcoin().Outputs[0].Address = addr
	got := strings.Join(Describe(tx, book), "\n")
	if !strings.Contains(got, "output 0 "+tx.GetBitcoin().Outputs[0].Address+" (Key cold) ") || !strings.Contains(got, " BTC)") {
		t.Errorf("lines:\n%s", got)
	}
}

// The whole-coin amounts convert exactly both ways.
func TestBaseUnitsAreExact(t *testing.T) {
	for amount, want := range map[string]string{"0.1": "100000000000000000", "1": "1000000000000000000", "0.000000000000000001": "1",
		"123456789.123456789123456789": "123456789123456789123456789", "007.50": "7500000000000000000"} {
		v, err := BaseUnits(amount, 18)
		if err != nil || v.String() != want {
			t.Errorf("%s: %v, %v; want %s", amount, v, err, want)
		}
	}
	for base, want := range map[string]string{"100000000000000000": "0.1", "1": "0.000000000000000001", "7500000000000000000": "7.5", "0": "0"} {
		v, _ := new(big.Int).SetString(base, 10)
		if got := WholeUnits(v, 18); got != want {
			t.Errorf("%s wei: %s ETH, want %s", base, got, want)
		}
	}
}
