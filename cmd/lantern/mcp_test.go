package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/internal/mcpserver"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func runPrintConfig(t *testing.T, args ...string) mcpserver.ServerEntry {
	t.Helper()
	var out bytes.Buffer
	if err := runMCP(context.Background(), args, strings.NewReader(""), &out); err != nil {
		t.Fatalf("runMCP(%v): %v", args, err)
	}
	var cfg mcpserver.ClientConfig
	if err := json.Unmarshal(out.Bytes(), &cfg); err != nil {
		t.Fatalf("printed config is not JSON: %v\n%s", err, out.String())
	}
	entry, ok := cfg.MCPServers["lantern"]
	if !ok {
		t.Fatalf("no lantern entry in %s", out.String())
	}
	return entry
}

func TestMCPPrintConfigProducesARunnableEntry(t *testing.T) {
	entry := runPrintConfig(t, "--print-config", "--daemon-url", ":45999", "--token-file", "/srv/lantern/token")

	if entry.Command == "" {
		t.Error("command is empty")
	}
	if !filepath.IsAbs(entry.Command) {
		t.Errorf("command = %q, want an absolute path", entry.Command)
	}
	if len(entry.Args) != 1 || entry.Args[0] != "mcp" {
		t.Errorf("args = %v, want [mcp]", entry.Args)
	}
	if got := entry.Env["LANTERND_URL"]; got != "http://127.0.0.1:45999" {
		t.Errorf("LANTERND_URL = %q, want the shorthand expanded", got)
	}
	if got := entry.Env[lanternclient.TokenFileEnv]; got != "/srv/lantern/token" {
		t.Errorf("%s = %q", lanternclient.TokenFileEnv, got)
	}
}

func TestMCPPrintConfigReflectsTheEnvironment(t *testing.T) {
	t.Setenv("LANTERND_URL", "http://127.0.0.1:46000")
	t.Setenv(lanternclient.TokenFileEnv, "/tmp/custom-token")

	entry := runPrintConfig(t, "--print-config")

	if got := entry.Env["LANTERND_URL"]; got != "http://127.0.0.1:46000" {
		t.Errorf("LANTERND_URL = %q, want the inherited value", got)
	}
	if got := entry.Env[lanternclient.TokenFileEnv]; got != "/tmp/custom-token" {
		t.Errorf("%s = %q, want the inherited value", lanternclient.TokenFileEnv, got)
	}
}

func TestMCPPrintConfigNeverPrintsTheToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("do-not-print-me\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runMCP(context.Background(), []string{"--print-config", "--token-file", path}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "do-not-print-me") {
		t.Fatalf("printed config contains the token:\n%s", out.String())
	}
}

func TestMCPServeAcceptsDaemonEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("test-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LANTERN_DAEMON_TOKEN", "")
	t.Setenv("LANTERND_TOKEN", "")
	for _, tc := range []struct{ url, file string }{
		{"http://127.0.0.1:46000", ""},
		{"", path},
		{"http://127.0.0.1:46000", path},
	} {
		t.Setenv("LANTERND_URL", tc.url)
		t.Setenv(lanternclient.TokenFileEnv, tc.file)
		if err := runMCP(t.Context(), nil, strings.NewReader(""), &bytes.Buffer{}); err != nil {
			t.Errorf("serve with URL %q and file %q: %v", tc.url, tc.file, err)
		}
	}
}

func TestMCPRejectsArgumentsItCannotUse(t *testing.T) {
	for _, args := range [][]string{
		{"--print-config", "extra"},
		{"--daemon-url", "http://127.0.0.1:43782"},
		{"--token-file", "/tmp/token"},
		{"--not-a-flag"},
		{"setup", "extra"},
		{"setup", "--print-config"},
	} {
		if err := runMCP(context.Background(), args, strings.NewReader(""), &bytes.Buffer{}); err == nil {
			t.Errorf("runMCP(%v) accepted arguments it should refuse", args)
		}
	}
}

func TestMCPArgumentErrorCopy(t *testing.T) {
	t.Setenv("LANTERND_URL", "")
	t.Setenv(lanternclient.TokenFileEnv, "")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"unknown"}, mcpUsageError},
		{[]string{"setup", "extra"}, mcpUsageError},
		{[]string{"setup", "--print-config"}, mcpUsageError},
		{[]string{"--print-config", "extra"}, mcpUsageError},
		{[]string{"--daemon-url", "http://127.0.0.1:43782"}, "Use lantern mcp setup for instructions or lantern mcp --print-config for JSON."},
		{[]string{"--token-file", "token"}, "Use lantern mcp setup for instructions or lantern mcp --print-config for JSON."},
	} {
		err := runMCP(context.Background(), tc.args, strings.NewReader(""), &bytes.Buffer{})
		if err == nil || err.Error() != tc.want {
			t.Errorf("runMCP(%v) error = %v, want %q", tc.args, err, tc.want)
		}
	}
}

