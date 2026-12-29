# Pair two devices and read a file

[Install Lantern](installation.md) on both machines and start on the same
local network. On the laptop, create a folder called `Share` and put
`notes.md` directly inside it. Type “Demo starts at 3 PM.” and save the file.
Use a folder with no other private files.

## Set up each device

Run setup in a terminal on each device.

```sh
lantern setup
```

On the first run, press Enter to use the hostname or type a device name.
Leave the folder prompt blank to share nothing. To share folders, enter
their paths separated by commas and review the list before confirming.
The guide cannot accept a folder with a comma in its full path.
Paired devices with read access can read files throughout those folders.
After you approve setup, Lantern starts the daemon and checks the local API.
If setup installs the service, it also registers Lantern to start at sign-in.

Run `lantern setup` again to review the saved name, shared folders and
startup registration. Press Enter to finish unchanged, or choose one action.
You can rename the device, replace or clear the folder list, change startup
at sign-in, or start a registered service and check its active settings.

Use the names `laptop` and `desktop` below. Share the full path of `Share`
on the laptop and leave the desktop's folder list empty. If you change
existing settings, [restart and verify the daemon](configuration.md#apply-name-and-folder-changes).
Removed folders may remain shared until you restart it.

## Invite the desktop

Use the same build on both devices when possible. If one device still runs
alpha.8, create the invitation there and redeem it on the newer device.
An alpha.8 device may fail to discover the newer inviter. Existing pairings
do not need a new invitation after an upgrade.

The steps below assume both devices run the same current build. On the
laptop, print an invitation.

```sh
lantern pair
```

In a terminal, Lantern prints a command and the invitation's expiry time.
**Keep the invitation private.** On the desktop, run this first to keep
the invitation out of shell history.

```sh
lantern pair -
```

At the prompt, paste the full `lantern pair` command from the laptop or just
the invitation starting with `lantern-pair1.`. Press Enter. When piping input
to a build that supports `pair -`, supply only the invitation. It works once and
expires after ten minutes by default. Restarting the inviting daemon cancels it.

A new pairing lets each device read the other's shared folders. Pairing
never grants write access or changes existing permissions.

After redemption, the interactive command names the paired device and
checks which folders it shares. An empty list means the device responded
with no shared folders. If the check fails, the pairing still stands.
Check sharing on the other device and retry the `lantern ls` command shown
in the terminal. You do not need another invitation.

## Read from the desktop

Run these commands on the desktop. Use the name printed by `lantern devices`
if it differs from `laptop`.

```sh
lantern devices
lantern ls laptop:
lantern ls laptop:Share
lantern read laptop:notes.md --head 3
```

The first listing shows the shared folders. The second lists the files
in `Share`. The `read` command should print “Demo starts at 3 PM.”
To save a copy in your current directory, run `lantern get laptop:notes.md`.
If it already exists, use `lantern get laptop:notes.md copy.md`.

Run `lantern devices` in a terminal. **Access on this device** shows
what each paired device can do here. To check what you can do on the laptop,
run the command on the laptop and look for the desktop. Writes also require
the receiving daemon to allow them at the destination.

`connected` means a connection is open now. An idle device can show
`not connected` and still accept a transfer. If the daemon cannot report
the connection state, Lantern shows `unknown`. Listing devices does not
contact them.

Use `lantern trust list` for peer IDs and writable roots or `lantern discover`
for connection details. When piped or redirected, `lantern devices` prints
the same plain text as `lantern trust list` and skips the connection lookup.
`lantern devices --json` produces the same JSON as `lantern trust list --json`.

## Pair manually by peer ID

Both devices need a reachable route. If discovery fails, check the
[networking guide](networking.md) and verify each peer ID over a trusted
channel. Manual pairing grants access in one direction at a time. Replace
the uppercase placeholders below with the IDs from `lantern status`.

```sh
lantern status      # on the laptop:   peer: 12D3KooW...
lantern status      # on the desktop:  peer: 12D3KooW...

# on the desktop: know the laptop as "laptop"
lantern trust add LAPTOP_PEER_ID laptop

# on the laptop: know the desktop as "desktop" and allow it to read here
lantern trust add DESKTOP_PEER_ID desktop
```

The second `trust add` is what allows the desktop to read the laptop. The first
gives the laptop the same access to the desktop, and gives the desktop the name
it can use to dial.

For automated pairing over SSH or separate command channels, see the
[agent guide](agents.md#noninteractive-setup-for-agents).

[Back to Lantern](../README.md)
