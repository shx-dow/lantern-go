# Lantern

Choose which folders to share across your devices. Search and preview
files from your terminal or ask your AI agent through MCP. Use the CLI
to save a verified copy. No Lantern account or cloud drive required.

```sh
lantern read laptop:notes.md --head 3
```

**Pre-alpha.** Alpha builds are experimental and have no compatibility
guarantee. Check `lantern help all` for the commands available in your build.

Planning to test alpha.9? See the [ten-minute walkthrough](docs/alpha-testing.md)
and [known limitations](docs/alpha9-release-notes.md#known-limitations).

## When to use Lantern

After pairing, use a device name and a path inside a shared folder.

| Task | Try it from your terminal |
| --- | --- |
| Debug a failed build on your workstation | `lantern grep workstation:logs "build failed" --ignore-case` |
| Check the latest entries in a laptop log | `lantern read laptop:app.log --tail 20` |
| Find a report on your desktop and copy the one you need | `lantern find desktop: "*.pdf"` then `lantern get desktop:report.pdf` |

Lantern requests files on demand. Both devices must be online and able to
reach each other. It doesn't provide a general-purpose VPN or keep folders
in sync. You can [connect an AI agent](#use-it-from-an-agent) once the
same commands work in your terminal.

## Install

Install the same build on both devices. These examples describe this
checkout. Older [release archives](https://github.com/shx-dow/lantern-go/releases)
may have different commands. Check `lantern version` and `lantern help`
on each machine.

- From source, run `go install ./cmd/lantern` in the repository with Go 1.26
  and put the Go binary directory on your PATH.
- For a release, [verify and install a package or archive](docs/installation.md)
  for Linux, macOS or Windows. Keep the executable in a permanent location
  on your PATH. The binaries are unsigned.

Before upgrading, read the [upgrade and rollback steps](SECURITY.md#upgrade-and-rollback).

## Pair two devices, then read a file

Start with two machines online on the same network. This example shares
one folder on the laptop and none on the desktop.

**1. Set up both devices.** On the laptop, create a folder called
`Share` and save a text file named `notes.md` containing “Demo starts at 3 PM.”
Keep other files out of this folder. Run this on each machine.

```sh
lantern setup
```

On the laptop, enter `laptop` as the name and the full path to `Share`.
On the desktop, enter `desktop` and leave the folder prompt blank.
Review the settings and confirm. Setup starts the background service.

**2. On the laptop**, create a private, single-use invitation.

```sh
lantern pair
```

**3. On the desktop**, run this within ten minutes.

```sh
lantern pair -
```

At the prompt, paste the full `lantern pair` command from the laptop and
press Enter. If your build waits silently, paste only the invitation
starting with `lantern-pair1.` instead. Keep it private.

**4. On the desktop**, preview the note.

```sh
lantern read laptop:notes.md --head 3
```

If you see “Demo starts at 3 PM.”, the read worked. To save a copy, run
`lantern get laptop:notes.md`. If the name differs, substitute the one
shown by `lantern devices`. See the [pairing guide](docs/quickstart.md)
for existing setups and manual pairing.

## Common commands

| What you want to do | Command |
| --- | --- |
| List folders shared here | `lantern ls` |
| Browse a paired device | `lantern ls desktop:projects` |
| Download under a different name | `lantern get laptop:notes.md copy.md` |
| Upload after granting write access | `lantern put ./main.go desktop:projects/main.go` |
| Share with an unpaired device | `lantern send ./photo.jpg` |
| Accept a share code | `lantern receive <code>` |
| Diagnose this device | `lantern doctor` |
| List commands and common flags | `lantern help all` |
| Check flags for one command | `lantern help setup` |

See [file transfers](docs/transfers.md) for directories, share codes and
overwrite behavior, or the [CLI reference](docs/cli.md) for scripting.

## Use it from an agent

Once the read works in your terminal, run this on the machine with your
MCP client.

```sh
lantern connect
lantern connect codex
```

Choose `codex`, `claude`, `cursor` or `opencode`. Review the file and confirm
the change. For manual configuration or Claude Desktop, run `lantern mcp setup`.
Start a new session and try this request.

> Use Lantern to check notes.md on my laptop. When does the demo start?

Your MCP client receives the text and may send it to a model provider.
Check its data settings before sharing sensitive files.
The [AI agent guide](docs/agents.md) covers verification and SSH onboarding.

## Permissions

A new pairing lets **both devices read all files in each other's shared
folders** until you revoke access. Share only the folders you intend to
expose. On each machine, `lantern devices` shows what others can do there.

Writes are off by default. The receiver must enable writes and grant the
sender `read-write` access. The write path has had no independent audit.
Read [permissions](docs/permissions.md) before enabling uploads. See
[configuration](docs/configuration.md) for startup settings and identity backups.

## Current limitations

A pairing persists even when the devices cannot reach each other. An idle
device can show `not connected`. Run `lantern doctor --probe-peers` to try
connecting. See [troubleshooting](docs/troubleshooting.md) for failed reads
and uploads.

### Static peers

Discovery can fail on networks that block multicast or when the
[known discovery issue](SECURITY.md#dependency-advisory-review) applies.
For a known device with a reachable address, follow the
[static peer instructions](docs/networking.md#static-peers).

## Development

See the [daemon API](docs/daemon-api.md), [OpenAPI contract](api/openapi.yaml)
and [contributor guide](https://github.com/shx-dow/lantern-go/blob/main/CONTRIBUTING.md).
Report suspected vulnerabilities [privately](SECURITY.md#reporting-a-vulnerability).

## Licence

MIT. See [LICENSE](LICENSE).
