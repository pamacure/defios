package node

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"

	"defios.com/internal/base58"
	"defios.com/internal/evmabi"
	"defios.com/internal/network"
	"defios.com/internal/signreq"
)

// Transfer is a payment to propose, as a person states it: on Network, one
// of the Key's Conversation's Networks by alias, To an address, of Amount
// in the chain's least unit (wei, lamports, sats), with Data, Ethereum call
// data as hex. Or, on Ethereum, a contract call: Call, the function's
// signature, and Args, its arguments written out (internal/evmabi), make
// the Data. A Bitcoin payment is its one output: Fill chooses its coins,
// fee and change.
type Transfer struct {
	Network, To, Amount, Data string
	Call                      string
	Args                      []string
}

// TransferTx is the transaction that pays tr from the Key keyQuery names in
// groupAlias, in the form ProposeSignRequest and FillTransactions take:
// what the chain needs besides (nonce, fees, a blockhash) is left for
// FillTransactions. It reads only this Node's config and Keys.
func (h *Host) TransferTx(ctx context.Context, groupAlias, keyQuery string, tr Transfer) (TxSpec, error) {
	k, err := h.InspectKey(ctx, groupAlias, keyQuery, nil)
	if err != nil {
		return TxSpec{}, err
	}
	nets, err := h.Networks(ctx, groupAlias, k.ConversationID)
	if err != nil {
		return TxSpec{}, err
	}
	for _, n := range nets {
		if n.Alias == tr.Network {
			pub, err := hex.DecodeString(k.PublicKey)
			if err != nil {
				return TxSpec{}, err
			}
			return transferTx(n.Type, pub, tr)
		}
	}
	return TxSpec{}, network.ErrUnknown
}

// transferTx is tr on a Network of type typ, from the Key whose public key
// is pub.
func transferTx(typ string, pub []byte, tr Transfer) (TxSpec, error) {
	tx := TxSpec{Network: tr.Network}
	amount, ok := new(big.Int).SetString(strings.TrimSpace(tr.Amount), 10)
	if !ok || amount.Sign() < 0 {
		return tx, invalidf("the amount must be a whole number of the chain's least unit")
	}
	var intent map[string]any
	switch typ {
	case network.Ethereum:
		to, err := hexBytes(tr.To)
		if err != nil || len(to) != 20 {
			return tx, invalidf("the recipient must be a 0x address of 20 bytes")
		}
		intent = map[string]any{"to": base64.StdEncoding.EncodeToString(to), "value": amount.String()}
		if strings.TrimSpace(tr.Call) != "" {
			if strings.TrimSpace(tr.Data) != "" {
				return tx, invalidf("give the call data or the call, not both")
			}
			data, err := evmabi.Call(tr.Call, tr.Args)
			if err != nil {
				return tx, &InvalidError{Err: err}
			}
			intent["data"] = base64.StdEncoding.EncodeToString(data)
		} else if strings.TrimSpace(tr.Data) != "" {
			data, err := hexBytes(tr.Data)
			if err != nil {
				return tx, invalidf("the data must be hex")
			}
			intent["data"] = base64.StdEncoding.EncodeToString(data)
		}
	case network.Solana:
		if strings.TrimSpace(tr.Call) != "" {
			return tx, invalidf("a contract call is an Ethereum transaction: write a Solana program's instruction out in its intent")
		}
		if len(pub) != 32 {
			return tx, invalidf("this Key does not sign Solana transactions")
		}
		to, err := base58.DecodeN(strings.TrimSpace(tr.To), 32)
		if err != nil {
			return tx, invalidf("the recipient must be a Solana address")
		}
		if !amount.IsUint64() {
			return tx, invalidf("the amount is too large")
		}
		intent = map[string]any{"instructions": []any{signreq.SystemTransfer(base58.Encode(pub), base58.Encode(to), amount.Uint64())}}
	case network.Bitcoin:
		if strings.TrimSpace(tr.Call) != "" || strings.TrimSpace(tr.Data) != "" {
			return tx, invalidf("a Bitcoin payment carries no call or data")
		}
		if amount.Sign() == 0 {
			return tx, invalidf("the amount must be more than 0 sats")
		}
		// Fill chooses the Key's coins, the fee and change (ADR 0054).
		intent = map[string]any{"outputs": []any{map[string]any{"address": strings.TrimSpace(tr.To), "amountSats": amount.String()}}}
	default:
		return tx, invalidf("no transfer on a %s Network: write its intent out", typ)
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return tx, err
	}
	switch typ {
	case network.Ethereum:
		tx.Ethereum = raw
	case network.Solana:
		tx.Solana = raw
	case network.Bitcoin:
		tx.Bitcoin = raw
	}
	return tx, nil
}

func hexBytes(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	return hex.DecodeString(strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X"))
}
