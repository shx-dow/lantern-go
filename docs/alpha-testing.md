# Try Lantern in ten minutes

Can you find and read a note on another computer without copying the
folder? Try this with two computers you control on the same trusted LAN.
Use disposable data. Read the [known limitations](alpha9-release-notes.md#known-limitations)
first. If you already use Lantern, see the [upgrade guide](alpha9-upgrade.md).

## Minutes 0–3 · Install and verify

Start a timer before downloading. [Install and verify](installation.md)
the same alpha build on both computers. Check `lantern version` on each.
Use the published tag that matches your download. If verification fails,
stop. If ten minutes pass at any stage, note where you got to, even if you
decide to continue.

On the laptop, create a new folder named `Share`. Save a plain text file
named `notes.md` inside it containing only “Demo starts at 3 PM.”

## Minutes 3–5 · Set up

Run `lantern setup` on each machine in a terminal. Name them `laptop`
and `desktop`. On the laptop, enter the full path to the new folder.
On the desktop, leave the folder prompt blank. Review the list and
sign-in startup settings before confirming. Pairing gives each computer
read access to everything shared by the other.

## Minutes 5–7 · Pair

On the laptop, run `lantern pair`. On the desktop, run `lantern pair -`
and paste the laptop's printed command **at the prompt**. Keep it private.
Look for the laptop and its shared folder in the result.

## Minutes 7–10 · Find and read

On the desktop, run the following commands.

```sh
lantern find laptop: "*.md"
lantern grep laptop: "demo" --ignore-case --glob "*.md"
lantern read laptop:notes.md --head 3
```

When you see “Demo starts at 3 PM.” in the preview, record the elapsed
time. For a verified copy, run `lantern get laptop:notes.md` from an
empty directory and open the downloaded file.

If you get stuck, check `lantern devices` and `lantern doctor --probe-peers`
locally. If pairing succeeded but the folder check failed, check the laptop's
sharing settings and retry `lantern ls laptop:`. See [troubleshooting](troubleshooting.md).

Optional after the trial, preview agent setup with
`lantern connect codex --dry-run`. Review [agent permissions](agents.md)
before connecting. A client may send file contents to its model provider.

## Tell us what happened

[Answer the onboarding questions](https://github.com/shx-dow/lantern-go/issues/new?template=onboarding_feedback.yml)
even if you stopped early. What took the longest? What would you use
Lantern for, how often, and what do you do today? **After seven days**,
comment on the same issue with the number of days you used Lantern again,
the task you came back for or what kept you away.

[Report a bug](https://github.com/shx-dow/lantern-go/issues/new?template=bug_report.yml)
or [request a feature](https://github.com/shx-dow/lantern-go/issues/new?template=feature_request.yml).
Issues are public. Omit invitations, keys, tokens, IDs, addresses, private
names, paths, file contents and raw logs. [Report security concerns privately](https://github.com/shx-dow/lantern-go/security/advisories/new).

## Clean up

On each device, use `lantern trust list` to identify the other device
and run `lantern trust remove <peer-id>` with its ID. Clear the test
folder in setup and [restart the daemon](configuration.md#apply-name-and-folder-changes).
If you connected Codex, run `lantern disconnect codex` and restart the client.
Remove test files and copies. Follow the [uninstall instructions](installation.md)
to remove Lantern and its startup registration.
