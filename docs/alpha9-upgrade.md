# Upgrading from alpha.8 to alpha.9

Use this guide with the matching alpha.9 artifacts once available. For
a new installation, follow the [tester walkthrough](alpha-testing.md).
Earlier starting versions have no direct upgrade guarantee.

## Before replacing anything

1. On each machine, record `lantern version`, `lantern status`,
   `lantern trust list`, `lantern ls` and `lantern service status` privately.
   Keep the old executable, service arguments and any custom paths.
2. Finish transfers. Back up shared files separately. Export the
   [encrypted identity](configuration.md) to a private location outside
   shared folders. Keep the passphrase separate.
3. Stop the daemon and its automatic restart mechanism. Save a private
   snapshot of the complete state directory and configuration. An identity
   export omits the daemon token and machine settings. Never run the same
   identity on two machines at once.
4. [Verify the archive or package](installation.md) against the checksum
   list for the exact tag. Substitute `v0.1.0-alpha.9` in the examples.
   Stop if hashes differ or platform policy blocks the unsigned build.

## Upgrade one device at a time

Upgrade the sending side first if you use pushes. Keep writes paused while
versions differ. Replace the executable and follow the
[service instructions](installation.md) for your platform, including
re-registering changed paths. Restart the daemon even when its path stayed
the same. Restart MCP clients and check their executable paths too.

Confirm the CLI reports alpha.9, the daemon has the original peer ID and
the shared folders, tiers and writable roots match your records. Check a
known small file with `lantern get` in an empty directory before upgrading
the second device. Repeat in the opposite direction. Use matching builds
for normal operation.

Existing pairings should persist. If you must pair different builds, run
`lantern pair` on **alpha.8** and redeem on **alpha.9** with `lantern pair -`.
Paste only the invitation at the prompt. The reverse direction failed
without static peers. Check `lantern devices` before generating another
invitation. See [trial results](https://github.com/shx-dow/lantern-go/blob/main/docs/alpha9-install-trials.md).

## Roll back safely

**Do not start alpha.8 with unresolved directory replacement recovery.**
It cannot process the recovery journal. Use the newer daemon to finish
recovery first. If that fails, stop and preserve the state and candidate
trees for review. Do not delete the journal or retry a write blindly.

Once recovery is clear, stop Lantern and preserve the current state.
Restore the matching alpha.8 binary, configuration, service settings and
pre-upgrade snapshot. Keep peers disconnected until you reapply restrictions
or revocations made since the snapshot. Verify identity, access and a small
read again. Restoring state cannot reverse file transfers. Follow the
[rollback policy](../SECURITY.md#upgrade-and-rollback).