func runMCPSetup(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	args = append([]string{"setup"}, args...)
	if err := runMCP(context.Background(), args, strings.NewReader(""), &out); err != nil {
		t.Fatalf("runMCP(%v): %v", args, err)
	}
	return out.String()
}

func quotedJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMCPSetupGuideUsesFlagsAndResolvesRelativeTokenFile(t *testing.T) {
	t.Setenv("LANTERND_URL", "https://inherited.example:43782")
	t.Setenv(lanternclient.TokenFileEnv, "/inherited/token")

	guide := runMCPSetup(t, "--daemon-url", ":45999", "--token-file", "relative-token")
	wantToken, err := filepath.Abs("relative-token")
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"Connect Lantern to an MCP client",
		"Claude Code, Claude Desktop and Cursor",
		"Codex",
		"Other stdio clients",
		"Verify the connection",
		`"LANTERND_URL": "http://127.0.0.1:45999"`,
		`LANTERND_URL = "http://127.0.0.1:45999"`,
		`"args": [` + "\n        \"mcp\"\n      ]",
		`args = ["mcp"]`,
		`"command": ` + quotedJSON(t, mcpExecutable()),
		`command = ` + quotedJSON(t, mcpExecutable()),
		`"LANTERN_DAEMON_TOKEN_FILE": ` + quotedJSON(t, wantToken),
		`LANTERN_DAEMON_TOKEN_FILE = ` + quotedJSON(t, wantToken),
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("setup guide does not contain %q:\n%s", want, guide)
		}
	}
	for _, unwanted := range []string{"/inherited/token", "For a remote daemon"} {
		if strings.Contains(guide, unwanted) {
			t.Errorf("setup guide unexpectedly contains %q:\n%s", unwanted, guide)
		}
	}
}

func TestMCPSetupGuideUsesInheritedEnvironmentAndDefaults(t *testing.T) {
	t.Setenv("LANTERND_URL", ":46000")
	t.Setenv(lanternclient.TokenFileEnv, "inherited-token")
	guide := runMCPSetup(t)
	wantToken, err := filepath.Abs("inherited-token")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(guide, `"LANTERND_URL": "http://127.0.0.1:46000"`) {
		t.Errorf("guide does not name the inherited URL:\n%s", guide)
	}
	if !strings.Contains(guide, `"LANTERN_DAEMON_TOKEN_FILE": `+quotedJSON(t, wantToken)) {
		t.Errorf("guide does not resolve the inherited token file:\n%s", guide)
	}

	t.Setenv("LANTERND_URL", "")
	t.Setenv(lanternclient.TokenFileEnv, "")
	guide = runMCPSetup(t)
	if strings.Contains(guide, "LANTERND_URL") {
		t.Errorf("default guide should omit LANTERND_URL:\n%s", guide)
	}
	if !strings.Contains(guide, `"LANTERN_DAEMON_TOKEN_FILE": `+quotedJSON(t, lanternclient.TokenPath())) {
		t.Errorf("default guide does not name the local token file:\n%s", guide)
	}
}

