package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"unicode"

	"github.com/shx-dow/lantern-go/internal/lineread"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
	"golang.org/x/term"
)

const readUsage = `lantern read <device>:<path> (--head N | --tail N | --lines START-END) [--json]

Preview UTF-8 text on a paired device. Lines start at 1 and include both endpoints.
  lantern read desktop:app.log --tail 100
  lantern read desktop:main.go --lines 50-120
  lantern read desktop:data.csv --head 20

Scans up to 8 MiB and returns up to 256 KiB. Use lantern get for complete files.
`

func registerReadFlags(fs *flag.FlagSet, opts *cliOptions) {
	for _, mode := range []string{"head", "tail", "lines"} {
		fs.Func(mode, "select lines", func(value string) error {
			if opts.read != nil {
				return fmt.Errorf("choose only one line selector")
			}
			s, err := lineread.Parse(mode, value)
			if err == nil {
				opts.read = &s
			}
			return err
		})
	}
}

func runRead(ctx context.Context, c *lanternclient.Client, opts cliOptions) {
	if len(opts.positional) != 1 || opts.read == nil {
		fatal(opts.jsonOut, fmt.Errorf("usage: lantern read <device>:<path> (--head N | --tail N | --lines START-END)"))
	}
	device, path, ok := parseLsTarget(opts.positional[0])
	if !ok || path == "" {
		fatal(opts.jsonOut, fmt.Errorf("specify a remote file such as desktop:app.log"))
	}
	result, err := lineread.Read(ctx, c, device, path, *opts.read)
	if err != nil {
		fatalCommand(opGet, opts, err)
	}
	if opts.jsonOut {
		err = json.NewEncoder(os.Stdout).Encode(result)
	} else {
		text := result.Content
		if term.IsTerminal(int(os.Stdout.Fd())) {
			text = strings.ReplaceAll(text, "\r\n", "\n")
			text = strings.Map(func(r rune) rune {
				if unicode.IsControl(r) && r != '\n' && r != '\t' {
					return '�'
				}
				return r
			}, text)
		}
		_, err = fmt.Fprint(os.Stdout, text)
	}
	if err != nil {
		fatal(opts.jsonOut, err)
	}
}
