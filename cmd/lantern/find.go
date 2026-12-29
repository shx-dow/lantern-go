package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/shx-dow/lantern-go/internal/filesearch"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const findUsage = `lantern find <device>:[dir] <glob> [--json]

Search readable folders recursively by filename. Quote the case-sensitive glob.
  lantern find desktop: "*.pdf"
  lantern find desktop:projects "*.log" --since 2026-01-01 --limit 10

  --since YYYY-MM-DD   modified on or after this UTC date
  --before YYYY-MM-DD  modified before this UTC date
  --min-bytes N        include files at least N bytes long
  --max-bytes N        include files at most N bytes long
  --limit N            return up to N files (default 50, maximum 200)
`

func registerFindFlags(fs *flag.FlagSet, o *filesearch.Options) {
	fs.IntVar(&o.Limit, "limit", filesearch.DefaultLimit, "maximum matches")
	fs.StringVar(&o.Since, "since", "", "earliest modification date")
	fs.StringVar(&o.Before, "before", "", "exclusive modification date")
	bytesFlag := func(dst **int64) func(string) error {
		return func(s string) error {
			n, err := strconv.ParseInt(s, 10, 64)
			if err == nil {
				*dst = &n
			}
			return err
		}
	}
	fs.Func("min-bytes", "minimum size", bytesFlag(&o.MinBytes))
	fs.Func("max-bytes", "maximum size", bytesFlag(&o.MaxBytes))
}

func runFind(ctx context.Context, c *lanternclient.Client, opts cliOptions) {
	if len(opts.positional) != 2 {
		fatal(opts.jsonOut, fmt.Errorf("usage: lantern find <device>:[dir] <glob>"))
	}
	o := opts.find
	var ok bool
	o.Device, o.Dir, ok = parseLsTarget(opts.positional[0])
	if !ok {
		fatal(opts.jsonOut, fmt.Errorf("use a paired device and colon, such as desktop:projects"))
	}
	o.Pattern = opts.positional[1]
	result, err := filesearch.Find(ctx, c, o)
	if err != nil {
		fatalCommand(opRemoteFiles, opts, err)
	}
	if opts.jsonOut {
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			fatal(true, err)
		}
		return
	}
	for _, f := range result.Files {
		target := o.Device + ":" + f.Path
		if strings.IndexFunc(target, unicode.IsControl) >= 0 {
			target = strconv.Quote(target)
		}
		fmt.Println(target)
	}
	if result.Truncated {
		fmt.Fprintln(os.Stderr, "Results may be incomplete. Try a narrower directory or increase --limit.")
	}
}
