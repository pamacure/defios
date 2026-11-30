# A front end attaches to a Node over its Group's tailnet

An always-on Node, such as a headless `defios serve` on a cloud VPS, is a
Node of its own: its own Node ID, Vault and auth keypair, on the same Roster
as the person's desktop Node. The desktop app should be able to drive it
without a terminal. ADR 0034 left room for this as a second implementation
of `node.Node` over a connection.

A front end now **Attaches** to a Node another machine hosts. It acts as
that Node while attached, so what it writes is that Node's, and a Sign Accept
is that Node's share. The connection is a new control port on the `tsnet`
listener of the Group both Nodes serve. It carries `node.Node` over RPC. It
opens with the 32-byte Group ID preamble, as Raft's ports do (ADR 0047), and
each side proves itself with its auth keypair against the key the Roster pins
for it. Nothing binds outside the tailnet.

## Who may attach

- Only a Roster Node of the attaching Node's Current Group, while the target
  serves that same Group.
- Only a Node holding an **Attach grant** from the target for that Group. A
  Node starts with none. A shared Roster grants nothing, because in a
  shared-custody Group the other parties' Nodes are on it. Letting them drive
  this Node would collapse the threshold. A grant in one Group grants nothing
  in another of the host's Groups.
- Grants are written only by `defios attach grant|revoke` on the host's own
  command line. The desktop has no way to grant, nothing writes a grant over
  an Attach, and no Tool touches one. `attach list` shows them and
  `attach log` shows the host's record of Attaches.
- The grant is checked on every request, so revoking a grant ends live Attaches.
- Grants are kept with the Group's local config. A Backup carries them, and
  they are never replicated.
- The attaching side needs only its own Node unlocked, since the handshake
  signs with its auth private key. So anyone at an unlocked desktop can drive
  every Node that has granted it. A grant should go only to a Node whose
  machine is trusted with the target anyway.

## What an Attach cannot do

The target's passphrase and secret values never cross the wire, and its
lifecycle stays with its own machine. Over an Attach, these are refused
with a typed error:

- `RevealSecret`, `ChangePassphrase`, `Backup`, and Key reads that take a
  passphrase. `SetSecret` stays allowed, since it reveals nothing.
- `Unlock`, `Lock`, `Switch`, `Create`, `Restore` and Group formation.
  Locking or switching would take the target off the tailnet the Attach
  rides, and nothing could bring it back without a shell on that machine.

So a compromised desktop session gets operational control of the Nodes it is
granted, but not their passphrases, secret values or Backups.

## Considered options

- **An SSH tunnel to the target's unix socket.** Rejected: the socket API is
  the narrow private one ADR 0034 declined to widen. The tunnel also needs
  public SSH or the OS's own tailnet, neither of which is the identity
  `node list` shows.
- **Tailscale SSH.** Rejected: `tsnet` nodes cannot serve it, headscale
  supports it only in part, and it authenticates the OS's tailnet machine,
  not the Node.
- **Any verified Node in `node list` may attach.** Rejected: it would
  authenticate against Identities the Roster has not pinned.
- **Requiring the target's passphrase on each Attach.** Rejected: it would
  send the passphrase over the wire. The refusals above are the boundary
  instead.

## Consequences

- **The desktop holds several Nodes.** It holds the Node it hosts and any
  number of Attaches, and shows one at a time. Changing the view never
  detaches; Detach is its own step.
  - Open Attaches are remembered in the app's `prefs.json`, never in a
    Backup, and come back when the local Node unlocks into their Group.
  - Switching the local Node's Group, or Locking it, suspends them without
    forgetting them.
  - An Attach that drops shows as unreachable and retries with backoff.
    Writes through it fail rather than queue on the desktop; the target has
    its own Outbox. A Subscribe outlives the drop and tells each change of
    the Attach's state, with the host's refusal when a redial is turned
    away. A Follow ends with the drop, and the front end follows again
    once the Attach is back.
  - A suspended Attach closes its connection as a Detach does, so the
    host logs it as `detached`. The host cannot tell the two apart, and
    nothing it does depends on it.
  - Only the hosted Node raises OS notifications. Attached Nodes show an
    indicator inside the app.
- **No version negotiation.** The handshake carries a protocol version and
  refuses any mismatch, naming which side to upgrade.
- **The CLI gains no `--attach` for now.** It would use the same client
  implementation if it is ever wanted.
- **Audit stays off the COSL.** The host logs each Attach (who, when, how it
  ended). The envelope does not mark what was written while attached, because
  it is that Node's own message.
- **The control port is :4635**, bound only while the Group is served. It
  refuses every connection until the Group is valid. Calls are `node.Node`
  methods by name, with JSON arguments and results, in length-prefixed
  frames. A method with no
  Attach policy is refused, so a method added to `node.Node` stays off the
  wire until someone decides about it. Besides the refusals above, `Check`,
  `Discover` and `CheckPassphraseChange` are refused too. `Groups` lists
  only the Group of the Attach, and any other alias is an unknown Group.
- **The attach log is `attach-log.jsonl`** in the Group's data directory.
  Like Job Runs, it stays out of a Backup. A connection that names another
  Group is dropped before it says who it is, so the log has no entry for
  it.
- **A host that stops serving says so.** A Lock or Switch ends each
  Attach with `host stopped`, told to the attacher and logged as such.
- **An Attach can make the host run code**, through an exec Job it adds and
  runs, or a Plugin's MCP server. That code runs as the host's user, so it
  could write an Attach grant, and that is accepted. A grant already trusts
  the attaching machine with the host (see "Who may attach"). What the
  boundary guarantees is that no call grants: no `node.Node` method writes a
  grant, so an Attach cannot grant a third Node in a single step.
