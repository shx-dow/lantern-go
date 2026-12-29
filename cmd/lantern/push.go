package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// pushUsage is the one-line form repeated in errors, so a user who got the
// syntax wrong is shown the shape that works rather than only the failure.
const pushUsage = "usage: lantern push <device>:<path> <local> [--overwrite] (for example: lantern push laptop:notes.md ./notes.md)"

const putUsage = "usage: lantern put <local> <device>:<path> [--overwrite] (for example: lantern put ./main.go desktop:projects/main.go)"

// runPush copies one local file or directory to a paired device. The daemon
// does the archiving, dialing, verification, and placement; the CLI only maps
// the arguments onto one request.
func runPush(ctx context.Context, c *lanternclient.Client, opts cliOptions) {
	if len(opts.positional) != 2 {
		fatal(opts.jsonOut, fmt.Errorf("%s", pushUsage))
	}
	device, remotePath, err := parseDevicePath(opts.positional[0], pushUsage)
	if err != nil {
		fatal(opts.jsonOut, err)
	}
	pushLocal(ctx, c, opts, device, remotePath, opts.positional[1])
}

// runPut is push with the local source written first.
func runPut(ctx context.Context, c *lanternclient.Client, opts cliOptions) {
	if len(opts.positional) != 2 {
		fatal(opts.jsonOut, fmt.Errorf("%s", putUsage))
	}
	local := opts.positional[0]
	device, remotePath, err := parseDevicePath(opts.positional[1], putUsage)
	if err != nil {
		fatal(opts.jsonOut, err)
	}
	pushLocal(ctx, c, opts, device, remotePath, local)
}

func pushLocal(ctx context.Context, c *lanternclient.Client, opts cliOptions, device, remotePath, local string) {
	res, err := c.PushContext(ctx, device, opts.daemonPath(local), remotePath, opts.overwrite)
	if err != nil {
		fatalCommand(opPush, opts, err)
	}
	if opts.jsonOut {
		out := map[string]any{
			"type":         "push",
			"device":       res.Device,
			"remote_path":  res.RemotePath,
			"bytes":        res.Bytes,
			"sha256":       res.SHA256,
			"local_sha256": res.LocalSHA256,
		}
		if len(res.Entries) > 0 || res.Truncated {
			out["entries"] = len(res.Entries)
		}
		if res.Truncated {
			out["truncated"] = true
		}
		_ = json.NewEncoder(os.Stdout).Encode(out)
		return
	}
	if res.Truncated {
		fmt.Printf("pushed %s to %s:%s (%d bytes sent, partial receipt with %d entries)\n",
			local, device, res.RemotePath, res.Bytes, len(res.Entries))
		return
	}
	if len(res.Entries) > 0 {
		fmt.Printf("pushed %s to %s:%s (%d entries, %d bytes sent)\n",
			local, device, res.RemotePath, len(res.Entries), res.Bytes)
		return
	}
	fmt.Printf("pushed %s to %s:%s (%d bytes)\n", local, device, res.RemotePath, res.Bytes)
}
