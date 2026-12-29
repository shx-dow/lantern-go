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

func requested(d *fakeDaemon, want string) bool {
	for _, r := range d.called() {
		if r == want {
			return true
		}
	}
	return false
}
