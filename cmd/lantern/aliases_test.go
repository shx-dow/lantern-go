package main

import (
	"strings"
	"testing"
)

func TestParseArgsCommandNamesAndArguments(t *testing.T) {
	for _, c := range []struct {
		name    string
		args    []string
		wantCmd string
		wantPos []string
		wantErr bool
	}{
		{name: "ls alone", args: []string{"ls"}, wantCmd: "ls"},
		{name: "ls with a dir", args: []string{"ls", "notes"}, wantCmd: "ls", wantPos: []string{"notes"}},
		{name: "devices", args: []string{"devices"}, wantCmd: "devices"},
		{name: "devices with an argument", args: []string{"devices", "extra"}, wantErr: true},
		// A command name is not a word that turns up anywhere.
		{name: "device word as an argument", args: []string{"send", "devices"}, wantCmd: "send", wantPos: []string{"devices"}},
		{name: "device word under trust", args: []string{"trust", "devices"}, wantCmd: "trust", wantPos: []string{"devices"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			opts, err := parseArgs(c.args)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parseArgs(%v) accepted arguments it should refuse", c.args)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if opts.command != c.wantCmd {
				t.Errorf("command = %q, want %q", opts.command, c.wantCmd)
			}
			if strings.Join(opts.positional, " ") != strings.Join(c.wantPos, " ") {
				t.Errorf("positional = %v, want %v", opts.positional, c.wantPos)
			}
		})
	}
}

func TestCommandHelpNamesTheCommand(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"help", "ls"}, "lantern ls"},
		{[]string{"ls", "--help"}, "lantern ls"},
		{[]string{"help", "put"}, "lantern put"},
		{[]string{"put", "--help"}, "lantern put"},
		{[]string{"help", "devices"}, "lantern devices"},
		{[]string{"devices", "--help"}, "lantern devices"},
	} {
		stdout, stderr, code := runCLI(t, c.args...)
		if code != 0 {
			t.Fatalf("lantern %v exited %d\nstdout: %s\nstderr: %s", c.args, code, stdout, stderr)
		}
		if out := stdout + stderr; !strings.Contains(out, c.want) {
			t.Errorf("lantern %v did not name %q:\n%s", c.args, c.want, out)
		}
	}
}

func TestTopLevelHelpListsCommands(t *testing.T) {
	stdout, stderr, code := runCLI(t, "help")
	if code != 0 {
		t.Fatalf("lantern help exited %d\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	out := stdout + stderr
	for _, want := range []string{"ls [dir|device:[dir]]", "devices"} {
		if !strings.Contains(out, want) {
			t.Errorf("top-level help does not list %q:\n%s", want, out)
		}
	}
}

func TestLsListsTheDaemonsFiles(t *testing.T) {
	d := newFakeDaemon(t)

	stdout, stderr, code := drive(t, d, "ls")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "notes.md") {
		t.Errorf("ls output is missing the file the daemon sent:\n%s", stdout)
	}
	if !requested(d, "GET /v1/files") {
		t.Errorf("ls did not ask the daemon for files: %v", d.called())
	}
}

func requested(d *fakeDaemon, want string) bool {
	for _, r := range d.called() {
		if r == want {
			return true
		}
	}
	return false
}
