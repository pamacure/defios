# Network Tools list, fill and read a balance

An agent asked "what do we hold?" or "pay 0.1 ETH from this Key" had no way
to see which chains its Node reaches, or whether the Key can pay. It could
fill a transaction, with `chain_fill`, and read the Key's address, with
`key_address`, but not the Networks themselves or a balance. So **the Tools
that read a Node's Networks are one family, `network_`**: `chain_fill`
becomes `network_fill`, and `network_list` and `network_balance` join it.
This amends [ADR 0029](0029-an-agent-profile-holds-the-whole-agent.md),
[ADR 0043](0043-an-agent-describes-a-call-and-proposes-a-draft.md) and
[ADR 0046](0046-tools-come-in-key-and-group-tiers-and-agents-may-write-triggers.md).

## Decisions

- **`chain_fill` is renamed `network_fill`.** It fills from the Node's
  Networks, and a Network, not a chain, is what a Node configures. The
  desktop tabs Tools by name prefix, so it moves to the network tab with no
  code of its own. Nothing is migrated: a profile granting `chain_fill` is
  refused as naming no Tool, and is fixed by granting `network_fill`.
- **`network_list` is untiered.** It lists the Networks in force where the
  agent answers (a Conversation's own over the Group's), with each one's
  type, chain, curve, identity fields, an ethereum Network's confirmations
  and its RPC URLs as written. It reads only the Node's own config and never
  resolves a `"$NAME"`, so it grants no privilege, as `group_inspect` does
  not, and a profile of either tier may grant it.
- **`network_balance` is a Key Tool.** It reads the Conversation's Key's
  balance in each chain's own coin, on one Network named by alias or on
  every Network of the Key's Network type, at the addresses `key_address`
  gives. It does not take an address: what an agent may read is what its
  Key holds. A Network of another type is refused by name, as `key_address`
  shows no address there.
- **Each chain's coin, read through the Network's own endpoints**, with the
  same failover and chain check as broadcasting (ADR 0023): Ethereum
  `eth_getBalance` at the latest block, in wei (the chain's gas token,
  ETH on most), Solana `getBalance` at the confirmed commitment, in
  lamports, and Bitcoin `scantxoutset` over the Key's `addr()` descriptor,
  in satoshis. The result gives the smallest unit as a decimal string and
  the amount in whole coins. Tokens (ERC-20, SPL) are not read.
- **Bitcoin scans the UTXO set.** A Bitcoin Network is a Bitcoin Core
  endpoint with no indexer, so `scantxoutset` is the one read that needs no
  index or wallet. It counts only confirmed outputs and takes minutes on
  mainnet, so its call may take ten. A hosted endpoint that disables it
  cannot give a Bitcoin balance; the error says what the endpoint answered.
- **Reading every Network, one failure does not fail the rest.** Its row
  carries the error in place of the balance. Naming one Network, a failure
  is the Tool's error.
- **A front end reads the same balances.** `Node.KeyBalance` (serve's
  `POST /v1/key/balance`, and over an Attach) gives what `network_balance`
  does. `defios key balance <key> [--network <alias>]` prints it, failing
  when any Network's read did. The desktop shows each balance under its
  address in a Key's Conversation, read when the Key is first shown and on
  Refresh, never on a timer: a Bitcoin scan is too slow to repeat unasked. An Ethereum
  balance is in ETH unless it is on a well-known chain whose gas token is
  another (POL, BNB, AVAX, xDAI): a number with no coin reads worse than
  ETH, rarely wrong, on a chain this Node does not know.
