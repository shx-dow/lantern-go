# Troubleshoot Lantern

## Check the device and path

If Lantern cannot find a device, run `lantern devices` to check its name.
For a missing file, list the other device's shared folders with
`lantern ls desktop:`, replacing `desktop` with its name. If the other
device denies access, run `lantern devices` there to see what it allows
this device to do.

An empty root listing means the other device returned no shared folders.
Run `lantern ls` there, review `lantern setup` and restart the daemon after
changing shared folders. If pairing succeeded but the folder check failed,
retry the listing without creating a new invitation.

If `get` refuses an existing file, choose a fresh name in an existing folder.
For a refused upload, check [both write permissions](permissions.md).

If Lantern cannot confirm a `put` or `push`, the receiving device may
already have saved the data. **Check the destination before retrying.**
Compare the file or directory on the receiving device with the source.
A missing receipt alone is no reason to use `--overwrite`.

## Check the daemon and network

For daemon or connection problems, start with `lantern doctor`. Its checks
are read-only.

```sh
lantern doctor                   # or: lantern --daemon-url http://127.0.0.1:43792 doctor
lantern doctor --probe-peers     # also dial each paired device
lantern doctor --json            # for agents
```

It reports on the daemon and its token, whether an advertised address is
actually dialable from another machine, whether the p2p port is pinned, whether
multicast leaves the host, and whether each paired device has a known address.
Add `--probe-peers` to dial each paired device and report reachability. It exits
non-zero when a check fails, so it works as a CI gate.

An idle paired device or a silent mDNS check can produce a warning even
when the setup works.

Check `lantern service status` and [startup settings](configuration.md#run-at-sign-in).
If multicast is blocked, see [static peers](networking.md#static-peers).
If only an MCP client fails, check the [agent setup](agents.md).

## Repair a configuration file

If `doctor` reports invalid JSON, make a private backup of the file it names
before editing it. Correct the syntax in the original file, keeping your
device name, shared folders and other settings. Run the same `lantern doctor`
command again, including `--config` if you used it. Confirm that the
`config` check passes before restarting the daemon.

`lantern setup --config-only --force` needs a valid file to preserve your
other settings. It cannot repair malformed JSON.

[Back to Lantern](../README.md)
