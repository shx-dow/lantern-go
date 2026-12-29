package main

import (
	"strings"
	"testing"
)

// everyCommand is the full set the binary advertises. The help tests run the
// built binary because routing happens in main, not in parseArgs.
var everyCommand = []string{
	"connect", "disconnect",
	"send", "receive", "status", "list", "peers", "discover", "devices", "trust",
	"ls", "files", "remote-files", "get", "put", "push", "pair", "setup", "onboard", "service", "identity", "daemon", "mcp", "doctor", "version", "help",
}

// TestEveryCommandHelpExitsZeroAndNamesTheCommand is the control for
// consistent help. Before this change:
//
//   - `daemon --help` and `doctor --help` printed usage but exited 1, because
//     flag.ErrHelp was reported as an error.
//   - `mcp --help` started the server and printed nothing.
//   - `send --help` treated --help as the path to share.
//   - `trust --help` treated --help as a trust subcommand.
//   - `version --help` printed the version instead of help.
//
// Every one of them now prints that command's usage and exits 0.
func TestEveryCommandHelpExitsZeroAndNamesTheCommand(t *testing.T) {
	check := func(cmd, flag string) {
		t.Run(cmd+"/"+flag, func(t *testing.T) {
			stdout, stderr, code := runCLI(t, cmd, flag)
			if code != 0 {
				t.Fatalf("lantern %s %s exited %d\nstdout: %s\nstderr: %s",
					cmd, flag, code, stdout, stderr)
			}
			if out := stdout + stderr; !strings.Contains(out, "lantern "+cmd) {
				t.Fatalf("lantern %s %s did not print that command's usage:\n%s",
					cmd, flag, out)
			}
		})
	}
	for _, cmd := range everyCommand {
		check(cmd, "--help")
	}
	// Cover short help in the generic parser, the owned-command help
	// helper, and the daemon and doctor flag sets.
	for _, cmd := range []string{"status", "mcp", "daemon", "doctor"} {
		check(cmd, "-h")
	}
}

// The default help is the short list of common commands and examples. It is
// deliberately small, so pin the exact copy rather than only checking that
// some words appear.
func TestDefaultHelpIsTheCommonCommandsList(t *testing.T) {
	want := strings.ReplaceAll(`usage: lantern [flags] <command> [args]

  devices:
    setup                        configure and start this device
    pair [invitation]            create or accept a pairing invitation
    devices                      show paired devices, connections and local access

  shared files:
    ls [dir|device:[dir]]        list local or paired device shares
    find <device>:[dir] <glob>   search by filename
    grep <device>:[dir] <text>   search file contents
    read <device>:<path>         preview text with --head, --tail or --lines
    get <device>:<path> [dest]   copy a file from a paired device
    put <local> <device>:<path>  copy a file or directory to a paired device

  share by code:
    send <path>                  create a share code for a file or directory
    receive <code> [output-dir]  download a share by code

  tools:
    connect <client>             set up an AI client (undo with disconnect)
    mcp                          run the stdio server or see lantern mcp setup
    doctor                       check this device and suggest fixes

examples:
  lantern ls desktop:
  lantern find desktop: "*.pdf"
  lantern read desktop:notes.md --head 10
  lantern get desktop:notes.md
  lantern send ./photo.jpg

  lantern help <command>         show usage and options for one command
  lantern help all               list all commands and common flags`, "\r\n", "\n") + "\n"

	for _, args := range [][]string{{}, {"help"}, {"-h"}, {"--help"}} {
		stdout, stderr, code := runCLI(t, args...)
		if code != 0 {
			t.Fatalf("lantern %v exited %d\nstdout: %s\nstderr: %s", args, code, stdout, stderr)
		}
		got := strings.ReplaceAll(stdout+stderr, "\r\n", "\n")
		if got != want {
			t.Errorf("lantern %v output:\n%s\nwant:\n%s", args, got, want)
		}
	}
}

// The full help moved behind "help all"; every command and flag still has to
// be in it.
func TestHelpAllListsEveryCommand(t *testing.T) {
	for _, args := range [][]string{{"help", "all"}, {"--help", "all"}} {
		stdout, stderr, code := runCLI(t, args...)
		if code != 0 {
			t.Fatalf("lantern %v exited %d\nstdout: %s\nstderr: %s", args, code, stdout, stderr)
		}
		out := stdout + stderr
		for _, cmd := range everyCommand {
			if !strings.Contains(out, cmd) {
				t.Errorf("full help from lantern %v does not list %q:\n%s", args, cmd, out)
			}
		}
		for _, want := range []string{
			"help [command]", "flags:",
			"    devices                      show paired devices, connections and local access",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("full help from lantern %v does not contain %q:\n%s", args, want, out)
			}
		}
		for _, stale := range []string{"aliases:", "same as \"trust list\"", "commands, aliases and flags"} {
			if strings.Contains(out, stale) {
				t.Errorf("full help from lantern %v still contains %q:\n%s", args, stale, out)
			}
		}
	}
}

