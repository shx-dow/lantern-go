package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// pairUsage is the help text for `lantern pair`, also shown by
// `lantern help pair`.
const pairUsage = `lantern pair [invitation|-] [--ttl DURATION]
lantern pair --check-peer PEER_ID [--verify-read PATH]

Pairs two devices with a single paste, in both directions.

On one device, "lantern pair" prints an invitation. Send it to the other
device however you like, and run "lantern pair <invitation>" there. Both
devices end up paired at tier "read", each named after the other's device
name, so "lantern get <name>:<path>" works without a rename.

An invitation is single use and expires -- ten minutes by default, --ttl to
change it (at most 24 hours). It is held in memory only, so restarting the
daemon invalidates any outstanding invitation, and it cannot grant writes:
write access remains a start-time decision on the serving device
(--allow-writes, --writable-dirs).

Both devices must be able to find each other: on a LAN through mDNS, or
across networks through the DHT. If they cannot -- a firewall, or no route
to a DHT peer -- "lantern trust add" with a peer ID from "lantern status"
can record a pairing. A reachable route is still required to read files.

Flags:
  --ttl DURATION   how long the invitation stays valid (default 10m)
  -                read one invitation line from stdin
  --check-peer ID  check an existing pairing by peer ID
  --verify-read PATH  verify the digest of a bounded read after pairing
  --json           machine-readable JSONL on stdout
`

// runPair prints an invitation, or redeems one. The daemon holds the
// invitation and makes the pairing decision; this only moves the string.
func runPair(c *lanternclient.Client, opts cliOptions) {
	enc := json.NewEncoder(os.Stdout)
	if len(opts.positional) > 1 || (opts.pairCheckPeer != "" && len(opts.positional) != 0) {
		fatal(opts.jsonOut, fmt.Errorf("usage: lantern pair [invitation]"))
	}

	if len(opts.positional) == 0 && opts.pairCheckPeer == "" {
		if opts.pairReadPath != "" {
			fatal(opts.jsonOut, errors.New("--verify-read requires an invitation or --check-peer"))
		}
		ttl := int64(opts.pairTTL / time.Second)
		if opts.pairTTL < 0 || (opts.pairTTL > 0 && ttl == 0) {
			fatal(opts.jsonOut, fmt.Errorf("--ttl must be a positive duration, such as 10m"))
		}
		inv, err := c.PairInvite(ttl)
		if err != nil {
			fatal(opts.jsonOut, err)
		}
		if opts.jsonOut {
			enc.Encode(inv)
			return
		}
		fmt.Println("Send this invitation to the other device. There, run:")
		fmt.Println("  lantern pair <invitation>")
		fmt.Println()
		fmt.Println(inv.Invitation)
		fmt.Println()
		if t, err := time.Parse(time.RFC3339, inv.ExpiresAt); err == nil {
			fmt.Printf("Single use. Expires at %s.\n", t.Local().Format("15:04"))
		} else {
			fmt.Printf("Single use. Expires at %s.\n", inv.ExpiresAt)
		}
		return
	}

	var res lanternclient.PairResult
	var err error
	if opts.pairCheckPeer != "" {
		res, err = existingPairing(c, opts.pairCheckPeer)
	} else {
		var invitation string
		invitation, err = readPairInvitation(opts.positional[0], os.Stdin)
		if err == nil {
			res, err = c.PairRedeem(invitation)
		}
	}
	if err != nil {
		fatal(opts.jsonOut, err)
	}
	if opts.pairReadPath != "" {
		err := verifyPairRead(context.Background(), c, res.PeerID, opts.pairReadPath)
		if opts.jsonOut {
			result := struct {
				lanternclient.PairResult
				Paired       bool   `json:"paired"`
				ReadVerified bool   `json:"read_verified"`
				ErrorCode    string `json:"error_code,omitempty"`
				Error        string `json:"error,omitempty"`
			}{PairResult: res, Paired: true, ReadVerified: err == nil}
			if err != nil {
				result.ErrorCode = "read_verification_failed"
				result.Error = err.Error()
			}
			if encodeErr := enc.Encode(result); encodeErr != nil {
				fatal(false, encodeErr)
			}
			if err != nil {
				exit(1)
			}
			return
		}
		if err != nil {
			fatal(false, fmt.Errorf("paired with %s; read verification failed: %w", res.PeerID, err))
		}
		fmt.Printf("paired with %s; verified a read of %s\n", res.PeerID, opts.pairReadPath)
		return
	}
	if opts.jsonOut {
		enc.Encode(res)
		return
	}
	name := res.DeviceName
	if name == "" {
		name = res.PeerID
	}
	fmt.Printf("paired with %s (%s) at tier %s\n", name, res.PeerID, res.Tier)
	if opts.pairCheckPeer == "" {
		fmt.Println("both devices are paired; try `lantern remote-files " + name + "`")
	}
}

func readPairInvitation(arg string, in io.Reader) (string, error) {
	if arg == "-" {
		line, err := bufio.NewReaderSize(in, 1024).ReadSlice('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", errors.New("could not read an invitation from stdin")
		}
		arg = string(line)
	}
	invitation := strings.TrimSpace(arg)
	if invitation == "" {
		return "", errors.New("pairing invitation is empty")
	}
	return invitation, nil
}

func existingPairing(c *lanternclient.Client, peerID string) (lanternclient.PairResult, error) {
	entries, err := c.TrustList()
	if err != nil {
		return lanternclient.PairResult{}, err
	}
	if entry, ok := findPairing(entries, peerID); ok {
		return lanternclient.PairResult{PeerID: entry.PeerID, DeviceName: entry.Alias, Tier: entry.Tier}, nil
	}
	return lanternclient.PairResult{}, fmt.Errorf("no local pairing for peer %s", peerID)
}

func findPairing(entries []lanternclient.TrustEntry, peerID string) (lanternclient.TrustEntry, bool) {
	for _, entry := range entries {
		if entry.PeerID == peerID {
			return entry, true
		}
	}
	return lanternclient.TrustEntry{}, false
}

func verifyPairRead(ctx context.Context, c *lanternclient.Client, peerID, path string) error {
	chunk, err := c.ReadContext(ctx, peerID, path, 0, 1)
	if err != nil {
		return err
	}
	if chunk.Offset != 0 || len(chunk.Data) > 1 || chunk.SHA256 != fmt.Sprintf("%x", sha256.Sum256(chunk.Data)) {
		return errors.New("read response did not match the requested range and sender digest")
	}
	return nil
}
