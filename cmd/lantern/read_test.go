package main

import "testing"

func TestReadSelectors(t *testing.T) {
	for _, args := range [][]string{
		{"read", "desktop:log", "--lines", "2-4"},
		{"read", "--tail", "1", "desktop:log", "--json"},
		{"read", "desktop:log", "--head=4"},
	} {
		opts, err := parseArgs(args)
		if err != nil || opts.read == nil || len(opts.positional) != 1 || !commandNeedsDaemon(opts.command) {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{
		{"read", "desktop:log", "--head", "0"},
		{"read", "desktop:log", "--lines", "4-2"},
		{"read", "desktop:log", "--tail", "2", "--head", "2"},
	} {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
