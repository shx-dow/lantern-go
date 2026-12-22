package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/shx-dow/lantern-go/internal/mcpserver"
)

const mcpSetupIntro = `Connect Lantern to an MCP client

Run lantern setup on this device. For remote files, run lantern pair and
check lantern devices. The client starts lantern mcp over stdio.
Lantern prints these settings without editing client files.
`

const mcpSetupRemoteNote = `For a remote daemon, use HTTPS and supply LANTERN_DAEMON_TOKEN through the
client's secure environment. Lantern only reads token files for loopback URLs.
`

const mcpSetupJSONNotes = `For a new file, copy the JSON above. For an existing file, merge only the
lantern entry into mcpServers. Keep machine-specific paths out of Git.

  Claude Code     Use .mcp.json in the project root. Approve the server
                  when prompted and run claude mcp get lantern to check it.
  Claude Desktop  Open Settings > Developer > Edit Config. Save the file,
                  then fully quit and reopen Claude Desktop.
  Cursor          Use ~/.cursor/mcp.json for all projects or .cursor/mcp.json
                  in one project. Enable Lantern in the client's MCP settings.
`

const mcpSetupOtherClients = `Use the command, args and env fields from the JSON above. Keep the path
as one command and mcp as a separate argument. Do not paste token contents.
`

const mcpSetupVerify = `Verify the connection
Start a new client session and ask:
  Use Lantern's devices tool to find my paired laptop, then call remote_files
  with its peer ID to list shared folders.
Replace laptop with a name from lantern devices. An empty list means the
other device returned no shared folders.

If tools are missing, check the executable path and reload the client.
If a tool fails, run lantern doctor and check the client's daemon settings.
`

func writeMCPSetupGuide(w io.Writer, cfg mcpserver.ClientConfig, nonLoopback bool) error {
	text, err := renderMCPSetupGuide(cfg, nonLoopback)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, text)
	return err
}

func renderMCPSetupGuide(cfg mcpserver.ClientConfig, nonLoopback bool) (string, error) {
	entry, ok := cfg.MCPServers["lantern"]
	if !ok {
		return "", errors.New("lantern entry is missing from MCP config")
	}
	pretty, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	toml, err := renderMCPCodexTOML(entry)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString(mcpSetupIntro)
	b.WriteString("\n")
	if nonLoopback {
		b.WriteString(mcpSetupRemoteNote)
		b.WriteString("\n")
	}
	b.WriteString("Claude Code, Claude Desktop and Cursor\n")
	b.Write(pretty)
	b.WriteString("\n\n")
	b.WriteString(mcpSetupJSONNotes)
	b.WriteString("\nCodex\n")
	b.WriteString("Add or update this section in ~/.codex/config.toml, then run codex mcp list.\n\n")
	b.WriteString(toml)
	b.WriteString("\n\nOther stdio clients\n")
	b.WriteString(mcpSetupOtherClients)
	b.WriteString("\n")
	b.WriteString(mcpSetupVerify)
	return b.String(), nil
}

func renderMCPCodexTOML(entry mcpserver.ServerEntry) (string, error) {
	var b strings.Builder
	b.WriteString("[mcp_servers.lantern]\n")
	command, err := quoteTOMLString(entry.Command)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "command = %s\n", command)

	args := make([]string, 0, len(entry.Args))
	for _, arg := range entry.Args {
		quoted, err := quoteTOMLString(arg)
		if err != nil {
			return "", err
		}
		args = append(args, quoted)
	}
	fmt.Fprintf(&b, "args = [%s]\n", strings.Join(args, ", "))

	if len(entry.Env) > 0 {
		keys := make([]string, 0, len(entry.Env))
		for key := range entry.Env {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		b.WriteString("\n[mcp_servers.lantern.env]\n")
		for _, key := range keys {
			tomlKey, err := quoteTOMLKey(key)
			if err != nil {
				return "", err
			}
			value, err := quoteTOMLString(entry.Env[key])
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "%s = %s\n", tomlKey, value)
		}
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// quoteTOMLString uses JSON string quoting, whose escapes are valid in a TOML
// basic string. It keeps Windows paths, spaces, quotes and Unicode intact.
func quoteTOMLString(s string) (string, error) {
	quoted, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return string(quoted), nil
}

func quoteTOMLKey(k string) (string, error) {
	if k != "" {
		bare := true
		for _, r := range k {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				bare = false
				break
			}
		}
		if bare {
			return k, nil
		}
	}
	return quoteTOMLString(k)
}
