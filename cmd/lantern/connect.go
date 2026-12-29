package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"github.com/shx-dow/lantern-go/internal/mcpserver"
	"github.com/shx-dow/lantern-go/internal/storage"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func clientCommand(remove bool) commandSpec {
	name := "connect"
	if remove {
		name = "disconnect"
	}
	usage := "lantern " + name + " <codex|claude|cursor|opencode> [--dry-run]\n\n" +
		"Run lantern connect without arguments to check for client commands on PATH.\n" +
		"Preview and confirm changes to the Lantern MCP entry. Codex uses your user\n" +
		"config. Run from the project root for Claude Code, Cursor and OpenCode.\n" +
		"Use --dry-run to preview only. For manual setup, run lantern mcp setup.\n"
	return commandSpec{usage: usage, run: func(ctx context.Context, args []string) error {
		if len(args) == 0 && !remove {
			fmt.Fprintln(os.Stdout, "Choose a client with lantern connect <client>.")
			for _, client := range []string{"codex", "claude", "cursor", "opencode"} {
				status := "not found on PATH"
				if _, err := exec.LookPath(client); err == nil {
					status = "found on PATH"
				}
				fmt.Fprintf(os.Stdout, "  %-10s %s\n", client, status)
			}
			return nil
		}
		dry := len(args) == 2 && args[1] == "--dry-run"
		if len(args) != 1 && !dry {
			return errors.New(strings.TrimSpace(usage))
		}
		return manageClient(ctx, args[0], remove, dry, os.Stdin, os.Stdout)
	}}
}

func clientPath(client string) (string, error) {
	switch client {
	case "claude":
		return filepath.Abs(".mcp.json")
	case "cursor":
		return filepath.Abs(filepath.Join(".cursor", "mcp.json"))
	case "opencode":
		for _, name := range []string{"opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc"} {
			if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("check %s before editing OpenCode settings manually with lantern mcp setup", name)
			}
		}
		return filepath.Abs("opencode.json")
	case "codex":
		dir := os.Getenv("CODEX_HOME")
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			dir = filepath.Join(home, ".codex")
		}
		return filepath.Abs(filepath.Join(dir, "config.toml"))
	default:
		return "", errors.New("choose codex, claude, cursor or opencode")
	}
}

func readClientFile(path string) ([]byte, error) {
	for _, name := range []string{filepath.Dir(path), path} {
		info, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || (name == path && !info.Mode().IsRegular()) {
			return nil, fmt.Errorf("cannot safely edit %q, use lantern mcp setup", name)
		}
	}
	return os.ReadFile(path)
}

