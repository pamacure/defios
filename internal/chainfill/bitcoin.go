package chainfill

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"

	"defios.com/internal/btcrpc"
	"defios.com/internal/key"
	"defios.com/internal/signreq"
)

// Bitcoin fee rates, in sat/vB: what an estimate is held to at least, the
// floor nodes relay, and the most a fill takes, far above what any block
// has needed for long.
const (
	minFeeRate = 1
	maxFeeRate = 1000
	// feeTarget is the blocks estimatesmartfee is asked to confirm within.
	feeTarget = 6
)

var decimalRate = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// takeFeeRate reads and drops fields' feeRate, a decimal string of sat/vB,
// nil when absent.
func takeFeeRate(fields map[string]json.RawMessage) (*big.Rat, error) {
	v, ok := fields["feeRate"]
	if !ok {
		return nil, nil
	}
	delete(fields, "feeRate")
	var s string
	if json.Unmarshal(v, &s) != nil || !decimalRate.MatchString(s) {
		return nil, errors.New(`feeRate must be a string of sat/vB, such as "5" or "2.5"`)
	}
	r, _ := new(big.Rat).SetString(s)
	if r.Cmp(big.NewRat(minFeeRate, 1)) < 0 || r.Cmp(big.NewRat(maxFeeRate, 1)) > 0 {
		return nil, fmt.Errorf("feeRate %s sat/vB is outside %d to %d", s, minFeeRate, maxFeeRate)
	}
	return r, nil
}

// fillBitcoin fills one Network's Bitcoin transactions: its bitcoin
// network, and, for each that gives outputs and no inputs, the Key's
// confirmed coins to spend, largest first, and change back to the Key's
// address when it is not dust, at the feeRate given or else the one the
// endpoint estimates. Coins one transaction spends are not offered to the
// next. The coins are those coins remembers, still unspent, and a fresh
// scan's when none are remembered or they cannot pay (ADR 0056). A
// transaction that gives its inputs is left as given: its coins and fee
// are the caller's.
func fillBitcoin(ctx context.Context, k key.Key, g []*tx, endpoints Endpoints, coins *btcrpc.Coins) error {
	n := g[0].net
	addr, err := signreq.BitcoinAddress(n.BitcoinNetwork, k.PublicKey)
	if err != nil {
		return g[0].wrap(err)
	}
	own := signreq.P2WPKHScript(k.PublicKey)
	var reads []*tx
	for _, t := range g {
		if !t.has("network") {
			t.set("network", n.BitcoinNetwork)
			t.btc.Network = n.BitcoinNetwork
		}
		if len(t.btc.Outputs) == 0 {
			return t.errorf("give the outputs: each {\"to\": <address or {\"key\": ...}>, \"amount\": \"<BTC>\"}")
		}
		if t.has("inputs") {
			if t.feeRate != nil {
				return t.errorf("feeRate is for filling the inputs: with inputs given, the fee is what they leave")
			}
			continue
		}
		reads = append(reads, t)
	}
	if len(reads) == 0 {
		return nil
	}
	urls, err := endpoints(n)
	if err != nil {
		return reads[0].wrap(err)
	}
	at := reads[0]
	var have []btcrpc.Unspent
	var remembered bool
	rates := map[*tx]*big.Rat{}
	var endpoint string
	err = btcrpc.Use(ctx, urls, n.BitcoinNetwork, func(e btcrpc.Endpoint) error {
		at = reads[0]
		var err error
		if have, _, remembered, err = coins.Unspents(ctx, e, n.BitcoinNetwork, addr); err != nil {
			return err
		}
		var estimate *big.Rat
		for _, t := range reads {
			at = t
			if t.feeRate != nil {
				rates[t] = t.feeRate
				continue
			}
			if estimate == nil {
				if estimate, err = e.FeeRate(ctx, feeTarget); err != nil {
					return fmt.Errorf("%w: give feeRate, in sat/vB", err)
				}
				if estimate.Cmp(big.NewRat(minFeeRate, 1)) < 0 {
					estimate = big.NewRat(minFeeRate, 1)
				}
				if estimate.Cmp(big.NewRat(maxFeeRate, 1)) > 0 {
					return fmt.Errorf("the estimated fee rate, %s sat/vB, is above %d: give feeRate", estimate.FloatString(1), maxFeeRate)
				}
			}
			rates[t] = estimate
		}
		endpoint = e.String()
		return nil
	})
	if err != nil {
		return at.wrap(err)
	}
	payments, err := plan(reads, have, rates, addr, own)
	if errors.As(err, new(shortError)) && remembered {
		// Coins received since the remembered scan may pay: scan again.
		err = btcrpc.Use(ctx, urls, n.BitcoinNetwork, func(e btcrpc.Endpoint) error {
			var err error
			have, _, err = coins.Scan(ctx, e, n.BitcoinNetwork, addr)
			endpoint = e.String()
			return err
		})
		if err != nil {
			return reads[0].wrap(err)
		}
		payments, err = plan(reads, have, rates, addr, own)
	}
	if err != nil {
		return err
	}
	for i, t := range reads {
		t.note.Endpoint = endpoint
		payments[i].apply(t, addr)
	}
	return nil
}

