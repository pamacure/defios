# DeFiOS desktop

The desktop app hosts a Node in its own process, as `defios serve` does for
the terminal (ADR 0034). It is a Wails v3 app: Go in this directory, a plain
HTML/JS frontend in `frontend/` with no build step. `internal/shell` holds the
app's state and is tested without a window.

## Build

```bash
# Linux: Wails' cgo backend needs GTK 4 and WebKitGTK 6.0 development packages
sudo apt-get install pkg-config libgtk-4-dev libwebkitgtk-6.0-dev
go build -tags desktop -o defios-desktop ./desktop

# Linux without a C toolchain: the libraries are loaded at run time
CGO_ENABLED=0 go build -tags purego -o defios-desktop ./desktop

# macOS (Xcode command line tools) and Windows
go build -o defios-desktop ./desktop
```

On Linux the package builds only with one of those tags, so `go test ./...`
needs no GTK. Running needs the GTK 4 and WebKitGTK 6.0 runtime libraries
(`libgtk-4-1`, `libwebkitgtk-6.0-4`).

`defios-desktop --dir <path>` opens the Node at that directory, as
`defios --dir` does; without it the Node directory resolves as the CLI's.

## What it keeps where

The app's own preferences (start at login, keychain, notifications and the
opt-in new-message notifications, the appearance, the last served Group, the window size,
when the app last wrote a Backup and whether a Key was minted since) are in `defios-desktop/prefs.json` under the OS
user config directory, never in the Node directory, so no Backup carries them.
On Linux the app icon is also written to `defios-desktop/notification-icon.png`
under the OS user cache directory, for notifications to show as their icon.
With the keychain option on, the passphrase is in the OS keychain under the
service `DeFiOS`, keyed by Node ID. Start at login registers the app with
`--login`.

## Checking it by hand

The tray, start at login, keychain and notifications are the OS's, so each OS
needs checking by hand:

- Onboarding, on a fresh `--dir`: create a device (progress shows while the
  keys are made), join a tailnet on a real headscale, and form a Group with a
  second machine: one invites, the other accepts, and both land on Talk.
  Restore from a Backup through the file dialog, once with a wrong passphrase.
  From a served Group, "+ Add Group" asks for no passphrase.
- Unlock from the lock screen; `defios group list` in a terminal shows the
  Group served.
- Talk, with two devices: send in Group talk and see it on the other's left;
  "+ New Key" on one shows a provisional row on both, and Accept on the other
  turns it into a Key. Include an agent, mention it, watch its output stream,
  Stop one chain (beside Send) while its text streams, and expand another's
  Transcript. Quit the other device: the header turns red, the banner says
  messages will queue, and Drop removes a queued one. Clear asks which
  agent to clear, or all agents here: the messages stay, that agent's
  earlier Transcripts still open, and its next run starts a new one. The window's look is
  checked on the PR.
- Sign Requests, with two devices and a Key: "+" proposes one (Fill, review,
  Propose) and its card shows on both, on the right only for the proposer,
  with its details open on the proposer's. The other device gets a
  notification; clicking it opens the request's details. Clicking a card,
  its row under Sign Requests, or Review on it opens its details: what it
  signs, each device's stance, and its History. Refuse there asks for a
  reason and warns a stance is final; Accept signs it, and Broadcast lists
  a receipt in the details on both. With the other device quit, Accept
  shows Queued until it is back. Add a Hook on `sign.request` with an
  agent Job: the notification says "@agent is on it", and a failing Job
  notifies again that the request needs you. Turn new-message notifications
  on in Settings: another device's message notifies.
- Balances, with a Key and a funded testnet Network of its type: its
  Conversation's About shows a "Balance on <network>" row under each
  address on a Network, "Reading…" and then the amount in its coin (BTC,
  SOL, or ETH on Sepolia) with Refresh. Opening another Key and coming back does not read again; a
  Network whose endpoint is down shows why under its address alone.
- Settings, with two devices: rename this device in the Group, Lock and
  Unlock, and the other device's Settings lists the new name. A headscale
  URL such as `headscale.example` is refused beside its field and nothing
  changes. Devices shows "2 of 2 devices online", then 1 of 2 with the
  other quit. Mention an agent: its Token Usage goes up, shown apart from
  Node Usage ("Device Usage"). Choose a Group that is not online: no device shows online.