func TestMCPSetupGuideEscapesWindowsPathsQuotesAndUnicode(t *testing.T) {
	command := `C:\Program Files\Zoë\My "Lantern"\lantern.exe`
	tokenFile := `C:\Users\Zoë\App Data\My "Tokens"\token.txt`
	entry := mcpserver.ServerEntry{
		Command: command,
		Args:    []string{"mcp"},
		Env: map[string]string{
			"LANTERND_URL":              "http://127.0.0.1:45999",
			"LANTERN_DAEMON_TOKEN_FILE": tokenFile,
		},
	}
	cfg := mcpserver.ClientConfig{MCPServers: map[string]mcpserver.ServerEntry{"lantern": entry}}
	guide, err := renderMCPSetupGuide(cfg, false)
	if err != nil {
		t.Fatal(err)
	}

	const jsonHeading = "Claude Code, Claude Desktop and Cursor\n"
	jsonStart := strings.Index(guide, jsonHeading)
	if jsonStart < 0 {
		t.Fatalf("guide has no JSON heading:\n%s", guide)
	}
	jsonStart += len(jsonHeading)
	jsonEnd := strings.Index(guide[jsonStart:], "\n\nFor a new file")
	if jsonEnd < 0 {
		t.Fatalf("guide has no end to the JSON block:\n%s", guide)
	}
	var decoded mcpserver.ClientConfig
	if err := json.Unmarshal([]byte(guide[jsonStart:jsonStart+jsonEnd]), &decoded); err != nil {
		t.Fatalf("guide JSON is invalid: %v\n%s", err, guide)
	}
	if got := decoded.MCPServers["lantern"]; !reflect.DeepEqual(got, entry) {
		t.Errorf("decoded entry = %#v, want %#v", got, entry)
	}

	tomlStart := strings.Index(guide, "[mcp_servers.lantern]\n")
	if tomlStart < 0 {
		t.Fatalf("guide has no Codex TOML:\n%s", guide)
	}
	tomlEnd := strings.Index(guide[tomlStart:], "\n\nOther stdio clients")
	if tomlEnd < 0 {
		t.Fatalf("guide has no end to the Codex TOML:\n%s", guide)
	}
	toml := guide[tomlStart : tomlStart+tomlEnd]
	for _, want := range []string{
		`command = "C:\\Program Files\\Zoë\\My \"Lantern\"\\lantern.exe"`,
		`args = ["mcp"]`,
		`LANTERN_DAEMON_TOKEN_FILE = "C:\\Users\\Zoë\\App Data\\My \"Tokens\"\\token.txt"`,
		`LANTERND_URL = "http://127.0.0.1:45999"`,
	} {
		if !strings.Contains(toml, want) {
			t.Errorf("Codex TOML does not contain %q:\n%s", want, toml)
		}
	}
	if strings.Index(toml, "LANTERND_URL =") > strings.Index(toml, "LANTERN_DAEMON_TOKEN_FILE =") {
		t.Errorf("Codex TOML env is not sorted:\n%s", toml)
	}
}

