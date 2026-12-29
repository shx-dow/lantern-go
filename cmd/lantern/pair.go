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
	"unicode"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// pairUsage is the help text for `lantern pair`, also shown by
// `lantern help pair`.
const pairUsage = `lantern pair [invitation|-] [--ttl DURATION]
lantern pair --check-peer PEER_ID [--verify-read PATH]

Run lantern pair on one device. In a terminal, it prints a command to run
on the other device. Keep the invitation private. To keep it out of shell
history, run lantern pair - and paste the invitation at the prompt.
In a terminal, you can also paste the entire lantern pair command there.

A new pairing lets each device read the other's shared folders. Existing
permissions stay the same. Pairing never grants write access.

An invitation works once and expires after ten minutes by default. Use
--ttl to change its lifetime (up to 24 hours). Restarting the inviting
daemon cancels outstanding invitations.

After pairing in a terminal, Lantern checks the other device's shared
folders. If the check fails, the devices stay paired. Use lantern devices
to review the pairing or lantern ls <device>: to try listing folders again.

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

var (
	pairStdinIsTerminal  = func(f *os.File) bool { return setupStdinIsTerminal(f) }
	pairStdoutIsTerminal = func(f *os.File) bool { return setupStdoutIsTerminal(f) }
	pairRootsTimeout     = 5 * time.Second
)

// shouldGuidePair keeps the interactive copy for a plain run in a real
// terminal. Flags that scripts use, and any redirect, keep the existing
// non-interactive contract.
func shouldGuidePair(opts cliOptions, in, out *os.File) bool {
	if opts.jsonOut || opts.pairCheckPeer != "" || opts.pairReadPath != "" {
		return false
	}
	return pairStdinIsTerminal(in) && pairStdoutIsTerminal(out)
}

// runPairContext prints an invitation, or redeems one. The daemon holds the
// invitation and makes the pairing decision; this only moves the string.
func runPairContext(ctx context.Context, c *lanternclient.Client, opts cliOptions) {
	runPairWith(ctx, c, opts, os.Stdin, os.Stdout, shouldGuidePair(opts, os.Stdin, os.Stdout))
}

func runPairWith(ctx context.Context, c *lanternclient.Client, opts cliOptions, in io.Reader, out io.Writer, interactive bool) {
	interactive = interactive && !opts.jsonOut && opts.pairCheckPeer == "" && opts.pairReadPath == ""
	enc := json.NewEncoder(out)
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
			fatalCommand(opPair, opts, err)
		}
		if opts.jsonOut {
			enc.Encode(inv)
			return
		}
		if interactive {
			if err := printPairInvitation(out, inv); err != nil {
				fatal(false, err)
			}
			return
		}
		fmt.Fprintln(out, "Send this invitation to the other device. There, run:")
		fmt.Fprintln(out, "  lantern pair <invitation>")
		fmt.Fprintln(out)
		fmt.Fprintln(out, inv.Invitation)
		fmt.Fprintln(out)
		if t, err := time.Parse(time.RFC3339, inv.ExpiresAt); err == nil {
			fmt.Fprintf(out, "Single use. Expires at %s.\n", t.Local().Format("15:04"))
		} else {
			fmt.Fprintf(out, "Single use. Expires at %s.\n", inv.ExpiresAt)
		}
		return
	}

	var res lanternclient.PairResult
	var err error
	var invitation string
	if opts.pairCheckPeer != "" {
		res, err = existingPairing(c, opts.pairCheckPeer)
	} else {
		if interactive && opts.positional[0] == "-" {
			invitation, err = promptPairInvitation(in, out)
		} else {
			invitation, err = readPairInvitation(opts.positional[0], in)
		}
		if err == nil {
			res, err = c.PairRedeem(invitation)
		}
	}
	if err != nil {
		if interactive || cliHumanGuidanceEnabled(opts.jsonOut) {
			err = redactPairInvitationError(err, invitation)
		}
		fatalCommand(opPair, opts, err)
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
		fmt.Fprintf(out, "paired with %s; verified a read of %s\n", res.PeerID, opts.pairReadPath)
		return
	}
	if opts.jsonOut {
		enc.Encode(res)
		return
	}
	if interactive {
		if err := runInteractivePairRedemption(ctx, c, res, out); err != nil {
			fatal(false, err)
		}
		return
	}
	name := res.DeviceName
	if name == "" {
		name = res.PeerID
	}
	fmt.Fprintf(out, "paired with %s (%s) at tier %s\n", name, res.PeerID, res.Tier)
	if opts.pairCheckPeer == "" {
		fmt.Fprintf(out, "both devices are paired; try `lantern remote-files %s`\n", name)
	}
}

func printPairInvitation(out io.Writer, inv lanternclient.PairInvitation) error {
	invitation := strings.TrimSpace(inv.Invitation)
	if !safePairInvitation(invitation) {
		return errors.New("the daemon returned an invalid invitation")
	}
	if expires, err := time.Parse(time.RFC3339, strings.TrimSpace(inv.ExpiresAt)); err == nil {
		if _, err := fmt.Fprintf(out, "Keep this one-time invitation private. It expires at %s.\n",
			expires.Local().Format("2006-01-02 15:04:05 -0700")); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintln(out, "Keep this one-time invitation private. The expiry time is unavailable."); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(out, `For a new pairing, each device can read the other's shared folders.
