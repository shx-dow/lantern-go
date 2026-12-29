// Package mcpserver is a thin MCP stdio shim over lanternd's localhost v1
// API (api/openapi.yaml). No transfer logic lives here: every tool proxies to
// the daemon, so the shim cannot drift from the CLI or SDKs.
//
// It runs as `lantern mcp`. Wire it into an MCP client with:
//
//	{"mcpServers": {"lantern": {"command": "lantern", "args": ["mcp"]}}}
//
// Env: LANTERND_URL (default http://127.0.0.1:43782),
// LANTERN_DAEMON_TOKEN (or LANTERND_TOKEN), and LANTERN_DAEMON_TOKEN_FILE.
// With no token variable set, a loopback daemon's persisted token file is read
// automatically, so the shim works on a fresh local setup with no exports.
package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shx-dow/lantern-go/internal/filesearch"
	"github.com/shx-dow/lantern-go/internal/lineread"
	"github.com/shx-dow/lantern-go/internal/version"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const (
	// mcpVersion is the Model Context Protocol revision this shim speaks.
	mcpVersion = "2024-11-05"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string  `json:"jsonrpc"`
	ID      any     `json:"id,omitempty"`
	Result  any     `json:"result,omitempty"`
	Error   *rpcErr `json:"error,omitempty"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema any    `json:"inputSchema"`
}

func tools() []toolDef {
	obj := func(props map[string]any, required ...string) map[string]any {
		// A nil variadic slice marshals to null, which is not a valid JSON
		// Schema value for "required" and is rejected outright by strict MCP
		// clients. Emit an empty array when every property is optional.
		if required == nil {
			required = []string{}
		}
		return map[string]any{"type": "object", "properties": props, "required": required}
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	num := func(desc string) map[string]any { return map[string]any{"type": "number", "description": desc} }
	// Declared as a boolean so a model sends a JSON bool. Declaring a flag as a
	// string invites "no"/"off"/"0", which read as false without complaint —
	// see isTruthyArg for why the handler still accepts strings.
	boolean := func(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }
	arr := func(desc string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
	}
	return []toolDef{
		{"share", "Advertise a local file and return its share code", obj(map[string]any{"path": str("Local file path to share"), "ttl_seconds": num("Auto-cancel after N seconds (0 = daemon default)")}, "path")},
		{"fetch", "Fetch a share code into out_dir", obj(map[string]any{"code": str("Share code"), "out_dir": str("Destination directory (default: the daemon's ~/Downloads)")}, "code")},
		{"status", "Daemon and device status (peer ID, device name, LAN mode)", obj(map[string]any{})},
		{"discover", "Self status, paired devices (listed even when not connected), and connected peers", obj(map[string]any{})},
		{"transfers", "List live transfers", obj(map[string]any{"kind": str("Filter: share|fetch (omit for all)")})},
		{"transfer", "Get one transfer snapshot", obj(map[string]any{"id": str("Transfer ID (= share code)")}, "id")},
		{"history", "Recent terminal transfers", obj(map[string]any{})},
		{"cancel", "Cancel/revoke a transfer", obj(map[string]any{"id": str("Transfer ID (= share code)")}, "id")},
		{"trust_list", "List paired devices with the tier each one holds. The tier is what the pairing actually allows: none, read, or read-write.", obj(map[string]any{})},
		{"trust_add", "Pair a device. Defaults to tier read, which cannot write; ask for read-write only when the user wants that device to place files here. writable_roots may only narrow this device's writable dirs, never widen them.", obj(map[string]any{
			"peer_id":        str("Peer ID to pair"),
			"alias":          str("Human alias"),
			"tier":           str("none | read | read-write (default read)"),
			"writable_roots": arr("Restrict this device to these dirs (must be inside this device's writable dirs)"),
		}, "peer_id")},
		{"trust_set", "Change what an already-paired device may do, without re-adding it. Fields left unset keep their current value.", obj(map[string]any{
			"device":         str("Device alias or peer ID"),
			"tier":           str("none | read | read-write"),
			"writable_roots": arr("Restrict this device to these dirs; empty clears the restriction"),
		}, "device")},
		{"trust_remove", "Unpair a device", obj(map[string]any{"peer_id": str("Peer ID or alias to unpair")}, "peer_id")},
		{"files", "List local shared-dir files", obj(map[string]any{"dir": str("Subdirectory (omit for roots)")})},
		{"grep", "Search readable UTF-8 files for literal text. Returns matching lines with paths and line numbers. Check truncated and binary_skipped.", obj(map[string]any{
			"device":      str("Paired device alias or peer ID"),
			"dir":         str("Directory to search recursively (omit for all readable shares)"),
			"query":       str("Literal single-line text"),
			"glob":        str("Case-sensitive filename glob, e.g. *.go (default *)"),
			"ignore_case": boolean("Ignore case in the text query"),
			"limit":       map[string]any{"type": "integer", "minimum": 1, "maximum": filesearch.MaxLimit, "default": filesearch.DefaultLimit, "description": "Maximum matching lines"},
		}, "device", "query")},
		{"find", "Recursively search readable files by name. If truncated, narrow dir. Does not read file contents.", obj(map[string]any{
			"device":    str("Paired device alias or peer ID"),
			"pattern":   str("Case-sensitive filename glob, e.g. *.pdf"),
			"dir":       str("Directory to search (omit for all readable roots)"),
			"since":     str("Modified on or after YYYY-MM-DD UTC"),
			"before":    str("Modified before YYYY-MM-DD UTC"),
			"min_bytes": map[string]any{"type": "integer", "minimum": 0, "description": "Inclusive minimum file size in bytes"},
			"max_bytes": map[string]any{"type": "integer", "minimum": 0, "description": "Inclusive maximum file size in bytes"},
			"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": filesearch.MaxLimit, "default": filesearch.DefaultLimit, "description": "Maximum matches"},
		}, "device", "pattern")},
		{"remote_files", "List files on a paired peer, connecting if needed", obj(map[string]any{"peer_id": str("Paired peer ID"), "dir": str("Subdirectory (omit for roots)")}, "peer_id")},
		{"devices", "List paired devices with aliases and status. Start here when the user names a device. Probe=true dials each one to test real reachability; by default 'online' only means a connection is open right now, so an idle device looks offline.", obj(map[string]any{"probe": boolean("Dial each device and report reachability (default false)")})},
		{"read", "Read a file from a paired device. Device may be an alias or a peer ID. Text comes back as text, binary as base64.", obj(map[string]any{
			"device": str("Device alias (e.g. laptop) or peer ID"),
			"path":   str("Path inside a shared dir on that device; a bare name is resolved there"),
			"head":   map[string]any{"type": "integer", "minimum": 1, "description": "First N UTF-8 lines. Choose one line selector instead of offset/length."},
			"tail":   map[string]any{"type": "integer", "minimum": 1, "description": "Last N UTF-8 lines. Exclusive with head, lines and byte ranges."},
			"lines":  str("Inclusive UTF-8 line range, e.g. 5-10. Exclusive with other selectors and byte ranges."),
			"offset": num("Byte offset to start from (default 0)"),
			"length": num("Max bytes to return (default 256KB, max 8MB)"),
		}, "device", "path")},
		{"stat", "Get size and modification time for a path on a paired device", obj(map[string]any{
			"device": str("Device alias or peer ID"),
			"path":   str("Path inside a shared dir on that device; a bare name is resolved there"),
		}, "device", "path")},
		{"push", "Send a local file or directory to a paired device. A directory is archived and expanded on the receiving side, creating a tree there. Fails if the target refuses writes, or if the destination exists (see overwrite).", obj(map[string]any{
			"to":          str("Destination device alias (e.g. nas) or peer ID"),
			"path":        str("Local file or directory to send"),
			"remote_path": str("Destination path on that device (default: the source's base name)"),
			"overwrite":   boolean("Replace the destination if it already exists (default false). A directory push replaces the whole tree; it does not merge."),
		}, "to", "path")},
	}
}

type daemonClient = lanternclient.Client

func newDaemonClient() (*daemonClient, error) {
	return lanternclient.NewFromEnvChecked()
}

func callTool(ctx context.Context, c *daemonClient, name string, args map[string]any) (any, error) {
	str := func(k string) string {
		v, _ := args[k].(string)
		return v
	}
	num := func(k string) int64 {
		switch v := args[k].(type) {
		case float64:
			return int64(v)
		case int64:
			return v
		case int:
			return int64(v)
		}
		return 0
	}
	switch name {
	case "share":
		if str("path") == "" {
			return nil, fmt.Errorf("path is required")
		}
		body := map[string]any{"path": str("path")}
		if v, ok := args["ttl_seconds"]; ok && v != nil {
			body["ttl_seconds"] = num("ttl_seconds")
		}
		return c.Do(http.MethodPost, "/v1/shares", body)
	case "fetch":
		if str("code") == "" {
			return nil, fmt.Errorf("code is required")
		}
		body := map[string]any{"code": str("code")}
		// Omit the field when the caller did not name a directory, so the
		// daemon's per-user default applies instead of an empty path.
		if out := str("out_dir"); out != "" {
			body["out_dir"] = out
		}
		return c.Do(http.MethodPost, "/v1/fetches", body)
	case "status":
		return c.Do(http.MethodGet, "/v1/status", nil)
	case "discover":
		self, err := c.Do(http.MethodGet, "/v1/status", nil)
		if err != nil {
			return nil, err
		}
		peers, err := c.Do(http.MethodGet, "/v1/peers", nil)
		if err != nil {
			return nil, err
		}
		// Paired devices are listed even when they are not connected: pairing
		// opens no connection, and an agent that sees only live peers cannot
		// tell a missing pairing from an idle device.
		devices, err := c.Devices(false)
		if err != nil {
			if !lanternclient.IsUnavailable(err) {
				return nil, err
			}
			devices = nil
		}
		if devices == nil {
			devices = []lanternclient.Device{}
		}
		return map[string]any{"self": self, "devices": devices, "peers": (func() any {
			if m, ok := peers.(map[string]any); ok {
				return m["peers"]
			}
			return peers
		})()}, nil
	case "transfers":
		path := "/v1/transfers"
		if k := str("kind"); k != "" {
			path += "?kind=" + url.QueryEscape(k)
		}
		return c.Do(http.MethodGet, path, nil)
	case "transfer":
		if str("id") == "" {
			return nil, fmt.Errorf("id is required")
		}
		return c.Do(http.MethodGet, "/v1/transfers/"+str("id"), nil)
	case "history":
		return c.Do(http.MethodGet, "/v1/history", nil)
	case "cancel":
		if str("id") == "" {
			return nil, fmt.Errorf("id is required")
		}
		_, err := c.Do(http.MethodDelete, "/v1/transfers/"+str("id"), nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{"cancelled": str("id")}, nil
	case "trust_list":
		return c.Do(http.MethodGet, "/v1/trust", nil)
	case "trust_add":
		if str("peer_id") == "" {
			return nil, fmt.Errorf("peer_id is required")
		}
		body := map[string]any{"peer_id": str("peer_id"), "alias": str("alias")}
		if t := str("tier"); t != "" {
			body["tier"] = t
		}
		if err := copyWritableRoots(body, args); err != nil {
			return nil, err
		}
		return c.Do(http.MethodPost, "/v1/trust", body)
	case "trust_set":
		dev := str("device")
		if dev == "" {
			return nil, fmt.Errorf("device is required (use trust_list to see aliases)")
		}
		body := map[string]any{}
		if t := str("tier"); t != "" {
			body["tier"] = t
		}
		if err := copyWritableRoots(body, args); err != nil {
			return nil, err
		}
		if len(body) == 0 {
			return nil, fmt.Errorf("nothing to change: pass tier and/or writable_roots")
		}
		return c.Do(http.MethodPatch, "/v1/trust/"+url.PathEscape(dev), body)
	case "trust_remove":
		if str("peer_id") == "" {
			return nil, fmt.Errorf("peer_id is required")
		}
		_, err := c.Do(http.MethodDelete, "/v1/trust/"+str("peer_id"), nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{"removed": str("peer_id")}, nil
	case "files":
		path := "/v1/files"
		if d := str("dir"); d != "" {
			path += "?dir=" + url.QueryEscape(d)
		}
		return c.Do(http.MethodGet, path, nil)
	case "find", "grep":
		for k, v := range args {
			if v == nil {
				return nil, fmt.Errorf("%s: %s cannot be null", name, k)
			}
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if name == "grep" {
			o := filesearch.GrepOptions{Limit: filesearch.DefaultLimit, Glob: "*"}
			if err := dec.Decode(&o); err != nil {
				return nil, fmt.Errorf("grep: %w", err)
			}
			return filesearch.Grep(ctx, c, o)
		}
		o := filesearch.Options{Limit: filesearch.DefaultLimit}
		if err := dec.Decode(&o); err != nil {
			return nil, fmt.Errorf("find: %w", err)
		}
		return filesearch.Find(ctx, c, o)
	case "remote_files":
		if str("peer_id") == "" {
			return nil, fmt.Errorf("peer_id is required")
		}
		path := "/v1/peers/" + url.PathEscape(str("peer_id")) + "/files"
		if d := str("dir"); d != "" {
			path += "?dir=" + url.QueryEscape(d)
		}
		return c.Do(http.MethodGet, path, nil)
	case "devices":
		path := "/v1/devices"
		if args["probe"] != nil && isTruthyArg(args["probe"]) {
			path += "?probe=1"
		}
		return c.Do(http.MethodGet, path, nil)
	case "read":
		// A misspelled selector must not fall back to the default byte read.
		for key := range args {
			switch key {
			case "device", "path", "offset", "length", "head", "tail", "lines":
			default:
				return nil, fmt.Errorf("unknown read argument %q", key)
			}
		}
		dev, path := str("device"), str("path")
		if dev == "" {
			return nil, fmt.Errorf("device is required (use devices to list aliases)")
		}
		if path == "" {
			return nil, fmt.Errorf("path is required")
		}
		for _, mode := range []string{"head", "tail", "lines"} {
			v, ok := args[mode]
			if !ok {
				continue
			}
			if len(args) != 3 {
				return nil, fmt.Errorf("choose one line selector without offset or length")
			}
			value := str(mode)
			if mode != "lines" {
				raw, err := json.Marshal(v)
				if err != nil {
					return nil, err
				}
				value = string(raw)
			}
			sel, err := lineread.Parse(mode, value)
			if err != nil {
				return nil, err
			}
			return lineread.Read(ctx, c, dev, path, sel)
		}
		q := url.Values{}
		q.Set("path", path)
		if v := num("offset"); v > 0 {
			q.Set("offset", strconv.FormatInt(v, 10))
		}
		if v := num("length"); v > 0 {
			q.Set("length", strconv.FormatInt(v, 10))
		}
		return c.DoTransferContext(ctx, http.MethodGet, "/v1/peers/"+url.PathEscape(dev)+"/read?"+q.Encode(), nil)
	case "stat":
		dev, path := str("device"), str("path")
		if dev == "" || path == "" {
			return nil, fmt.Errorf("device and path are required")
		}
		q := url.Values{}
		q.Set("path", path)
		return c.Do(http.MethodGet, "/v1/peers/"+url.PathEscape(dev)+"/stat?"+q.Encode(), nil)
	case "push":
		to, path := str("to"), str("path")
		if to == "" {
			return nil, fmt.Errorf("to is required (use devices to list aliases)")
		}
		if path == "" {
			return nil, fmt.Errorf("path is required")
		}
		body := map[string]any{"to": to, "path": path}
		if rp := str("remote_path"); rp != "" {
			body["remote_path"] = rp
		}
		body["overwrite"] = isTruthyArg(args["overwrite"])
		return c.DoTransferContext(ctx, http.MethodPost, "/v1/pushes", body)
	default:
		return nil, fmt.Errorf("unknown tool %q", name)
	}
}

// Only an explicitly empty array may clear a restriction.
func copyWritableRoots(body, args map[string]any) error {
	v, present := args["writable_roots"]
	if !present {
		return nil
	}
	items, ok := v.([]any)
	if !ok {
		return fmt.Errorf("writable_roots must be an array of strings")
	}
	roots := make([]string, len(items))
	for i, item := range items {
		root, ok := item.(string)
		if !ok || strings.TrimSpace(root) == "" {
			return fmt.Errorf("writable_roots[%d] must be a non-blank string", i)
		}
		roots[i] = root
	}
	body["writable_roots"] = roots
	return nil
}

// isTruthyArg reads a flag that may arrive as a bool, a string, or a number.
//
// Tools are called by models, which send "true" as a string about as often as a
// bool, so both are accepted — and a number, which the push tool's own parser
// used to drop on the floor. The schemas declare these flags as booleans, so a
// well-behaved client sends a JSON bool and none of this matters.
//
// Anything unrecognised is false rather than an error: a flag that was not
// clearly requested should not replace a file, and the safe direction for
// "overwrite" is the one where nothing is destroyed.
func isTruthyArg(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "1", "true", "yes":
			return true
		}
	case float64:
		return t != 0
	}
	return false
}

type server struct {
	dc  *daemonClient
	out *bufio.Writer
}

func (s *server) respond(id any, result any) {
	enc := json.NewEncoder(s.out)
	_ = enc.Encode(rpcResponse{JSONRPC: "2.0", ID: id, Result: result})
	_ = s.out.Flush()
}

func (s *server) respondErr(id any, code int, msg string) {
	enc := json.NewEncoder(s.out)
	_ = enc.Encode(rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcErr{Code: code, Message: msg}})
	_ = s.out.Flush()
}

func (s *server) handle(ctx context.Context, req rpcRequest) {
	// Notifications carry no id and get no response.
	isNotification := req.ID == nil
	switch req.Method {
	case "initialize":
		if isNotification {
			return
		}
		s.respond(req.ID, map[string]any{
			"protocolVersion": mcpVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			// The version reported to the host must be the same one
			// `lantern version` prints, or an agent and a human disagree
			// about which build they are talking to.
			"serverInfo": map[string]any{"name": "lantern", "version": version.Get().Version},
		})
	case "notifications/initialized", "notifications/cancelled":
		return
	case "ping":
		if !isNotification {
			s.respond(req.ID, map[string]any{})
		}
	case "tools/list":
		if isNotification {
			return
		}
		s.respond(req.ID, map[string]any{"tools": tools()})
	case "tools/call":
		if isNotification {
			return
		}
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			s.respondErr(req.ID, -32602, "invalid params: "+err.Error())
			return
		}
		if p.Arguments == nil {
			p.Arguments = map[string]any{}
		}
		v, err := callTool(ctx, s.dc, p.Name, p.Arguments)
		if err != nil {
			text, _ := json.Marshal(map[string]any{"error": err.Error()})
			s.respond(req.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": string(text)}}, "isError": true})
			return
		}
		text, _ := json.Marshal(v)
		s.respond(req.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": string(text)}}})
	default:
		if !isNotification {
			s.respondErr(req.ID, -32601, "method not found: "+req.Method)
		}
	}
}

// releaseReader unblocks a reader parked in Read, when it is able to be.
//
// Closing the done channel inside Serve releases the reader goroutine if it is
// waiting to send, but not if it is parked in in.Read() -- which is where it
// spends nearly all of its life. A reader that is also a Closer can be
// unblocked outright; os.Stdin and io.PipeReader both are.
//
// Called from every cancellation return, and only those. There are two of them
// -- the select arm and the check before handle -- and doing it in only one
// leaves the goroutine parked whenever the select happens to take the request
// arm while a cancellation is also pending. On a normal return the caller still
// owns in, and closing it would take away a reader they may reuse.
func releaseReader(in io.Reader) {
	if closer, ok := in.(io.ReadCloser); ok {
		_ = closer.Close()
	}
}

// Serve runs the JSON-RPC loop over in and out until the input is exhausted
// or ctx is cancelled. It is exported and parameterised so the shim can be
// driven from a test or from another program rather than only as a process.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	dc, err := newDaemonClient()
	if err != nil {
		return err
	}
	s := &server{dc: dc, out: bufio.NewWriter(out)}

	// Reading happens on its own goroutine, because the cancellation check
	// cannot live in the read loop.
	//
	// It used to: `if ctx.Err() != nil` sat between two lines, so it was only
	// ever reached once a line had already arrived. While waiting for the next
	// request -- which is the state a stdio transport spends nearly all of its
	// life in -- the loop was parked inside Scan and never looked at ctx at
	// all. A cancelled context therefore hung the process until the host
	// happened to close stdin, which is the opposite of what the comment above
	// this function claimed.
	type scanned struct {
		line string
		err  error
	}
	lines := make(chan scanned)
	// Closed on the way out, so the reader goroutine abandons a pending send
	// instead of leaking on a channel nobody is reading any more.
	done := make(chan struct{})
	defer close(done)

	go func() {
		defer close(lines)
		scan := bufio.NewScanner(in)
		scan.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for scan.Scan() {
			select {
			case lines <- scanned{line: scan.Text()}:
			case <-done:
				return
			}
		}
		if err := scan.Err(); err != nil {
			select {
			case lines <- scanned{err: err}:
			case <-done:
			}
		}
	}()

	for {
		select {
		// A cancelled context means the host went away; stop reading rather
		// than blocking on a stdin that will never deliver more.
		case <-ctx.Done():
			releaseReader(in)
			return ctx.Err()
		case next, ok := <-lines:
			if !ok {
				return nil
			}
			if next.err != nil {
				return next.err
			}
			line := strings.TrimSpace(next.line)
			if line == "" {
				continue
			}
			var req rpcRequest
			if err := json.Unmarshal([]byte(line), &req); err != nil {
				continue
			}
			// Checked here as well as in the select above. Reading ahead means
			// a request can already be queued and waiting by the time ctx is
			// cancelled, and then both cases in the select are ready -- so the
			// select may choose the request. Without this, cancelling during a
			// slow handle would let the next queued request start a share or a
			// fetch after the caller asked for neither.
			if ctx.Err() != nil {
				releaseReader(in)
				return ctx.Err()
			}
			s.handle(ctx, req)
		}
	}
}

// Usage is the agent shim's help text, also shown by `lantern help mcp`.
const Usage = `lantern mcp
lantern mcp setup [--daemon-url URL] [--token-file FILE]
lantern mcp --print-config [--daemon-url URL] [--token-file FILE]

Run lantern mcp setup for Claude Code, Claude Desktop, Codex, Cursor and
other stdio clients. It prints instructions and configuration for this
installation without changing any client files.

An MCP client launches lantern mcp over stdio. Run lantern setup first,
then lantern pair to connect another device. Use --print-config for JSON
alone. The URL and token file flags apply to setup and --print-config.

Daemon environment:

  LANTERND_URL           daemon base URL (default http://127.0.0.1:43782)
  LANTERN_DAEMON_TOKEN   daemon bearer token (or LANTERND_TOKEN)
  LANTERND_TOKEN         same
  LANTERN_DAEMON_TOKEN_FILE
                         token file, for a daemon with a custom --data-dir

With neither token variable set, a loopback daemon's token file is read
automatically, so registering the command above is enough.

Tools:
  devices                      paired devices with aliases and status
                               (probe=true dials each for real reachability)
  read                         read a file from a paired device
  stat                         size and modification time for a path
  push                         send a local file or directory to a paired device
  share, fetch, transfers, transfer, history, cancel
  trust_list, trust_add, trust_set, trust_remove
  files, remote_files, find, grep, status, discover
`
