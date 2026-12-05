package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const onboardUsage = `lantern onboard --source SSH_HOST --verify-read FILE [flags]

Sets up this reading device and the serving device, pairs them, and verifies
one read from FILE on the serving device. Rerun to resume. Existing pairings
and access tiers are reused.

Both devices need Lantern on PATH. The serving device needs a POSIX login
shell and preconfigured noninteractive SSH with a trusted host key.

Flags:
  --source SSH_HOST   SSH destination or alias for the serving device
  --verify-read FILE  file on the serving device, inside a shared root
  --shared-dirs DIRS  shared roots to configure on the serving device on first setup
  --json              report setup, pairing, and read status as JSON
`

type onboardResult struct {
	Source       *lanternclient.Status `json:"source,omitempty"`
	Reader       *lanternclient.Status `json:"reader,omitempty"`
	SourcePaired bool                  `json:"source_paired"`
	ReaderPaired bool                  `json:"reader_paired"`
	ReadVerified bool                  `json:"read_verified"`
	FailedStep   string                `json:"failed_step,omitempty"`
	Error        string                `json:"error,omitempty"`
}

func runOnboard(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("onboard", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	source := flags.String("source", "", "SSH destination")
	readPath := flags.String("verify-read", "", "file to verify")
	dirs := flags.String("shared-dirs", "", "serving device's shared roots")
	jsonOut := flags.Bool("json", false, "report progress as JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *source == "" || strings.HasPrefix(*source, "-") ||
		strings.ContainsAny(*source, " \t\n\r") || strings.TrimSpace(*readPath) == "" {
		return errors.New("usage: lantern onboard --source SSH_HOST --verify-read FILE [--shared-dirs DIRS] [--json]")
	}

	var result onboardResult
	err := onboard(ctx, *source, *readPath, strings.TrimSpace(*dirs), &result)
	if err != nil {
		result.Error = err.Error()
	}
	if *jsonOut {
		if encodeErr := json.NewEncoder(out).Encode(result); encodeErr != nil {
			return encodeErr
		}
		if err != nil {
			return errSilent
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w (rerun to resume)", result.FailedStep, err)
	}
	fmt.Fprintf(out, "Paired %s with %s and verified a read of %q.\n",
		result.Reader.DeviceName, result.Source.DeviceName, *readPath)
	return nil
}

func onboard(ctx context.Context, source, readPath, dirs string, result *onboardResult) error {
	result.FailedStep = "source_setup"
	setupArgs := []string{"setup", "--json"}
	if dirs != "" {
		setupArgs = append(setupArgs, "--shared-dirs="+dirs)
	}
	var remote struct {
		Ready  bool                 `json:"daemon_ready"`
		Daemon lanternclient.Status `json:"daemon"`
		Error  string               `json:"error"`
	}
	if err := sshLantern(ctx, source, &remote, setupArgs...); err != nil {
		if remote.Error != "" {
			return errors.New(remote.Error)
		}
		return err
	}
	sourceID, err := peer.Decode(remote.Daemon.PeerID)
	if !remote.Ready || err != nil || !path.IsAbs(remote.Daemon.StateDir) ||
		!lanternclient.IsLoopbackURL("http://"+remote.Daemon.HTTPAddr) {
		return errors.New("serving device did not return ready daemon status")
	}
	result.Source = &remote.Daemon

	result.FailedStep = "reader_setup"
	local, err := ensureDaemon(ctx, daemon.DefaultConfigPath(), "", "")
	if err != nil {
		return err
	}
	result.Reader = &local
	readerID, err := peer.Decode(local.PeerID)
	if err != nil {
		return errors.New("reading device returned an invalid peer ID")
	}
	if readerID == sourceID {
		return errors.New("SSH destination and this device have the same Lantern peer ID")
	}
	base := "http://" + local.HTTPAddr
	if !lanternclient.IsLoopbackURL(base) {
		return errors.New("reading device did not report a loopback daemon address")
	}
	token, err := os.ReadFile(daemon.TokenPath(local.StateDir))
	if err != nil {
		return err
	}
	client := lanternclient.New(base, strings.TrimSpace(string(token)))

	result.FailedStep = "check_pairing"
	localTrust, err := client.TrustList()
	if err != nil {
		return fmt.Errorf("read local pairings: %w", err)
	}
	result.ReaderPaired = hasPairing(localTrust, sourceID.String())
	remoteFlags := []string{"--json", "--daemon-url=http://" + remote.Daemon.HTTPAddr,
		"--token-file=" + path.Join(remote.Daemon.StateDir, daemon.TokenFileName)}
	var remoteTrust struct {
		Trusted []lanternclient.TrustEntry `json:"trusted"`
	}
	if err := sshLantern(ctx, source, &remoteTrust, append([]string{"trust", "list"}, remoteFlags...)...); err != nil {
		return fmt.Errorf("read serving device pairings: %w", err)
	}
	result.SourcePaired = hasPairing(remoteTrust.Trusted, readerID.String())
	if !result.SourcePaired || !result.ReaderPaired {
		result.FailedStep = "pairing"
		var inv lanternclient.PairInvitation
		if err := sshLantern(ctx, source, &inv, append([]string{"pair"}, remoteFlags...)...); err != nil {
			return err
		}
		if inv.Invitation == "" {
			return errors.New("serving device did not return a pairing invitation")
		}
		paired, err := client.PairRedeemFromAddresses(ctx, inv.Invitation, sourceID.String(), remote.Daemon.Addrs)
		if err != nil {
			return err
		}
		if paired.PeerID != sourceID.String() {
			return errors.New("pairing response did not identify the serving device")
		}
		result.SourcePaired, result.ReaderPaired = true, true
	}

	result.FailedStep = "verify_read"
	if err := verifyPairRead(ctx, client, sourceID.String(), readPath); err != nil {
		return err
	}
	result.ReadVerified = true
	result.FailedStep = ""
	return nil
}

func hasPairing(entries []lanternclient.TrustEntry, id string) bool {
	for _, entry := range entries {
		if entry.PeerID == id {
			return true
		}
	}
	return false
}

func sshLantern(ctx context.Context, destination string, result any, args ...string) error {
	// OpenSSH passes a command string to the remote login shell. Quote each
	// argument for that shell, independently of the local operating system.
	remoteCommand := "lantern"
	for _, arg := range args {
		remoteCommand += " '" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "--", destination, remoteCommand)
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Decode structured output even after a nonzero exit so setup errors can
	// reach the caller. Never include raw output, which can hold an invitation.
	decodeErr := json.Unmarshal(output, result)
	if err != nil {
		return fmt.Errorf("could not run Lantern on the serving device over SSH: %w", err)
	}
	if decodeErr != nil {
		return errors.New("serving device did not return Lantern JSON")
	}
	return nil
}
