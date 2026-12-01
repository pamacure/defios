# A Group heartbeats every few hundred milliseconds

Spec §4.2 set Raft's `HeartbeatTimeout` to 500ms and `ElectionTimeout` to
2s. hashicorp/raft sends each follower a heartbeat every tenth to fifth of
`HeartbeatTimeout`, a ratio it does not let us configure. At 500ms that is
10 to 20 heartbeats a second to every follower, whether or not anything is
written. Writes in a Group are human-paced, Conversations and Sign
Requests, and a tailnet path relayed by DERP can be slow for a few hundred
milliseconds at a time. So **a Group runs `HeartbeatTimeout` 2s and
`ElectionTimeout` 4s.** This amends spec §4.2.

## Decisions

- **`HeartbeatTimeout` is 2s.** The leader heartbeats each follower every
  200 to 400ms, and a follower that hears nothing for 2 to 4s calls an
  election. The leader's lease (`LeaderLeaseTimeout`) stays equal to it.
- **`ElectionTimeout` is 4s.** A candidate without a majority retries every
  4 to 8s.
- **Every Node of a Group runs the same values.** A follower must wait well
  past the gap between its leader's heartbeats, or it calls needless
  elections. The values are constants, not a setting.
- **The `Apply` timeout stays 10s.** A write that meets no leader is queued
  in the Outbox (ADR 0025), as before.

## Consequences

- A follower gets 2.5 to 5 heartbeats a second instead of 10 to 20, which
  lets a laptop's or phone's radio idle more.
- The leader retries a Node that is down about once a second instead of
  about three times, and a Group without a majority holds half as many
  elections.
- When the leader stops, writes wait 2 to 4s, plus the election, before
  a new leader takes them, instead of 0.5 to 1s.
- A Node that starts while no leader is known waits 2 to 4s before its
  first election.
- A leader cut off from the majority keeps leading for up to 2s instead of
  0.5s. Nothing commits without a majority, so this delays its writes and
  risks none.
- The leader notices a Node that comes back within about 1.4s instead of
  0.35s.
- Test binaries keep their own shorter timings.

## Considered options

- **Changing the tenth in hashicorp/raft.** Rejected: it would mean keeping
  a fork of the consensus library. It would also give a follower fewer
  heartbeats before it calls an election, so a few late packets would cost
  an election.
- **A heartbeat setting for each Node (slow, normal, fast).** Rejected:
  only the leader heartbeats, so a Node's own setting would not change
  what it receives. A Node set faster than its leader would call
  elections between the leader's heartbeats.
- **A Group setting that all Nodes agree on.** Not now: one fixed value
  serves human-paced writes, and Raft can take new timeouts live if one is
  ever needed.
- **A Node that prefers not to lead**, handing leadership on when it is
  elected, for a low-power device. Not now.