// shortError is why a transaction's Key's coins cannot pay it.
type shortError struct{ error }

// payment is the coins one transaction spends and the change it gets back.
type payment struct {
	inputs []btcrpc.Unspent
	change uint64
}

// plan is the payment of each of reads, in order, from coins, only the
// Key's own P2WPKH outputs (script own), which it signs for; largest
// first, so few inputs pay, and in a fixed order. Coins one transaction
// spends are not offered to the next.
func plan(reads []*tx, coins []btcrpc.Unspent, rates map[*tx]*big.Rat, addr string, own []byte) ([]payment, error) {
	coins = slices.DeleteFunc(slices.Clone(coins), func(u btcrpc.Unspent) bool { return !bytes.Equal(u.ScriptPubKey, own) })
	slices.SortFunc(coins, func(a, b btcrpc.Unspent) int {
		return cmp.Or(cmp.Compare(b.AmountSats, a.AmountSats), cmp.Compare(a.Txid, b.Txid), cmp.Compare(a.Vout, b.Vout))
	})
	out := make([]payment, len(reads))
	for i, t := range reads {
		var err error
		if out[i], coins, err = choose(t, coins, rates[t], addr, own); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// choose is t's payment from coins, largest first, until they pay its
// outputs and the fee at rate, with change to addr (script own) when it is
// not dust; the coins it leaves are returned for the next transaction.
func choose(t *tx, coins []btcrpc.Unspent, rate *big.Rat, addr string, own []byte) (payment, []btcrpc.Unspent, error) {
	var out uint64
	scripts := make([][]byte, len(t.btc.Outputs))
	for i, o := range t.btc.Outputs {
		s, err := signreq.OutputScript(t.btc.Network, o.Address)
		if err != nil {
			return payment{}, nil, t.errorf("output %d: %v", i, err)
		}
		if o.AmountSats == 0 {
			return payment{}, nil, t.errorf("output %d: give its amount", i)
		}
		scripts[i], out = s, out+o.AmountSats
	}
	fee := func(inputs int, outputs [][]byte) uint64 {
		v := new(big.Rat).Mul(rate, new(big.Rat).SetInt64(int64(signreq.EstimateP2WPKHVsize(inputs, outputs))))
		q, r := new(big.Int).QuoRem(v.Num(), v.Denom(), new(big.Int))
		if r.Sign() > 0 {
			q.Add(q, big.NewInt(1)) // round up, never below the rate
		}
		return q.Uint64()
	}
	withChange := append(slices.Clone(scripts), own)
	var sum uint64
	for i, c := range coins {
		sum += c.AmountSats
		inputs := i + 1
		var change uint64
		switch {
		case sum >= out+fee(inputs, withChange)+signreq.P2WPKHDust:
			change = sum - out - fee(inputs, withChange)
		case sum >= out+fee(inputs, scripts):
			// What is over is less than change would cost plus dust: it
			// goes to the fee.
		default:
			continue
		}
		return payment{inputs: coins[:inputs], change: change}, coins[inputs:], nil
	}
	return payment{}, nil, shortError{t.errorf("the Key's confirmed coins at %s total %d sats, short of the %d sats the outputs pay plus the fee (at %s sat/vB); "+
		"coins in a transaction not yet mined are not counted", addr, sum, out, rate.FloatString(1))}
}

// apply fills t's inputs from p, and adds its change to addr.
func (p payment) apply(t *tx, addr string) {
	ins := make([]map[string]any, len(p.inputs))
	for j, c := range p.inputs {
		ins[j] = map[string]any{"txid": c.Txid, "vout": c.Vout, "amountSats": fmt.Sprint(c.AmountSats), "scriptPubkey": base64.StdEncoding.EncodeToString(c.ScriptPubKey)}
	}
	t.set("inputs", ins)
	if p.change > 0 {
		var outs []json.RawMessage
		json.Unmarshal(t.fields["outputs"], &outs)
		raw, _ := json.Marshal(map[string]any{"address": addr, "amountSats": fmt.Sprint(p.change)})
		t.fields["outputs"], _ = json.Marshal(append(outs, raw))
		t.note.Filled = append(t.note.Filled, "change")
	}
}
