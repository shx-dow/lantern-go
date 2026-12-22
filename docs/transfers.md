# Transfer files

## Browse and download

After [pairing](quickstart.md), try these commands on the desktop.

```sh
lantern ls
lantern ls laptop:
lantern ls laptop:Share
lantern get laptop:notes.md
```

Use `lantern ls` to see your own shared roots. To browse a paired device,
put its alias or peer ID before the colon. For example, `lantern ls desktop:projects`
lists the same directory as `lantern remote-files desktop projects`.

Two cases need an explicit command.

- A drive letter followed by a colon stays local. For a one-letter device
  alias, use `lantern remote-files <alias> [dir]`, for example
  `lantern remote-files x projects`.
- For a local path containing a colon, use `lantern files <dir>` so Lantern
  treats the whole path as local.

`lantern get <device>:<path>` takes the alias from pairing or a peer ID. The
path is resolved by the serving device inside its shared dirs, so a name a
listing printed works as typed. `[dest]` may name a file or an existing
directory, and is the current directory when omitted. An existing file is
never replaced, and the destination directory must already exist.

A bare shared folder name addresses the folder.
For a file inside it, give the path relative to that folder. If several
roots contain the same name, use the full path on the serving device.
Lantern verifies each chunk before placing the file.

## Upload a file or directory

First [enable writes](permissions.md#allow-uploads-to-one-folder) on the
receiver. These examples assume a `projects` directory inside the desktop's
first writable root.

```sh
lantern put ./main.go desktop:projects/main.go
lantern put ./src desktop:projects/src
```

`lantern put` takes the local source first. The equivalent command with the
destination first is `lantern push desktop:projects/main.go ./main.go`.
Both commands copy a file or a whole directory. Give the full destination
name. If it already exists, the transfer fails unless you pass `--overwrite`.
Overwriting a directory replaces its entire tree.

If Lantern cannot confirm a `put` or `push`, the receiving device may
already have saved the data. **Check the destination before retrying.**
Compare the file or directory on the receiving device with the source.
A missing receipt alone is no reason to use `--overwrite`.

## Share by code

Use a share code when you want to send one file or directory without
pairing. Run `lantern send ./photo.jpg` on the sender and keep it running.
Pass the printed code privately to the recipient. Anyone with the code can
use it. On the receiver, replace CODE with the code you received.

```sh
lantern receive CODE
```

The default output directory is the current directory. Use
`lantern receive CODE --out ./inbox` to choose another one. A directory
sent this way arrives as a ZIP file. A code from a paired device can use
the paired read path.

## Where paths resolve

With a loopback daemon (for example, `localhost` or `127.0.0.1`), relative
sources for `put`, `push` and daemon-backed `send` start in the directory where you
run `lantern`. The same applies to the output directory for daemon-backed
`receive`, which defaults to that directory. With a non-loopback daemon URL
set via `--daemon-url`, `--daemon=URL`, or `LANTERND_URL`, these paths pass
through unchanged and resolve on the daemon host. The `device:path` destination
for `put` and `push` always belongs to the paired device.

See the [daemon API](daemon-api.md) for reads and uploads from applications.

[Back to Lantern](../README.md)
