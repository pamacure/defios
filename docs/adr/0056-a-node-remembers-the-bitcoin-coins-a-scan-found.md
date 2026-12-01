# A Node remembers the Bitcoin coins a scan found

ADR 0054 fills a Bitcoin payment from `scantxoutset`, which reads the whole
UTXO set and takes minutes on mainnet. Every `network_fill` scanned, and so
did every `network_balance`, so an agent that checked the balance and then
filled waited through two scans. A Bitcoin Core node also runs only one scan
at a time, so a second scan that starts before the first one ends is
refused. On a shared public endpoint, another user's scan can collide with
ours in the same way. So **a Node remembers the coins each scan found and
fills from them, scanning again only when they cannot pay.** This amends
[ADR 0054](0054-network-fill-chooses-a-bitcoin-payments-coins-fee-and-change.md).

## Decisions

- **Every scan is remembered.** This includes `network_balance`, the
  desktop's balance and a fill. The coins are kept in the Node's memory by
  bitcoin network and address, with the height of the scan. Nothing is
  written to disk: a restarted Node scans afresh.
- **A balance always scans.** It reads the chain when called, as ADR 0051
  says, and what it finds replaces what was remembered.
- **A fill checks each remembered coin with `gettxout`.** That call reads
  one UTXO-set entry, which is quick. It counts a coin as spent once a
  transaction in the endpoint's mempool spends it. A spent coin is dropped
  and forgotten. The coins still unspent are chosen as ADR 0054 says,
  largest first.
- **When those coins cannot pay, the fill scans again.** Coins received
  since the remembered scan are not known, so a payment that looks short
  is planned again from a fresh scan. The fee rate is not estimated a
  second time. A payment that is still short gives ADR 0054's error. No
  transaction is filled until its payment is planned in full.
- **The coins stay in the Node.** The model never sees them or passes
  them on, as ADR 0055 requires. A Tool's description tells the agent that
  a fill after a balance is quick, so the agent does not fill again just
  because the first fill took long.

## Consequences

- An agent's usual order, `network_balance` and then `network_fill`, makes
  one scan. Filling again, such as after a Draft has expired, makes none.
- A fill from remembered coins can leave out a coin received since the
  scan, even a larger one, while the remembered coins can still pay. It
  then spends other coins than a fresh scan would. A `network_balance`
  first makes it use every coin.
- A coin spent after its `gettxout` check, and before its request is
  broadcast, is rejected by the endpoint and nothing is lost. ADR 0054
  already accepts this for two open requests that choose the same coin.
- An address with many coins makes one `gettxout` call per coin, which is
  still seconds where a scan takes minutes.

## Considered options

- **Filling from the balance the agent read.** Rejected: a balance is a
  number, and a fill needs each coin's txid, vout, amount and script. The
  agent would have to copy them into the fill, which ADR 0055 rules out.
- **Using remembered coins without a check, until they expire.**
  Rejected: a stale coin makes a request every Node would sign that the
  chain then rejects. Any expiry long enough to help would also be long
  enough for a coin to be spent.
- **An Esplora endpoint** (`/address/:addr/utxo`), as ADR 0054 left open.
  It answers instantly and also sees unconfirmed coins, but a Network
  would need a second kind of endpoint. It remains the fix for mainnet
  speed, and these remembered coins do not stand in its way.