Pairing never grants write access. Existing permissions stay the same.

On the other device, run lantern pair - first to keep the invitation out
of shell history. At the prompt, paste this entire line before it expires:
  lantern pair %s
`, invitation)
	return err
}

// safePairInvitation is the CLI's display check, not the pairing protocol's.
// It accepts only text that is recognisable as an invitation and safe to put
// in a shell command; the daemon still decides whether the invitation works.
func safePairInvitation(invitation string) bool {
	const prefix = "lantern-pair1."
	if !strings.HasPrefix(invitation, prefix) || len(invitation) == len(prefix) {
		return false
	}
	for _, r := range invitation {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func runInteractivePairRedemption(ctx context.Context, c *lanternclient.Client, res lanternclient.PairResult, out io.Writer) error {
	name := pairDisplayName(res.DeviceName, res.PeerID)
	if err := writeLine(out, "Paired with %s.", name); err != nil {
		return err
	}
	if err := writeLine(out, "Checking shared folders..."); err != nil {
		return err
	}

	peerID, ok := safePairPeerID(res.PeerID)
	if !ok {
		return writePairUnverified(out, "")
	}
	rootsCtx, cancel := context.WithTimeout(ctx, pairRootsTimeout)
	defer cancel()
	roots, err := c.RemoteFilesContext(rootsCtx, peerID, "")
	if err != nil {
		return writePairUnverified(out, peerID)
	}
	if roots == nil {
		return writePairUnverified(out, peerID)
	}
	if len(roots) == 0 {
		if err := writeLine(out, "%s responded with no shared folders.", name); err != nil {
			return err
		}
		return writeLine(out, "To share a folder, run lantern setup on that device. Choose Change shared folders, then follow the restart instructions. You do not need to pair again.")
	}
	if err := writeLine(out, "Shared folders on %s:", name); err != nil {
		return err
	}
	for _, root := range roots {
		if err := writeLine(out, "  %s", sanitizePairText(root.Name)); err != nil {
			return err
		}
	}
	// Only interpolate the validated peer ID. Names and paths come from the peer.
	return writeLine(out, "Find up to five files:\n  lantern find %s: \"*\" --limit 5\nTo preview a text file, use lantern read with the returned path and --head 10.", peerID)
}

func writePairUnverified(out io.Writer, peerID string) error {
	if err := writeLine(out, "Pairing succeeded, but Lantern could not verify access to shared folders."); err != nil {
		return err
	}
	if command, ok := pairListCommand(peerID); ok {
		if err := writeLine(out, "Check sharing on the other device, then try:"); err != nil {
			return err
		}
		return writeLine(out, "%s", command)
	}
	return writeLine(out, "Run lantern devices to review the pairing.")
}

// pairListCommand always names the actual peer ID. The friendly device name
// can differ from the local alias, or be a single letter, and must not turn
// into a path or another command.
func pairListCommand(peerID string) (string, bool) {
	peerID, ok := safePairPeerID(peerID)
	if !ok {
		return "", false
	}
	return "  lantern ls " + peerID + ":", true
}

func safePairPeerID(peerID string) (string, bool) {
	peerID = strings.TrimSpace(peerID)
	if len(peerID) < 2 {
		return "", false
	}
	for _, r := range peerID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		return "", false
	}
	return peerID, true
}

func pairDisplayName(deviceName, peerID string) string {
	if name := sanitizePairText(strings.TrimSpace(deviceName)); name != "" {
		return name
	}
	if safe, ok := safePairPeerID(peerID); ok {
		return safe
	}
	if safe := sanitizePairText(strings.TrimSpace(peerID)); safe != "" {
		return safe
	}
	return "the other device"
}

// sanitizePairText keeps untrusted names and paths from writing terminal
// control sequences or extra lines into the friendly output.
func sanitizePairText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

func redactPairInvitationError(err error, invitation string) error {
	if err == nil {
		return nil
	}
	invitation = strings.TrimSpace(invitation)
	if invitation == "" {
		return err
	}
	msg := err.Error()
	if strings.Contains(msg, invitation) {
		return cliDisplayError{display: "could not redeem the invitation", cause: err}
	}
	secret := strings.TrimPrefix(invitation, "lantern-pair1.")
	if before, _, ok := strings.Cut(secret, "."); ok {
		secret = before
	}
	if secret != "" && strings.Contains(msg, secret) {
		return cliDisplayError{display: "could not redeem the invitation", cause: err}
	}
	return err
}

// Accept the printed command as data only. Never evaluate shell syntax.
func promptPairInvitation(in io.Reader, out io.Writer) (string, error) {
	if err := writeLine(out, "Paste the invitation or the full lantern pair command, then press Enter:"); err != nil {
		return "", err
	}
	line, err := readPairInvitation("-", in)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(line)
	if len(fields) == 3 && fields[0] == "lantern" && fields[1] == "pair" {
		line = fields[2]
	}
	if !safePairInvitation(line) {
		return "", errors.New("paste only the invitation or the complete lantern pair command on one line")
	}
	return line, nil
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
