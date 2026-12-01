# `network_fill` chooses a Bitcoin payment's coins, fee and change

`network_fill` refused Bitcoin. ADR 0029 held that choosing inputs needs an
address index, which a Bitcoin Core node does not keep, and ADR 0042 left
the lookup to a Plugin (Esplora or Electrum). So an agent wrote a Bitcoin
intent out in full: each input's `txid`, `vout`, amount and script, the
change and the fee, copied by hand from wherever it found them. That is the
copying ADR 0053 removed for Ethereum and Solana, and worse: it copies five
fields per coin, and miscounting the change gives the difference to the
miner. ADR 0051 had since found `scantxoutset`, which reads an address's
confirmed coins from Bitcoin Core with no index. So **`network_fill`
completes a Bitcoin payment from its outputs**, through the Network's own
endpoints. This amends
[ADR 0029](0029-an-agent-profile-holds-the-whole-agent.md),
[ADR 0042](0042-built-in-plugins-are-one-per-network-type-and-defios.md) and
[ADR 0053](0053-a-transfer-names-its-recipient-by-key-and-its-amount-in-coins.md).

## Decisions

- **The caller gives the outputs, and the Node fills the rest.** Each
  output may name its recipient by Key and give its amount in BTC, as ADR
  0053 allows: `{"to": {"key": "cold"}, "amount": "0.01"}`. A Key is
  resolved to its P2WPKH address on the bitcoin network of the Network the
  transaction names.
- **Coins come from `scantxoutset`,** at the Key's address on that Network.
  Only outputs paying the Key's own P2WPKH script count, as these are the
  only ones it signs for. They are taken largest first, then by txid and
  vout, so few inputs pay and the same set gives the same choice. Coins one
  transaction of a fill spends are not offered to the next.
- **The fee rate** is `feeRate`, in sat/vB as a string, if one is given.
  Otherwise it is what `estimatesmartfee` gives for 6 blocks, held to at
  least 1 sat/vB. Either is refused above 1000 sat/vB. With no estimate
  (a fresh regtest node), the error asks for `feeRate`. `feeRate` is input
  only: it is dropped once used, and a request never carries it.
- **The fee** is the rate times the estimated vsize, rounded up. The
  estimate assumes a 72-byte signature, so it may run a vbyte high per
  input, never low. **Change** goes back to the Key's address when it is
  at least the P2WPKH dust threshold (294 sats). Less than that goes to the
  fee, which is then over the rate by less than a change output would have
  cost.
- **Inputs given are the caller's.** A transaction that gives its inputs
  has only its `network` filled. Giving `feeRate` with inputs is refused.
- **The lines give the fee rate.** A Bitcoin transaction's lines, in `sign
  inspect` as in `network_fill`, now give the fee in BTC and its rate at
  the estimated vsize, and mark each output's address as ADR 0053 does. The
  change shows as the paying Key itself.
- **A front end does the same.** `sign fill` fills Bitcoin, and prints
  each transaction's lines. The desktop's Transfer form gains Bitcoin: a
  transfer is its one output, which Fill completes, and its review shows
  the lines. `chainfill.ErrBitcoin` and the `bitcoin-unfillable` and
  `bitcoin-fill` codes go.

## What it leaves open

- **Slow on mainnet.** `scantxoutset` takes minutes there, so filling
  does too. One node runs one scan at a time, and a hosted endpoint may
  disable the method, in which case its error is passed on. ADR 0056 remembers what each scan found, so only the first read
  of a Key's coins waits on one.
- **Only confirmed coins.** The UTXO set holds no unconfirmed outputs, so
  change from a payment not yet mined cannot pay the next one.
- **Two open requests may choose the same coin.** Fill does not know which
  coins this Key's open Sign Requests already spend. Once one is
  broadcast, the other is rejected as spending a spent coin, and is filled
  again.

## Considered options

- **An Esplora or Electrum lookup in the `bitcoin` Plugin**, as ADR 0042
  planned. Rejected as the way to pay: a Plugin's MCP Server gives its
  answer to the model, which would copy the coins into the intent, the
  very step this removes. It also needs a second endpoint. It may still
  come later to make filling faster on mainnet, read through a Network
  as `scantxoutset` is.
- **Smallest-first or branch-and-bound coin selection.** Rejected for now:
  largest-first is simple, needs few inputs, and seldom leaves dust.
  Consolidating small coins is a separate, deliberate payment.
