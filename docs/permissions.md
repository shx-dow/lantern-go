# Control access to files

## Read access

A new invitation pairs the devices in both directions. Each can read all
files under the other's shared directories. Pairing leaves existing grants
unchanged. On the device serving files, run `lantern devices` for a summary
or `lantern trust list` for peer IDs and writable roots. Change shared folders
with `lantern setup`, then restart the daemon.

Pairings persist. To remove a device's access here, run
`lantern trust remove PEER_ID` with its verified ID. Remove the opposite
pairing on the other machine if neither device should retain access.

## Allow uploads to one folder

Writes require both a daemon configured with `--allow-writes` and a
`read-write` grant for the sender. Without `--writable-dirs`, the daemon
uses the shared directories as writable roots. The write path has had no
independent audit.

On the laptop, create an empty `Inbox` folder in your home directory.
These examples use a POSIX shell. Choose one startup method. Installing
the service again replaces its flags, so include any flags you need to keep.

```sh
# on the laptop, if it runs as a service:
lantern service install --allow-writes --writable-dirs ~/Inbox

# or, for a foreground daemon:
lantern daemon --allow-writes --writable-dirs ~/Inbox
```

After the new settings are active, grant the paired desktop access on the
laptop. Set the folder restriction before enabling writes for this device.

```sh
lantern trust roots desktop ~/Inbox
lantern trust tier desktop read-write
lantern trust list
```

On the desktop, upload a local file.

```sh
lantern put ./notes.md laptop:notes.md
```

The receiving daemon resolves a relative destination under its first
writable root. Here the result is `~/Inbox/notes.md` on the laptop.
Check the file on the laptop. A writable directory need not be shared
for reading. See [transfers](transfers.md) for overwrite behavior.

## Revoke write access

To revoke a peer's write access on the receiving device, run
`lantern trust tier desktop read` (replace `desktop` with the peer's name).
Unpairing or changing that peer's writable roots also invalidates pending
pushes. The receiver may finish receiving the bytes, but refuses to publish
them and reports the refusal to the sender. Restoring access requires a
fresh push. If final placement has already begun, it finishes before the
permission change returns. Revocation does not undo a completed write.

For access boundaries and private reporting, see the
[security policy](../SECURITY.md).

[Back to Lantern](../README.md)
