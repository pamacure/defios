# An exact value reaches a transaction from the Node, never from the model

A model writes text one token at a time. Copying a 42-character address, a
64-hex txid or an 18-digit wei amount from one Tool's answer into another
Tool's input is the step where a slip happens. Nothing reliably catches it:
a Solana address has no checksum, and a value that is ten times too big is
still a valid number. A slip that pays the wrong address or the wrong amount
can't be undone. ADR 0053 and ADR 0054 removed this copying for payments
between Keys and for Bitcoin. This ADR makes it the rule for everything
that follows: **every exact value in a transaction comes from the Node. The
model names what it means, and the Node supplies the bytes.**

## Decisions

- **Exact values** are those where a one-character slip changes what is
  signed: addresses, amounts in base units, txids and outpoints, scripts,
  encoded call or instruction data, hashes and public keys. Fee fields
  count too.
- **The model names; the Node resolves.** A Tool's input takes what a
  person would say: a recipient by Key (`{"key": "cold"}`), an amount in
  whole coins as a decimal string (`"0.01"`), a call by its signature and
  arguments, a transfer by its kind. The Node turns these into bytes
  exactly, from its own state or the chain. What the Node fills, such as
  nonces, fees and coins, is filled by the Node.
- **What one Tool gives, the next takes by reference.** A filled
  transaction goes on as a Draft id. A request goes on as a msg_id prefix.
  The bytes are never retyped.
- **Readouts are words, worked out by the reader's own Node.** A Tool that
  shows a transaction says whom it pays (`(Key cold)` or `(not a Key of
  this Group)`) and how much (in whole coins too). A reviewer checks those
  words and does not compare digits.
- **Only an address that comes from the talk is typed.** An address
  outside the Group, given by a person in the talk, is copied once, into
  the input. It is checksum-checked where its chain allows, and it is
  marked `(not a Key of this Group)` in the readout.
- **Skills follow the Tools.** A Skill tells the agent to name and to
  propose the Draft. A Skill whose only path is a copy marks a missing
  Tool input, which is filed and fixed in code, not documented.

## Consequences

- A new chain, intent field or Tool must say how its exact values reach
  the transaction, and it must not route them through the model.
- Where the rule isn't met yet, the gap is tracked in #218: Solana
  token transfers, ERC-20 transfer arguments, and calldata retyped during
  Ethereum review.