// The dedicated devices help and the old trust alias sentence are pinned
// because both are copy a person reads when deciding what a command does.
func TestDevicesHelpCopy(t *testing.T) {
	want := `lantern devices [--json]

List paired devices and the access each has on this device. The other
device controls what you can do there.

A connection is shown only while it is open. A device can be available
without an open connection. An unknown connection means Lantern could
not confirm its state. This command does not contact paired devices.

In a terminal, Lantern shows connection status. Piped or redirected output
uses the same format as lantern trust list.

Use lantern trust list for peer IDs and writable roots. Use lantern
discover for connection details.

Flags:
  --json    print the same JSON as lantern trust list --json
`
	for _, args := range [][]string{{"help", "devices"}, {"devices", "--help"}} {
		stdout, stderr, code := runCLI(t, args...)
		if code != 0 {
			t.Fatalf("lantern %v exited %d\nstdout: %s\nstderr: %s", args, code, stdout, stderr)
		}
		if got := stdout + stderr; got != want {
			t.Errorf("lantern %v help:\n%s\nwant:\n%s", args, got, want)
		}
	}

	stdout, stderr, code := runCLI(t, "help", "trust")
	if code != 0 {
		t.Fatalf("lantern help trust exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	out := stdout + stderr
	if !strings.Contains(out, "Use lantern devices for a summary of connections and access on this device.") {
		t.Errorf("trust help does not point at devices:\n%s", out)
	}
	if strings.Contains(out, `same as "lantern trust list"`) {
		t.Errorf("trust help kept the alias sentence:\n%s", out)
	}

	stdout, stderr, code = runCLI(t, "help", "help")
	if code != 0 {
		t.Fatalf("lantern help help exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	out = stdout + stderr
	if !strings.Contains(out, "list of commands and flags") || strings.Contains(out, "aliases") {
		t.Errorf("help help still mentions aliases:\n%s", out)
	}
}

// Every flag the global parser accepts is listed in help all, including the
// ones that used to live only in a command's own help.
func TestHelpAllListsGlobalFlags(t *testing.T) {
	stdout, stderr, code := runCLI(t, "help", "all")
	if code != 0 {
		t.Fatalf("lantern help all exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	out := stdout + stderr
	for _, flag := range []string{
		"-h", "--help", "--json", "--out", "--port", "--data-dir",
		"--daemon", "--daemon-url", "--daemon-token", "--token-file",
		"--tier", "--writable-roots", "--roots", "--ttl", "--check-peer",
		"--verify-read", "--probe-peers", "--overwrite",
	} {
		if !strings.Contains(out, flag) {
			t.Errorf("help all does not list %s:\n%s", flag, out)
		}
	}
	for _, want := range []string{
		"access tier for trust add",
		"comma-separated directories a paired device may write",
		"lifetime of a lantern pair invitation (default 10m)",
		"check an existing pairing by peer ID",
		"verify a read from a paired path",
		"real reachability checks in doctor",
		"replace an existing destination on push or put",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("help all does not contain the flag copy %q:\n%s", want, out)
		}
	}
}

func TestSetupCommandHelpNamesConfigOnly(t *testing.T) {
	for _, args := range [][]string{{"help", "setup"}, {"setup", "--help"}} {
		stdout, stderr, code := runCLI(t, args...)
		if code != 0 {
			t.Fatalf("lantern %v exited %d\nstdout: %s\nstderr: %s", args, code, stdout, stderr)
		}
		out := stdout + stderr
		if !strings.Contains(out, "--config-only") {
			t.Errorf("lantern %v help does not name --config-only:\n%s", args, out)
		}
	}
}

func TestListingHelpExplainsTheDirectoryMarker(t *testing.T) {
	for _, command := range []string{"files", "remote-files"} {
		t.Run(command, func(t *testing.T) {
			stdout, stderr, code := runCLI(t, "help", command)
			if code != 0 {
				t.Fatalf("exit %d: %s%s", code, stdout, stderr)
			}
			help := strings.Join(strings.Fields(stdout+" "+stderr), " ")
			if !strings.Contains(help, `ending in "/" is a directory`) {
				t.Errorf("help does not explain the trailing slash: %s", help)
			}
		})
	}
}

// `help trust` used to print the top-level usage, because only the subcommands
// with their own argument grammar had a usageFor entry.
func TestHelpTopicShowsThatCommandsUsage(t *testing.T) {
	for _, args := range [][]string{
		{"help", "trust"},
		{"--help", "trust"},
	} {
		stdout, stderr, code := runCLI(t, args...)
		if code != 0 {
			t.Fatalf("lantern %v exited %d\nstdout: %s\nstderr: %s", args, code, stdout, stderr)
		}
		out := stdout + stderr
		if !strings.Contains(out, "lantern trust") || !strings.Contains(out, "trust <command>") {
			t.Errorf("lantern %v did not print trust's usage:\n%s", args, out)
		}
	}
}

// Global flags before a command are accepted, so `--json daemon --help` reaches
// the daemon rather than being read as an unknown command.
func TestGlobalFlagsBeforeACommandReachItsHelp(t *testing.T) {
	for _, c := range []struct {
		args []string
		cmd  string
	}{
		{[]string{"--json", "daemon", "--help"}, "daemon"},
		{[]string{"--json", "mcp", "--help"}, "mcp"},
		{[]string{"--json", "version", "--help"}, "version"},
		{[]string{"--json", "doctor", "--help"}, "doctor"},
		{[]string{"--json", "status", "--help"}, "status"},
		// A value-taking flag must consume its value rather than reading it
		// as the command name.
		{[]string{"--out", "/tmp/inbox", "receive", "--help"}, "receive"},
		{[]string{"--out", "/tmp/inbox", "daemon", "--help"}, "daemon"},
	} {
		stdout, stderr, code := runCLI(t, c.args...)
		if code != 0 {
			t.Fatalf("lantern %v exited %d\nstdout: %s\nstderr: %s", c.args, code, stdout, stderr)
		}
		if out := stdout + stderr; !strings.Contains(out, "lantern "+c.cmd) {
			t.Errorf("lantern %v did not print %s's usage:\n%s", c.args, c.cmd, out)
		}
	}
}