func manageClient(ctx context.Context, client string, remove, dry bool, in io.Reader, out io.Writer) error {
	path, err := clientPath(client)
	if err != nil {
		return err
	}
	cfg, remote, err := setupClientConfig(os.Getenv("LANTERND_URL"), os.Getenv(lanternclient.TokenFileEnv))
	if err != nil {
		return err
	}
	if remote {
		return errors.New("automatic registration supports local daemons only, use lantern mcp setup for a remote daemon")
	}
	entry := cfg.MCPServers["lantern"]
	before, err := readClientFile(path)
	if err != nil {
		return err
	}
	after, err := editClient(client, before, entry, remove)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if after == nil {
		if remove {
			return writeLine(out, "No Lantern entry to remove.")
		}
		return writeLine(out, "Lantern is already configured in %q", path)
	}
	if _, err := exec.LookPath(client); err != nil {
		if err := writeLine(out, "Client command not found on PATH. Check the configuration location before continuing."); err != nil {
			return err
		}
	}
	action := "Add"
	if remove {
		action = "Remove"
	}
	if _, err := fmt.Fprintf(out, "%s the Lantern MCP entry in %q\n  Command  %q mcp\n  Token file  %q\n", action, path, entry.Command, entry.Env[lanternclient.TokenFileEnv]); err != nil {
		return err
	}
	if url := entry.Env["LANTERND_URL"]; url != "" {
		if _, err := fmt.Fprintf(out, "  Daemon  %q\n", url); err != nil {
			return err
		}
	}
	if client != "codex" {
		if err := writeLine(out, "This project file contains local paths. Keep it out of version control."); err != nil {
			return err
		}
	}
	if dry {
		return nil
	}
	p := guidedPrompter{ctx: ctx, reader: bufio.NewReader(in), out: out}
	yes, err := p.confirm("Apply this change? [y/N] ", false)
	if errors.Is(err, errSetupInputEnded) {
		return writeLine(out, "No changes made.")
	}
	if err != nil {
		return err
	}
	if !yes {
		return writeLine(out, "No changes made.")
	}
	current, err := readClientFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(before, current) || (before == nil) != (current == nil) {
		return errors.New("client settings changed during preview, run the command again")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err := storage.WritePrivateFile(path, after); err != nil {
		return err
	}
	saved, err := readClientFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(saved, after) {
		return errors.New("could not verify saved client settings, inspect the file before retrying")
	}
	if remove {
		return writeLine(out, "Removed the Lantern entry. Restart the client to close existing sessions.")
	}
	hint := map[string]string{
		"claude":   "Approve the project server and run claude mcp get lantern.",
		"codex":    "Run codex mcp list.",
		"cursor":   "Enable Lantern in Cursor's MCP settings.",
		"opencode": "Run opencode reload, then opencode mcp list.",
	}
	return writeLine(out, "Saved and verified the Lantern entry. %s", hint[client])
}

var errClientConflict = errors.New("a different Lantern entry exists, review it manually before continuing")

// A nil result means the requested state is already present.
func editClient(client string, data []byte, entry mcpserver.ServerEntry, remove bool) ([]byte, error) {
	if client == "codex" {
		return editCodex(data, entry, remove)
	}
	root, err := clientObject(data)
	if err != nil {
		return nil, err
	}
	key := "mcpServers"
	envKey := "env"
	var value any = entry
	if client == "opencode" {
		key = "mcp"
		envKey = "environment"
		value = map[string]any{"type": "local", "command": append([]string{entry.Command}, entry.Args...), "environment": entry.Env, "enabled": true}
	}
	servers, err := clientObject(root[key])
	if err != nil {
		return nil, err
	}
	want, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if old, exists := servers["lantern"]; exists {
		// Unmarshal alone silently accepts the last duplicate key. Check both
		// objects before treating an entry as ours, especially on removal.
		fields, err := clientObject(old)
		if err != nil {
			return nil, err
		}
		if _, err := clientObject(fields[envKey]); err != nil {
			return nil, err
		}
		var a, b any
		if json.Unmarshal(old, &a) != nil || json.Unmarshal(want, &b) != nil || !reflect.DeepEqual(a, b) {
			return nil, errClientConflict
		}
		if !remove {
			return nil, nil
		}
		delete(servers, "lantern")
	} else {
		if remove {
			return nil, nil
		}
		servers["lantern"] = want
	}
	root[key], err = json.Marshal(servers)
	if err != nil {
		return nil, err
	}
	result, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(result, '\n'), nil
}

// Reject duplicate keys in the objects we rewrite. Keep unrelated values
// as raw JSON so large numbers and nested settings survive the edit.
func clientObject(data []byte) (map[string]json.RawMessage, error) {
	obj := make(map[string]json.RawMessage)
	if data == nil {
		return obj, nil
	}
	invalid := errors.New("expected a JSON object with unique keys, use lantern mcp setup for manual editing")
	if !utf8.Valid(data) || !json.Valid(data) {
		return nil, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, invalid
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, invalid
		}
		key, ok := tok.(string)
		if !ok || obj[key] != nil {
			return nil, invalid
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return nil, invalid
		}
		obj[key] = raw
	}
	return obj, nil
}

// Append a marked section so disconnect can preserve comments and formatting.
// Parse both versions to reject collisions and edits inside the managed block.
func editCodex(data []byte, entry mcpserver.ServerEntry, remove bool) ([]byte, error) {
	section, err := renderMCPCodexTOML(entry)
	if err != nil {
		return nil, err
	}
	block := []byte("\n# Lantern MCP begin\n" + section + "\n# Lantern MCP end\n")
	// Match the file's newline style on insert and accept an editor's
	// conversion on removal. Never normalize unrelated user settings.
	crlfBlock := bytes.ReplaceAll(block, []byte("\n"), []byte("\r\n"))
	parse := func(raw []byte) (map[string]any, error) {
		doc := make(map[string]any)
		if toml.Unmarshal(raw, &doc) != nil {
			return nil, errors.New("cannot safely edit Codex TOML, use lantern mcp setup")
		}
		return doc, nil
	}
	doc, err := parse(data)
	if err != nil {
		return nil, err
	}
	servers, ok := doc["mcp_servers"].(map[string]any)
	if !ok && doc["mcp_servers"] != nil {
		return nil, errClientConflict
	}
	_, exists := servers["lantern"]
	if exists {
		if bytes.Contains(data, crlfBlock) {
			block = crlfBlock
		}
		expected, err := parse(block)
		if err != nil {
			return nil, err
		}
		want, ok := expected["mcp_servers"].(map[string]any)
		if !ok || !reflect.DeepEqual(servers["lantern"], want["lantern"]) || bytes.Count(data, block) != 1 {
			return nil, errClientConflict
		}
		if !remove {
			return nil, nil
		}
		result := bytes.Replace(data, block, nil, 1)
		remaining, err := parse(result)
		if err != nil {
			return nil, err
		}
		delete(servers, "lantern")
		if len(servers) == 0 && remaining["mcp_servers"] == nil {
			delete(doc, "mcp_servers")
		}
		if !reflect.DeepEqual(doc, remaining) {
			return nil, errClientConflict
		}
		return result, nil
	}
	if remove {
		return nil, nil
	}
	if bytes.Contains(data, []byte("\r\n")) {
		block = crlfBlock
	}
	result := append(bytes.Clone(data), block...)
	updated, err := parse(result)
	if err != nil {
		return nil, err
	}
	added, ok := updated["mcp_servers"].(map[string]any)
	if !ok || added["lantern"] == nil {
		return nil, errClientConflict
	}
	return result, nil
}
