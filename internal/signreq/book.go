package signreq

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"defios.com/internal/base58"
	"defios.com/internal/key"
	"defios.com/internal/keyalias"
	"defios.com/internal/network"
)

// Book is the Group's Keys as a transaction's input and its decoding name
// them (ADR 0053): a recipient given as {"key": "<Key alias or Workspace
// name>"} is that Key's address, filled in by the Node so that no one
// copies it by hand, and an address a transaction pays is shown with the
// Key it is, or as no Key of the Group. Sender is the proposing Key, which
// a Solana transfer pays from. A nil Book names no Key: a recipient by Key
// is refused, and addresses are shown unlabelled.
type Book struct {
	Sender key.Key
	Keys   []BookKey
}

// BookKey is one of the Group's Keys: its Key alias on this Node, "" for
// none, its Workspace name, and the Network type this Node uses it for.
type BookKey struct {
	Key         key.Key
	Alias       string
	Workspace   string
	NetworkType string
}

// name is how k is shown: its alias, or else its Workspace name.
func (k BookKey) name() string {
	if k.Alias != "" {
		return k.Alias
	}
	return k.Workspace
}

// find is the Key ref names: by Workspace name, or else by Key alias. An
// alias two Keys share names neither.
func (b *Book) find(ref string) (BookKey, error) {
	if b == nil || len(b.Keys) == 0 {
		return BookKey{}, fmt.Errorf("a recipient by Key, %q, needs the Group's Keys, which are not known here: give the address", ref)
	}
	for _, k := range b.Keys {
		if k.Workspace == ref {
			return k, nil
		}
	}
	var hits []BookKey
	if a, err := keyalias.Normalize(ref); err == nil {
		for _, k := range b.Keys {
			if k.Alias == a {
				hits = append(hits, k)
			}
		}
	}
	switch len(hits) {
	case 0:
		return BookKey{}, fmt.Errorf("no Key of this Group has the Key alias or Workspace name %q", ref)
	case 1:
		return hits[0], nil
	}
	names := make([]string, len(hits))
	for i, h := range hits {
		names[i] = h.Workspace
	}
	return BookKey{}, fmt.Errorf("Key alias %q is on %s: name the Key by its Workspace name", ref, strings.Join(names, " and "))
}

// recipient is the address, on Network n, of the Key ref names: n's type
// and, for Bitcoin, its bitcoin network are all that is read. A Key this
// Node uses for another Network type is refused: paying it on this chain
// is likely a mistake.
func (b *Book) recipient(ref string, n network.Network) (string, error) {
	k, err := b.find(ref)
	if err != nil {
		return "", err
	}
	if k.NetworkType != n.Type {
		return "", fmt.Errorf("Key %s is for %s, not %s: it has no %s address to pay", k.name(), k.NetworkType, n.Type, n.Type)
	}
	a, err := networkAddress(n, k.Key.PublicKey)
	if err != nil {
		return "", fmt.Errorf("Key %s: %w", k.name(), err)
	}
	return a, nil
}

// label is how a decoded transaction marks addr, an address on chain c:
// " (Key <name>)" for one of the Group's Keys, " (not a Key of this
// Group)" for any other, and nothing for a nil Book.
func (b *Book) label(c network.Chain, addr string) string {
	if b == nil {
		return ""
	}
	n := network.Network{Type: c.Type, BitcoinNetwork: c.BitcoinNetwork}
	for _, k := range b.Keys {
		if k.Key.Curve != c.Curve() {
			continue
		}
		a, err := networkAddress(n, k.Key.PublicKey)
		if err != nil {
			continue
		}
		if a == addr || c.Type == network.Ethereum && strings.EqualFold(a, addr) {
			return " (Key " + k.name() + ")"
		}
	}
	return " (not a Key of this Group)"
}

// recipientField reads a recipient given as an address string, returned as
// it is, or as {"key": "<Key alias or Workspace name>"}, returned as that
// Key's address on Network n (recipient).
func (b *Book) recipientField(raw json.RawMessage, n network.Network) (string, error) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var ref struct {
		Key string `json:"key"`
	}
	if err := strictJSON(raw, &ref); err != nil || ref.Key == "" {
		return "", errors.New(`give an address, or {"key": "<Key alias or Workspace name>"} to pay one of the Group's Keys`)
	}
	return b.recipient(ref.Key, n)
}

// Decimals of a chain's own coin: an EVM chain's gas token, SOL, BTC.
const (
	EthereumDecimals = 18
	SolanaDecimals   = 9
	BitcoinDecimals  = 8
)