- Agents: add a Provider from a preset with its API key through "New
  Secret…", then add an agent on it. Include it on Talk, mention it, and it
  answers; change its Brief and the next answer follows it. Grant an
  MCP Server with one of its Secrets, then revoke it: `defios agent show`
  agrees each time. Delete warns where the agent is included. A max turns
  of 0, or an API path such as `/v1/foo`, is refused beside its field and
  nothing changes. Choose a Group that is not online: its Providers show,
  and edits note they apply the next time it is.
- Vault, with two devices: "+ New Key" on Talk and accept it on the other;
  once it is made, "Back up now" shows above every page. Click it, save the
  file through the dialog, and the banner goes; the Vault page says when.
  Restore that file with `defios init --from-backup` and the same
  passphrase in an empty `--dir`. Saving over an existing file is refused.
  Change the passphrase: the device goes offline, comes back, and Lock then
  Unlock refuses the old one. With the keychain on, the next login unlocks
  with the new one. Each Secret lists its source and the fields that use
  it; Reveal asks for the passphrase each time and shows nothing for a
  wrong one. A Secret set through "New Secret…" on the Agents page lists
  here as In the Vault.
- Triggers: add an exec Job, a webhook Job whose URL is a Secret, a Hook
  on `sign.request` running both, and a Schedule; `defios job list`,
  `hook list` and `schedule list` show the same, and the Schedule shows its
  next firing. Run now on the exec Job: Talk shows "Job … finished". Delete
  a Job a Hook runs: it names the Hook and nothing changes. In Edit TOML,
  write a Hook as an inline table and save, then edit it in its form: it
  says to use Edit TOML and opens there at it. Save text that doesn't load:
  the error shows and nothing changes. Choose a Group that is not online:
  Run now is disabled and says why.
- Plugins: install one from a local path: the preview shows its Skills
  and MCP Servers (each command and the variables it asks for) before
  Install, and once installed its Skills are grantable on the Agents page.
  Grant one, then Remove: refused, naming the agent, with a link to it.
  Install from a git URL@ref, then Update and Update all: each previews
  first, and one already current says so.
- Networks: add one with its RPC URL a Secret through "New Secret…", and
  `defios network list` shows it; Fill on a Sign Request uses it. Choose a
  Group that is not online: the note says changes apply the next time it
  is. Break config.toml by hand: the page says it does not load, apart from
  a refused edit, and links to Edit TOML.
- Start the app while `defios serve` runs: it says DeFiOS is running elsewhere,
  then shows the lock screen once `serve` stops.
- Close the window: the tray icon stays and the Node keeps serving. The tray's
  Lock returns to the lock screen; Quit stops serving.
- Switch Group from the header without a passphrase.
- Attaches (ADR 0050), with a second machine on the Group's Roster running
  `defios serve`, called vps here. The Device menu, top right, lists This
  Device first. "+ Attach…" lists the Group's online devices. Choose vps
  before granting it: the toast shows the `defios attach grant <this
  device's ID> --group <Group>` to run on vps. Run it, Attach again, and
  every page now shows vps's content: Secrets, agents, Jobs, talk. Backup,
  the passphrase change and Reveal give way to a note, and the Group menu
  on the left is disabled. Choose This Device and back: vps stays attached
  (`defios attach log` on vps shows one Attach). Stop vps's serve: the
  banner says vps is unreachable and the view stays on vps; a write fails
  with an error rather than queuing; start it again and the banner goes.
  Switch this device to another Group: vps shows "In another Group". Switch
  back and it is online again. Quit and restart, then unlock into the Group:
  vps is attached again. A Sign Request on vps raises no OS notification,
  but a dot marks vps in the Device menu until vps is viewed. Detach
  forgets vps: after a restart it is not attached.
- Restart: the lock screen preselects the last served Group.
- Settings, then log out and back in, for each combination:
  - start at login off: nothing runs;
  - on, keychain off: hidden in the tray, with a notification that it is locked;
  - on, keychain on: hidden in the tray, the last Group served;
  - turning the keychain off removes the `DeFiOS` entry from the keychain.
- Settings, Appearance: Light and Dark override the OS's setting at once,
  on every page and the lock screen, and stay after a restart; System
  follows the OS again.
- Settings, Dark backgrounds: Charcoal, Deep teal and Forest change the
  backgrounds at once whenever the app is dark (by the OS or by Dark),
  keep the green accents, and stay after a restart; in Light nothing
  changes.
- Settings, Light backgrounds: Slate, Sage and Mint do the same whenever
  the app is light (by the OS or by Light); in Dark nothing changes.
