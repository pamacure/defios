# A transfer names its recipient by Key and its amount in coins

With `key_list` untiered (ADR 0052), an agent in one Key's Conversation can
pay another of the Group's Keys. But it had to copy that Key's address out
of `key_list` into `network_fill`, and work out the amount in wei or
lamports itself. A model copies text one token at a time, and a slip is not
always caught. An Ethereum address is checked only if it is mixed-case, and
a Solana address has no checksum at all, so a typo is usually another
valid address. Nothing checks a value miscounted by a factor of ten.
Reviewers saw the same raw address and digits, so they could only compare
character by character. Paying the wrong address is not reversible. So
**the Node fills in what must be exact, and every decoded transaction says
in words whom it pays and how much.** This amends
[ADR 0043](0043-an-agent-describes-a-call-and-proposes-a-draft.md) and
[ADR 0052](0052-key-list-is-untiered.md).

## Decisions

- **A recipient may be named by Key.** Where a transaction's input takes
  a recipient (an Ethereum intent's `to`, or a Solana `transfer`'s `to`),
  it may be `{"key": "<Key alias or Workspace name>"}`. The Node puts in
  that Key's address, which is the one `key_address` and `key_list` give.
  A Workspace name is matched first. An alias that two Keys share is
  refused, and the error says to use the Workspace name. A Key that this
  Node uses for another Network type is also refused. An ECDSA Key used
  for Bitcoin still has an Ethereum address, but paying it there is likely
  a mistake.
- **An amount may be given in whole coins.** An Ethereum intent may give
  `amount` in place of `value`, and a Solana `transfer` may give `amount`
  in place of `lamports`. The amount is a decimal string such as `"0.1"`.
  It is converted exactly, never through a float. It is refused if it has
  more places than the coin has (18 or 9), or a sign or exponent, or if it
  is a JSON number, since that may already be rounded.
- **A Bitcoin output** may also name its recipient by Key and give its
  amount in BTC (ADR 0054).
- **A Solana `transfer` instruction.** `{"transfer": {"to": …, "amount":
  …}}` stands for the System Program transfer from the proposing Key. Until
  now an agent had to encode that instruction's data with an MCP tool and
  copy the base64 across.
- **This happens where input is normalized** (`signreq.Normalize`), so
  `network_fill`, `sign fill`, `sign propose --transactions` and the
  desktop all take the same forms. What is filled and proposed is the
  resolved intent. A Draft therefore holds the address and wei, and every
  Node signs the same bytes. The Key name never reaches the COSL.
- **Decoded lines name whom a transaction pays.** In `sign inspect`, the
  desktop and `network_fill`'s new `lines`, each address a transaction pays
  is marked: an Ethereum `to`, a Bitcoin output and a Solana account. The
  mark is `(Key <name>)` for one of the Group's Keys, by its alias on this
  Node or else its Workspace name, and `(not a Key of this Group)` for any
  other address. Each amount of the chain's own coin is given in whole
  coins too: `value 100000000000000000 wei (0.1 ETH)`, using the gas token
  ADR 0051 names. A System Program transfer is read out as `transfer …
  lamports (… SOL) from … to …`. Each Node computes the marks from the Keys
  in its own COSL, so a co-signer's check does not depend on the proposer's.
  When a Key's config can't be read, `sign inspect` shows the addresses
  unmarked rather than failing.

## Considered options

- **Only label, and let the agent keep copying.** Rejected: a label
  catches a wrong address after the fact, but only if someone reads it.
  Filling the address in removes the slip.
- **A `key_transfer` Tool.** Rejected: a second way to propose, outside
  `network_fill` and Drafts. It would also leave out the CLI and the
  desktop, which take the same input.
- **Recipient by Key in an ERC-20 or SPL token call's arguments.** Left
  for later. Tokens are not read yet (ADR 0051). The decoded call already
  shows its recipient argument, but not marked.

## Consequences

- ADR 0052 rejected letting a transaction take a Key alias as its
  recipient, because "the agent should see the address". It does still see
  the address: in the filled transaction and in the lines, now marked with
  the Key it is.
- The ethereum and solana `propose` and `review-sign-request` Skills say to
  name a Key's address by Key, to give amounts in coins, and to check the
  marks.
