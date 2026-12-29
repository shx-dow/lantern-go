# Lantern v0.1.0-alpha.9

Search and preview files on a paired computer from your terminal or AI
agent. Use `lantern get` when you want a verified local copy. This is an
experimental build. Start with a folder of disposable files.

[Install and verify](https://github.com/shx-dow/lantern-go/blob/main/docs/installation.md) ·
[Ten-minute trial](https://github.com/shx-dow/lantern-go/blob/main/docs/alpha-testing.md) ·
[Upgrade from alpha.8](https://github.com/shx-dow/lantern-go/blob/main/docs/alpha9-upgrade.md)

## What changed since alpha.8

- **Pairing and setup.** Guided setup shows what you share. Run
  `lantern pair -` in a terminal on the second machine and paste the
  printed command at the prompt. Pairing checks access to shared folders.
  For unattended setup, see the [SSH onboarding guide](https://github.com/shx-dow/lantern-go/blob/main/docs/agents.md#noninteractive-setup-for-agents).
- **File access.** Browse with `ls`, search filenames with `find`, search
  literal text with `grep` and preview lines with `read`. Use `put` for
  authorized uploads. The built-in browser sharing page has been retired.
- **AI clients.** Preview local registration with `lantern connect codex --dry-run`.
  Codex, Claude Code, Cursor and OpenCode have setup helpers. Use
  `disconnect` to remove a matching entry. MCP supports file search and
  line previews alongside byte reads. A client may send results to its
  model provider.
- **Reliability.** LAN discovery refreshes after idle periods and address
  changes. Downloads spanning multiple ranges verify a whole-file digest.
  Directory replacement has crash recovery. If an upload is unconfirmed,
  inspect the receiver before retrying.
- **Credentials and packaging.** Regenerating an empty daemon token now
  uses private file replacement. Alongside six archives, the build produces
  Debian packages, local WinGet manifests and a Homebrew formula. These
  files do not imply package catalog availability.

## Try it

With a paired device named `laptop` sharing a folder containing `notes.md`:

```sh
lantern find laptop: "*.md"
lantern grep laptop: "demo" --ignore-case --glob "*.md"
lantern read laptop:notes.md --head 3
```

## Known limitations

- Both devices need to be online and reachable. [GO-2024-3218](https://pkg.go.dev/vuln/GO-2024-3218)
  remains reachable in the discovery dependency. A known peer can be
  online yet undiscoverable. See [static peers](https://github.com/shx-dow/lantern-go/blob/main/docs/networking.md#static-peers).
- For fresh mixed-version pairing, **invite from alpha.8 and redeem on
  alpha.9**. The reverse direction failed without static peers. Existing
  pairings survived the upgrade trials.
- Search is bounded. Check incomplete-result warnings before concluding
  a file or line is missing. Content search reads up to 1 MiB per file
  and 8 MiB total. It skips binary data.
- New pairings grant mutual read access to shared folders. Writes require
  explicit grants and have not been independently audited.
- Binaries are unsigned and macOS builds are not notarized. Packaged
  runtime trials covered Windows 11 and Ubuntu under WSL on amd64 on
  one host. Physical-device networks, macOS, ARM64, Windows sign-in
  startup and native Homebrew and WinGet installs remain unverified.
  See the [trial report](https://github.com/shx-dow/lantern-go/blob/main/docs/alpha9-install-trials.md).

[Report a bug](https://github.com/shx-dow/lantern-go/issues/new?template=bug_report.yml) ·
[Share feedback](https://github.com/shx-dow/lantern-go/issues/new?template=onboarding_feedback.yml) ·
[Report a vulnerability privately](https://github.com/shx-dow/lantern-go/security/advisories/new)
