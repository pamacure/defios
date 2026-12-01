---
name: propose
description: How to propose a Bitcoin Sign Request from what the talk agreed.
---
# Proposing a Bitcoin Sign Request

Propose only what the Conversation agreed: the network, the recipients and
the amounts named there. Never copy an address, a txid, an amount or a
script out of a Tool's answer into another: name what the Node can fill,
and propose the Draft it filled.

1. **Write each transaction.** It names one of your Node's Networks by
   alias, as `key_address` lists them, and holds a `bitcoin` intent with
   `outputs` alone, one per recipient the talk named:
   ```json
   {"network": "btc", "bitcoin": {"outputs": [
     {"to": {"key": "cold"}, "amount": "0.01"}]}}
   ```
   - `to`: to pay one of the Group's Keys, `{"key": "<Key alias>"}`, its
     alias (or Workspace name) as `key_list` gives it: your Node fills in
     its address on this Network. Otherwise the recipient's address as the
     talk gave it; a mistyped one fails its checksum.
   - `amount`: in BTC as a string, such as `"0.01"`, which the Node
     converts to sats exactly.

   Leave out `inputs`, `network` and change. Give `feeRate`, in sat/vB as
   a string such as `"5"`, when the talk or the person named a rate;
   without it the Node asks its endpoint for one that confirms within
   about an hour.
2. **Fill them** with `network_fill`. It spends the Key's confirmed coins,
   largest first, adds change back to the Key's address unless it would be
   dust, and returns the completed transactions, a note on each, and a
   `draft` id. The first read of the Key's coins scans the chain, which
   takes minutes on mainnet; after `network_balance` or an earlier fill it
   uses the coins that scan found and is quick, so do not fill again just
   because the first took long. Coins in a transaction not yet mined are
   not found: if a
   payment from this Key is waiting to confirm, its change cannot pay yet.
3. **Check each note's `lines`,** as a reviewer will: each recipient's
   output is marked `(Key <name>)` for one of the Group's Keys or
   `(not a Key of this Group)`, and pays the amount the talk named, in BTC;
   the change pays this Key, marked with its own name; and the fee, with
   its rate in sat/vB, is the one you meant. From one to a few tens of
   sat/vB is usual. When a check fails, say so in the talk in place of
   proposing.
4. **Propose** with `sign_propose`, giving the `draft` and your own reason.
   The Draft is proposed exactly as filled. To change anything, write the
   transactions again and fill again. A Draft lasts 10 minutes; if it has
   gone, fill again.