func TestMCPSetupGuideNonLoopbackWarnsBeforeConfigsAndOmitsTokenFile(t *testing.T) {
	t.Setenv("LANTERND_URL", "")
	t.Setenv(lanternclient.TokenFileEnv, "")
	tokenPath := filepath.Join(t.TempDir(), "secret-token")
	if err := os.WriteFile(tokenPath, []byte("do-not-print-me\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	guide := runMCPSetup(t, "--daemon-url", "https://192.0.2.10:43782", "--token-file", tokenPath)
	note := "For a remote daemon, use HTTPS and supply LANTERN_DAEMON_TOKEN through the\nclient's secure environment. Lantern only reads token files for loopback URLs."
	noteAt := strings.Index(guide, note)
	if noteAt < 0 {
		t.Fatalf("non-loopback guide lacks the HTTPS note:\n%s", guide)
	}
	if headingAt := strings.Index(guide, "Claude Code, Claude Desktop and Cursor"); headingAt < 0 || noteAt > headingAt {
		t.Errorf("HTTPS note should appear before all configs:\n%s", guide)
	}
	for _, unwanted := range []string{tokenPath, "do-not-print-me", lanternclient.TokenFileEnv} {
		if strings.Contains(guide, unwanted) {
			t.Errorf("non-loopback guide contains %q:\n%s", unwanted, guide)
		}
	}
	for _, want := range []string{
		`"LANTERND_URL": "https://192.0.2.10:43782"`,
		`LANTERND_URL = "https://192.0.2.10:43782"`,
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("non-loopback guide does not contain %q:\n%s", want, guide)
		}
	}
}

func TestMCPPrintConfigKeepsRelativeTokenFileAndIsUnchangedBySetupChecks(t *testing.T) {
	t.Setenv("LANTERND_URL", "http://user:pass@127.0.0.1:43782")
	entry := runPrintConfig(t, "--print-config", "--daemon-url", "http://127.0.0.1:45999", "--token-file", "relative-token")
	if got := entry.Env[lanternclient.TokenFileEnv]; got != "relative-token" {
		t.Errorf("%s = %q, want the relative path unchanged", lanternclient.TokenFileEnv, got)
	}
}

func TestMCPSetupGuideNeverPrintsTokenContents(t *testing.T) {
	secret := "setup-secret-do-not-print"
	t.Setenv("LANTERND_URL", "")
	t.Setenv(lanternclient.TokenFileEnv, "")
	t.Setenv("LANTERN_DAEMON_TOKEN", "env-secret-do-not-print")
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	guide := runMCPSetup(t, "--daemon-url", ":45999", "--token-file", path)
	for _, unwanted := range []string{secret, "env-secret-do-not-print"} {
		if strings.Contains(guide, unwanted) {
			t.Fatalf("setup guide contains a secret value %q:\n%s", unwanted, guide)
		}
	}
}

func TestMCPSetupGuideRejectsUnsafeDaemonURLs(t *testing.T) {
	for _, raw := range []string{
		"http://user:hunter2@127.0.0.1:43782",
		"http://127.0.0.1:43782?x=1",
		"http://127.0.0.1:43782#fragment",
		"ftp://127.0.0.1:43782",
		"file:/etc/passwd",
		"http://[::1",
		"http://127.0.0.1:43782\nX",
	} {
		t.Setenv("LANTERND_URL", "")
		var out bytes.Buffer
		err := runMCP(context.Background(), []string{"setup", "--daemon-url", raw}, strings.NewReader(""), &out)
		if err == nil || err.Error() != errUnsafeMCPDaemonURL.Error() {
			t.Errorf("setup URL %q error = %v, want %q", raw, err, errUnsafeMCPDaemonURL)
		}
		if out.Len() != 0 {
			t.Errorf("setup URL %q wrote output: %q", raw, out.String())
		}
		if err != nil && strings.Contains(err.Error(), "hunter2") {
			t.Errorf("unsafe URL error echoed credentials: %v", err)
		}
	}

	t.Setenv("LANTERND_URL", "http://user:hunter2@127.0.0.1:43782?x=1")
	var out bytes.Buffer
	err := runMCP(context.Background(), []string{"setup"}, strings.NewReader(""), &out)
	if err == nil || err.Error() != errUnsafeMCPDaemonURL.Error() {
		t.Errorf("inherited unsafe URL error = %v, want %q", err, errUnsafeMCPDaemonURL)
	}
	if out.Len() != 0 {
		t.Errorf("inherited unsafe URL wrote output: %q", out.String())
	}
}

func TestMCPUsageDescribesSetupAndPrintConfig(t *testing.T) {
	for _, want := range []string{
		"lantern mcp setup [--daemon-url URL] [--token-file FILE]",
		"Run lantern mcp setup for Claude Code, Claude Desktop, Codex, Cursor and",
		"The URL and token file flags apply to setup and --print-config.",
		"LANTERND_URL           daemon base URL (default http://127.0.0.1:43782)",
		"With neither token variable set, a loopback daemon's token file is read",
		"Tools:",
	} {
		if !strings.Contains(mcpserver.Usage, want) {
			t.Errorf("mcp usage does not contain %q:\n%s", want, mcpserver.Usage)
		}
	}
	for _, stale := range []string{
		`{"mcpServers":`,
		"Print that entry instead of running the server:",
		"Runs the MCP stdio server, the bridge between an agent and the daemon.",
	} {
		if strings.Contains(mcpserver.Usage, stale) {
			t.Errorf("mcp usage still contains %q:\n%s", stale, mcpserver.Usage)
		}
	}
}

func TestMCPBareStdioServesInitializeAndToolsListWithoutBanners(t *testing.T) {
	secret := "bare-secret-token"
	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LANTERND_URL", "http://127.0.0.1:45999")
	t.Setenv(lanternclient.TokenFileEnv, tokenPath)
	t.Setenv("LANTERN_DAEMON_TOKEN", "")
	t.Setenv("LANTERND_TOKEN", "")

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := runMCP(context.Background(), nil, strings.NewReader(input), &out); err != nil {
		t.Fatalf("bare mcp: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("bare mcp wrote %d lines, want 2 JSON-RPC responses:\n%s", len(lines), out.String())
	}
	for i, line := range lines {
		var resp struct {
			JSONRPC string                     `json:"jsonrpc"`
			ID      int                        `json:"id"`
			Result  map[string]json.RawMessage `json:"result"`
			Error   json.RawMessage            `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("line %d is not a JSON-RPC response: %v (%q)", i+1, err, line)
		}
		if resp.JSONRPC != "2.0" || resp.ID != i+1 || resp.Result == nil || len(resp.Error) != 0 {
			t.Errorf("response %d = %+v", i+1, resp)
		}
	}
	for _, unwanted := range []string{"Connect Lantern", "mcpServers", secret} {
		if strings.Contains(out.String(), unwanted) {
			t.Errorf("bare stdio output contains %q:\n%s", unwanted, out.String())
		}
	}
}