var decimalAmount = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// BaseUnits is amount, a decimal string of whole coins such as "0.1", in
// the coin's smallest unit of decimals places, exactly: never through a
// float, and refused if it has more places than the coin.
func BaseUnits(amount string, decimals int) (*big.Int, error) {
	if !decimalAmount.MatchString(amount) {
		return nil, fmt.Errorf("amount %q is not a decimal number of whole coins such as \"0.1\", with no sign or exponent", amount)
	}
	whole, frac, _ := strings.Cut(amount, ".")
	if len(frac) > decimals {
		return nil, fmt.Errorf("amount %s has more than %d decimal places, the most this coin has", amount, decimals)
	}
	v, _ := new(big.Int).SetString(whole+frac+strings.Repeat("0", decimals-len(frac)), 10)
	return v, nil
}

// WholeUnits is base smallest units as whole coins of decimals places, in
// decimal with no trailing zeros: 1500000000 lamports is "1.5".
func WholeUnits(base *big.Int, decimals int) string {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	whole, frac := new(big.Int).QuoRem(base, scale, new(big.Int))
	if frac.Sign() == 0 {
		return whole.String()
	}
	digits := frac.String()
	f := strings.TrimRight(strings.Repeat("0", decimals-len(digits))+digits, "0")
	return whole.String() + "." + f
}

// otherGasTokens are the gas tokens of well-known EVM chains whose gas
// token is not ETH, by chain id.
var otherGasTokens = map[uint64]string{56: "BNB", 100: "xDAI", 137: "POL", 43114: "AVAX"}

// GasToken names the gas token of EVM chain chainID: ETH, the gas token
// of Ethereum and most chains like it, unless it is a well-known chain
// whose own is another.
func GasToken(chainID uint64) string {
	if t, ok := otherGasTokens[chainID]; ok {
		return t
	}
	return "ETH"
}

// SystemProgram is Solana's System Program; its instruction 2 is a
// transfer of lamports.
const SystemProgram = "11111111111111111111111111111111"

// SystemTransfer is the System Program instruction that pays lamports from
// from to to, both base58, as protojson reads a SolanaInstruction.
func SystemTransfer(from, to string, lamports uint64) map[string]any {
	data := binary.LittleEndian.AppendUint32(nil, 2)
	data = binary.LittleEndian.AppendUint64(data, lamports)
	return map[string]any{
		"programId": SystemProgram,
		"accounts": []any{
			map[string]any{"pubkey": from, "signer": true, "writable": true},
			map[string]any{"pubkey": to, "writable": true},
		},
		"data": base64.StdEncoding.EncodeToString(data),
	}
}

// systemTransferLamports is the lamports a System Program instruction
// transfers, ok false if it is no transfer.
func systemTransferLamports(programID string, data []byte) (uint64, bool) {
	if programID != SystemProgram || len(data) != 12 || binary.LittleEndian.Uint32(data) != 2 {
		return 0, false
	}
	return binary.LittleEndian.Uint64(data[4:]), true
}

// solanaTransfer expands a transfer instruction, {"to": <recipient>,
// "amount": "<SOL>"} or with "lamports" in place of amount, into the System
// Program transfer from the proposing Key.
func (b *Book) solanaTransfer(raw json.RawMessage) (map[string]any, error) {
	var in struct {
		To       json.RawMessage `json:"to"`
		Amount   *string         `json:"amount"`
		Lamports *string         `json:"lamports"`
	}
	if err := strictJSON(raw, &in); err != nil {
		return nil, errors.New(`a transfer is {"to": <address or {"key": ...}>, "amount": "<SOL, such as \"0.5\">"}, or "lamports" in place of amount, each a string`)
	}
	if b == nil || len(b.Sender.PublicKey) != 32 {
		return nil, errors.New("a transfer needs the proposing Key, a Solana one, which is not known here")
	}
	if len(in.To) == 0 {
		return nil, errors.New("a transfer needs to")
	}
	to, err := b.recipientField(in.To, network.Network{Type: network.Solana})
	if err != nil {
		return nil, fmt.Errorf("to: %v", err)
	}
	if _, err := base58.DecodeN(to, 32); err != nil {
		return nil, fmt.Errorf("to %q is not a Solana address: %v", to, err)
	}
	var lamports *big.Int
	switch {
	case (in.Amount == nil) == (in.Lamports == nil):
		return nil, errors.New("give amount (in SOL) or lamports, not both")
	case in.Amount != nil:
		if lamports, err = BaseUnits(*in.Amount, SolanaDecimals); err != nil {
			return nil, err
		}
	default:
		var ok bool
		if lamports, ok = new(big.Int).SetString(*in.Lamports, 10); !ok || lamports.Sign() < 0 {
			return nil, fmt.Errorf("lamports %q is not a whole number", *in.Lamports)
		}
	}
	if !lamports.IsUint64() {
		return nil, errors.New("the amount is too large")
	}
	return SystemTransfer(base58.Encode(b.Sender.PublicKey), to, lamports.Uint64()), nil
}
