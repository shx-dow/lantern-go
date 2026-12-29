package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/shx-dow/lantern-go/internal/filesearch"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const grepUsage = `lantern grep <device>:[dir] <text> [--glob PATTERN] [--ignore-case] [--limit N] [--json]

Search UTF-8 files recursively for literal text. Each matching line appears once.
  lantern grep desktop:projects "TODO" --glob "*.go"
  lantern grep desktop:logs "connection refused" --ignore-case

Returns up to 50 matching lines by default (maximum 200). Reads up to
1 MiB per file and 8 MiB total from at most 100 nonempty files.
`

func runGrep(ctx context.Context, c *lanternclient.Client, opts cliOptions) {
	if len(opts.positional) != 2 {
		fatal(opts.jsonOut, fmt.Errorf("usage: lantern grep <device>:[dir] <text>"))
	}
	o := opts.grep
	var ok bool
	o.Device, o.Dir, ok = parseLsTarget(opts.positional[0])
	if !ok {
		fatal(opts.jsonOut, fmt.Errorf("use a paired device and colon, such as desktop:projects"))
	}
	o.Query = opts.positional[1]
	result, err := filesearch.Grep(ctx, c, o)
	if err != nil {
		fatalCommand(opRemoteFiles, opts, err)
	}
	if opts.jsonOut {
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			fatal(true, err)
		}
		return
	}
	for _, m := range result.Matches {
		if _, err := fmt.Printf("%s:%d:%s\n", grepField(o.Device+":"+m.Path), m.Line, grepField(m.Text)); err != nil {
			fatal(false, err)
		}
	}
	if result.BinarySkipped > 0 {
		fmt.Fprintf(os.Stderr, "Skipped %d binary or non-UTF-8 files.\n", result.BinarySkipped)
	}
	if result.Truncated {
		fmt.Fprintln(os.Stderr, "Results may be incomplete. Narrow the directory or use --glob.")
	}
}

func grepField(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\t' }) >= 0 {
		return strconv.Quote(s)
	}
	return s
}
