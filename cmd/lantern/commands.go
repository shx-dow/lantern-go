package main

import (
	"context"
	"fmt"
	"os"

	"github.com/shx-dow/lantern-go/internal/daemonapp"
	"github.com/shx-dow/lantern-go/internal/mcpserver"
	"github.com/shx-dow/lantern-go/internal/version"
)

// versionUsage is the help text for `lantern version`.
const versionUsage = `lantern version

Prints the version, commit, build date, Go toolchain, and platform of this
binary.
`

// pushFlags is the Flags block shared by push and put, so both commands
// document the same options.
const pushFlags = `Flags:
  --overwrite      replace an existing destination
  --json           machine-readable JSONL on stdout
  --daemon-url URL daemon to talk to (default http://127.0.0.1:43782)
`

type commandSpec struct {
	usage       string
	needsDaemon bool
	run         func(context.Context, []string) error
	ownHelp     bool
	leadingOnly bool
}

var commands = map[string]commandSpec{
	"connect":    clientCommand(false),
	"disconnect": clientCommand(true),
	"daemon": {usage: daemonapp.Usage, ownHelp: true, run: func(ctx context.Context, args []string) error {
		return daemonapp.Run(ctx, args, os.Stderr)
	}},
	// Doctor uses its own flags when it comes first, and the global parser
	// when flags precede it.
	"doctor": {usage: doctorUsage, ownHelp: true, leadingOnly: true, run: func(ctx context.Context, args []string) error {
		return runDoctor(ctx, args, os.Stdout)
	}},
	"mcp": {usage: mcpserver.Usage, run: func(ctx context.Context, args []string) error {
		return runMCP(ctx, args, os.Stdin, os.Stdout)
	}},
	"onboard": {usage: onboardUsage, run: func(ctx context.Context, args []string) error {
		return runOnboard(ctx, args, os.Stdout)
	}},
	"setup": {usage: setupUsage, run: func(ctx context.Context, args []string) error {
		return runSetupCommand(ctx, args, os.Stdin, os.Stdout)
	}},
	"identity": {usage: identityUsage, run: func(_ context.Context, args []string) error {
		return runIdentity(args, os.Stdin, os.Stdout, os.Stderr)
	}},
	"version": {usage: versionUsage, run: func(context.Context, []string) error {
		fmt.Println(version.Get())
		return nil
	}},
	"service": {usage: serviceUsage},
	"read":    {usage: readUsage, needsDaemon: true},
	"grep":    {usage: grepUsage, needsDaemon: true},
	"find":    {usage: findUsage, needsDaemon: true},
	"ls": {usage: `lantern ls [dir] [--json]
lantern ls <device>:[dir] [--json]

Use lantern ls to list local shares or lantern ls desktop: to list shares
on a paired device. To see a directory, run lantern ls desktop:projects.

Local listings use lantern files. Remote listings use lantern remote-files.
A single drive letter followed by a colon stays local. For a one-letter
device alias, use lantern remote-files <alias> [dir].
For a local path containing a colon, use lantern files <dir>.
`, needsDaemon: true},
	"devices": {usage: devicesUsage, needsDaemon: true},
	"send": {usage: `lantern send <path> [flags]

Shares a file or directory and prints a one-time code for the receiver. A
directory is sent as <name>.zip.

Flags:
  --json           machine-readable JSONL on stdout
  --daemon[=URL]   use lanternd instead of starting an in-process node
  --port N         in-process listen port (0 = random)
  --data-dir DIR   in-process local advertisement directory
`},
	"receive": {usage: `lantern receive <code> [output-dir] [flags]

Fetches the file behind a share code. The output directory defaults to the
current directory, or to --out DIR.

Flags:
  --out DIR        output directory (default ".")
  --json           machine-readable JSONL on stdout
  --daemon[=URL]   use lanternd instead of starting an in-process node
  --port N         in-process listen port (0 = random)
  --data-dir DIR   in-process local advertisement directory
`},
	"status": {usage: `lantern status [--json]

Prints the daemon's status. Always talks to lanternd.
`, needsDaemon: true},
	"list": {usage: `lantern list [transfers|history] [--json]

Lists the daemon's transfers, or its recent history. Always talks to lanternd.
`, needsDaemon: true},
	"peers": {usage: `lantern peers [--json]

Lists the devices currently connected to the daemon.
`, needsDaemon: true},
	"discover": {usage: `lantern discover [--json]

Prints this device, the devices paired with it, and the peers it is connected
to.

A paired device is listed even when it is not connected: pairing does not open
a connection, and Lantern dials when a command needs the device. "not
connected, no known address" means this device has never seen it on the
network -- check that both are on the same LAN, or pass --peer on the daemon.
`, needsDaemon: true},
	"trust": {usage: `lantern trust <command> [args] [flags]

Manages paired devices.

Commands:
  list                             paired devices
  add <peer-id> [alias]            pair a device, at --tier (default read)
  tier <peer-id|alias> T           change what a paired device may do
  roots <peer-id|alias> [dirs...]  confine a device's writes (omit dirs to clear)
  remove <peer-id|alias>           unpair a device

<peer-id> is the other device's ID, printed by "lantern status" there. A value
that is not a peer ID is refused rather than paired: an unreachable pairing
looks like a working one and is the harder problem to diagnose.

Flags:
  --tier T                access tier for trust add
  --writable-roots DIRS   comma-separated directories a paired device may write

Use lantern devices for a summary of connections and access on this device.
`, needsDaemon: true},
	"pair": {usage: pairUsage, needsDaemon: true},
	"files": {usage: `lantern files [dir] [--json]

Lists the daemon's shared roots, or the files under one.

With no dir, prints the roots themselves. With a dir, prints that directory:
a name ending in "/" is a directory, and "lantern get" copies files only.

Use lantern ls [dir] for the same local listing.
Use lantern files <dir> for local paths containing a colon.
`, needsDaemon: true},
	"remote-files": {usage: `lantern remote-files <peer-id|alias> [dir] [--json]

Lists a peer's shared roots, or the files under one of them.

With no dir, prints the roots the peer exposes. With a dir, prints that
directory: a name ending in "/" is a directory, and "lantern get" copies
files only.

For a one-letter alias, use lantern remote-files <alias> [dir] because
lantern ls treats a drive letter followed by a colon as local.
`, needsDaemon: true},
	"get": {usage: `lantern get <device>:<path> [dest] [--json]

Copies one file from a paired device. <device> is a paired alias or a peer ID;
<path> is resolved by that device inside its shared dirs, so a name a listing
printed works as typed.

[dest] may be a file name, an existing directory (the remote name is used
inside it), or omitted to write into the current directory. An existing file is
never replaced; the download refuses instead. The destination directory must
already exist, and the new file inherits its permissions.

Every chunk is checked against the digest the sending device computed before
anything is placed, so a corrupted or truncated copy leaves nothing behind.

Flags:
  --json           machine-readable JSONL on stdout
  --daemon-url URL daemon to talk to (default http://127.0.0.1:43782)
`, needsDaemon: true},
	"push": {usage: `lantern push <device>:<path> <local> [--overwrite] [--json]

Copies one local file or directory onto a paired device. <device> is a paired
alias or a peer ID, <path> is the destination there, and <local> is the source
on this device. The receiving device must have paired this one at tier
"read-write"; nothing is placed until the digest of what arrived is verified.

A directory is archived on this device and expanded on the receiver, creating
the tree there. An existing destination is refused unless --overwrite is
given, and overwriting a directory replaces the whole tree rather than merging
into it.

` + pushFlags, needsDaemon: true},
	"put": {usage: `lantern put <local> <device>:<path> [--overwrite] [--json]

Copy a file or directory to a paired device. Give the full destination name.
The receiver must allow writes and grant this device read-write access.

  lantern put ./main.go desktop:projects/main.go

This uses lantern push with the local source first. By default, an existing
destination stops the transfer. With --overwrite, a directory replaces the
entire destination tree.

` + pushFlags, needsDaemon: true},
	"help": {usage: `lantern help [command]

Run lantern help for common commands or lantern help all for the complete
list of commands and flags. Use lantern help get for an example
of command-specific help.
`},
}

// usageFor returns a command's help text.
func usageFor(name string) string {
	return commands[name].usage
}

func commandNeedsDaemon(name string) bool {
	return commands[name].needsDaemon
}
