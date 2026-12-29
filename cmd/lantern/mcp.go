package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/shx-dow/lantern-go/internal/mcpserver"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const mcpUsageError = "usage: lantern mcp [setup | --print-config] [--daemon-url URL] [--token-file FILE]"

var errUnsafeMCPDaemonURL = errors.New("use an HTTP or HTTPS daemon URL without credentials, a query or a fragment")

// mcpExecutable is the path an MCP client should launch. A GUI client often
// runs with a PATH that does not include a shell-installed binary, so the
// absolute path of the running executable is a better answer than the name.
func mcpExecutable() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "lantern"
	}
	return exe
}

// runMCP runs the MCP stdio shim, prints a ready-to-paste client entry when
// --print-config is given, or prints the onboarding guide for setup. It owns
// its flags because the shim is started by a client, not typed by a person
// following the usual CLI grammar.
func runMCP(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	setup := len(args) > 0 && args[0] == "setup"
	if setup {
		args = args[1:]
	}

	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	printConfig := fs.Bool("print-config", false, "print an MCP client entry and exit")
	daemonURL := fs.String("daemon-url", "", "daemon base URL for the printed config")
	tokenFile := fs.String("token-file", "", "token file for the printed config")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(mcpUsageError)
	}
	if setup && *printConfig {
		return errors.New(mcpUsageError)
	}

	if !setup && !*printConfig {
		if *daemonURL != "" || *tokenFile != "" {
			return errors.New("use lantern mcp setup for instructions or lantern mcp --print-config for JSON")
		}
		return mcpserver.Serve(ctx, stdin, stdout)
	}

	// A value in the environment is what the shim itself would use, so the
	// printed entry must name it too. Omitting an inherited setting would
	// produce a config that only works in the shell that printed it.
	rawURL := *daemonURL
	if rawURL == "" {
		rawURL = os.Getenv("LANTERND_URL")
	}
	file := *tokenFile
	if file == "" {
		file = os.Getenv(lanternclient.TokenFileEnv)
	}

	if !setup {
		return mcpserver.PrintConfig(stdout, mcpExecutable(), normalizeBaseURL(rawURL), file)
	}

	cfg, nonLoopback, err := setupClientConfig(rawURL, file)
	if err != nil {
		return err
	}
	return writeMCPSetupGuide(stdout, cfg, nonLoopback)
}

func setupClientConfig(rawURL, file string) (mcpserver.ClientConfig, bool, error) {
	var cfg mcpserver.ClientConfig
	base, err := setupDaemonURL(rawURL)
	if err != nil {
		return cfg, false, err
	}
	if trimmed := strings.TrimSpace(file); trimmed != "" {
		file, err = filepath.Abs(trimmed)
		if err != nil {
			return cfg, false, err
		}
	} else {
		file = ""
	}

	var buf bytes.Buffer
	if err := mcpserver.PrintConfig(&buf, mcpExecutable(), base, file); err != nil {
		return cfg, false, err
	}
	err = json.Unmarshal(buf.Bytes(), &cfg)
	return cfg, !lanternclient.IsLoopbackURL(base), err
}

// setupDaemonURL applies the same shorthand normalization as the rest of the
// CLI, then refuses URLs a client config must not carry. The error is fixed
// copy rather than wrapping the URL, because a rejected URL may hold
// credentials that must not be echoed.
func setupDaemonURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", errUnsafeMCPDaemonURL
		}
	}
	if strings.IndexFunc(trimmed, unicode.IsSpace) >= 0 {
		return "", errUnsafeMCPDaemonURL
	}
	if trimmed != "" &&
		!strings.HasPrefix(trimmed, "http://") &&
		!strings.HasPrefix(trimmed, "https://") &&
		!strings.HasPrefix(trimmed, ":") {
		if strings.Contains(trimmed, "://") {
			return "", errUnsafeMCPDaemonURL
		}
		authority := trimmed
		if i := strings.IndexAny(authority, "/?#"); i >= 0 {
			authority = authority[:i]
		}
		if !strings.HasPrefix(authority, "[") {
			if i := strings.IndexByte(authority, ':'); i >= 0 {
				port := authority[i+1:]
				if port == "" || strings.IndexFunc(port, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
					return "", errUnsafeMCPDaemonURL
				}
			}
		}
	}

	base := normalizeBaseURL(raw)
	if strings.ContainsAny(base, "?#") {
		return "", errUnsafeMCPDaemonURL
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Opaque != "" || u.Host == "" || u.Hostname() == "" {
		return "", errUnsafeMCPDaemonURL
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errUnsafeMCPDaemonURL
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return "", errUnsafeMCPDaemonURL
	}
	if strings.HasSuffix(u.Host, ":") {
		return "", errUnsafeMCPDaemonURL
	}
	return base, nil
}
