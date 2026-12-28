// Package doctor runs preflight checks on a Lantern setup. Every failure it
// reports names the next command to run, because the reason this exists is
// that the failures themselves are silent: a dismissed firewall prompt, a
// multicast boundary that drops mDNS, and a device that is simply off all
// look identical from the outside.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/shx-dow/lantern-go/internal/daemon"
	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/service"
	"github.com/shx-dow/lantern-go/internal/version"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// Status is the outcome of one check.
type Status string

const (
	// Pass means the check succeeded.
	Pass Status = "pass"
	// Warn means something is off that Lantern works around.
	Warn Status = "warn"
	// Fail means the setup is broken, and Fix says what to do about it.
	Fail Status = "fail"
	// Skip means the check does not apply here (e.g. firewall on Linux).
	Skip Status = "skip"
)

// Check is one finding. Detail is the human-readable reason; Fix is the
// concrete next command, present whenever Status is not Pass or Skip.
type Check struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail,omitempty"`
	Fix    string `json:"fix,omitempty"`
}

// Report is the whole run.
type Report struct {
	Checks []Check `json:"checks"`
	// Healthy is true when nothing failed. Warnings do not make a setup
	// unhealthy: they describe a limitation Lantern routes around.
	Healthy bool `json:"healthy"`
}

// Failed reports whether any check failed.
func (r Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

// Options configures a run.
type Options struct {
	// Token is the daemon bearer token; empty means "not supplied", which is
	// itself worth reporting since every call will be refused.
	Token string
	// ProbePeers dials each paired device to test reachability rather than
	// reporting only whether a connection is currently open.
	ProbePeers bool
	// ConfigPath is the daemon config file to inspect. Empty means no path was
	// named, and the check is skipped.
	ConfigPath string
	// ServiceStatus reports whether the always-on daemon service is installed
	// and running. Nil skips the check, which is right for a daemon on another
	// machine or an embedder that does not manage a service.
	ServiceStatus func() (service.Status, error)
}

// mdnsListenWindow is how long the mDNS check listens for an answer. It is
// short because silence is the normal case and says nothing on its own; the
// check exists to detect that multicast cannot leave the host at all.
const mdnsListenWindow = 2 * time.Second

// Run performs the checks against the daemon at base (host:port). It never
// returns an error: a broken setup is the expected input, and every failure
// becomes a Check instead.
func Run(ctx context.Context, client *lanternclient.Client, opts Options) Report {
	r := Report{Healthy: true}
	add := func(c Check) {
		r.Checks = append(r.Checks, c)
		if c.Status == Fail {
			r.Healthy = false
		}
	}

	add(checkBinary())
	add(checkConfig(opts.ConfigPath))

	host := clientHost(client)
	// A daemon on another machine answers with its own paths and addresses.
	// Checks that stat a directory or probe the local network describe this
	// machine, so they only apply when the daemon runs here; otherwise they
	// report a missing directory on the wrong host.
	local := daemonIsLocal(client)

	// The daemon check gates the rest: without it every later call fails for
	// the same single reason, and the state directory needed to name a token
	// path is unknown. It comes before the token check for that reason.
	status, err := client.StatusContext(ctx)
	if err != nil {
		add(daemonCheck(host, err, local))
		add(Check{
			Name:   "token",
			Status: Skip,
			Detail: "not checked: the daemon is unreachable, so the token file cannot be located",
		})
		addServiceCheck(add, opts)
		return r
	}
	add(Check{
		Name:   "daemon",
		Status: Pass,
		Detail: fmt.Sprintf("reachable at %s as %s (%s), lan_only=%v",
			host, orDash(status.DeviceName), orDash(status.PeerID), status.LANOnly),
	})
	addServiceCheck(add, opts)

	stateDir := strings.TrimSpace(status.StateDir)
	if stateDir == "" && local {
		// A daemon older than state_dir in /v1/status. Fall back rather than
		// describing an empty directory. The fallback is this machine's path,
		// so it is only meaningful when the daemon is here too.
		stateDir = paths.Data()
	}
	add(checkDataDir(stateDir, local))
	add(checkToken(opts.Token, stateDir, local))

	add(checkListenAddrs(status.Addrs))
	add(checkP2PPortPinned(status))
	add(checkSharedDirs(status, local))
	add(checkMDNS(ctx, status.Addrs, local))
	add(checkFirewall(status.Addrs, local))
	add(checkDevices(ctx, client, opts.ProbePeers))
	return r
}

// daemonIsLocal reports whether the daemon under inspection runs on this
// machine. It is a variable so tests can describe a remote daemon without a
// second network interface.
var daemonIsLocal = func(c *lanternclient.Client) bool {
	return lanternclient.IsLoopbackURL(c.BaseURL())
}

// checkBinary reports the running build. An old binary is a common source of
// confusion after a flag was added: the daemon runs an old build while the
// operator's shell has a new one.
func checkBinary() Check {
	return Check{
		Name:   "binary",
		Status: Pass,
		Detail: fmt.Sprintf("lantern %s on %s/%s", version.Get().Version, runtime.GOOS, runtime.GOARCH),
	}
}

// checkConfig reads the daemon's config file when one was named. A malformed
// file is a startup failure that looks like a network problem from the CLI, so
// the check runs before the daemon one and names the file. A missing file is
// not a fault: the daemon runs on its built-in defaults without one.
func checkConfig(path string) Check {
	if strings.TrimSpace(path) == "" {
		return Check{
			Name:   "config",
			Status: Skip,
			Detail: "not checked: name a file with --config, or use a loopback daemon URL",
		}
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Check{
				Name:   "config",
				Status: Pass,
				Detail: fmt.Sprintf("no file at %s; built-in defaults apply", path),
			}
		}
		return Check{
			Name:   "config",
			Status: Fail,
			Detail: fmt.Sprintf("cannot read %s: %v", path, err),
			Fix:    fmt.Sprintf("check the permissions on %s", path),
		}
	}
	if _, err := daemon.LoadConfigFile(path); err != nil {
		return Check{
			Name:   "config",
			Status: Fail,
			Detail: err.Error(),
			Fix:    fmt.Sprintf("Back up %s privately, repair the JSON in the original file, then rerun the same doctor command.", path),
		}
	}
	return Check{Name: "config", Status: Pass, Detail: fmt.Sprintf("read %s", path)}
}

const remoteTokenFix = "Read the token file named at startup on the daemon host and supply its contents via --daemon-token or LANTERN_DAEMON_TOKEN."

// checkToken reports whether a token was supplied, since without one every
// API call is refused with 401 and the operator would otherwise see only a
// generic auth failure. The fix names the token file under the daemon's own
// state directory, which is not necessarily the default one.
func checkToken(token, stateDir string, local bool) Check {
	if strings.TrimSpace(token) == "" {
		fix := "export LANTERN_DAEMON_TOKEN=$(cat " + filepath.Join(stateDir, lanternclient.TokenFile) + ")   # or pass --daemon-token"
		if !local || stateDir == "" {
			// The token lives on the daemon's machine, so there is no local
			// file to name.
			fix = remoteTokenFix
		}
		return Check{
			Name:   "token",
			Status: Fail,
			Detail: "no bearer token supplied, so every daemon call will be refused",
			Fix:    fix,
		}
	}
	return Check{Name: "token", Status: Pass, Detail: "bearer token supplied"}
}

// checkDataDir reports where identity and pairings live, and whether that
// directory is present. The directory is the daemon's own state_dir, so a
// daemon started with --data-dir is described correctly rather than as the
// default one.
//
// A missing directory is only a warning, never a failure: the daemon may
// legitimately run under --data-dir somewhere else, and it has already proven
// it has an identity by answering at all. It matters because it is where the
// identity key lives, so its absence on a machine that is not running is how
// a device silently loses its pairings after a reboot.
func checkDataDir(dir string, local bool) Check {
	if !local {
		if dir == "" {
			return Check{
				Name:   "data-dir",
				Status: Skip,
				Detail: "not checked: the daemon does not report where its data directory lives (older build)",
			}
		}
		return Check{
			Name:   "data-dir",
			Status: Skip,
			Detail: fmt.Sprintf("not checked: %s is on the daemon's machine", dir),
		}
	}
	exists, err := osStat(dir)
	switch {
	case err != nil:
		return Check{
			Name:   "data-dir",
			Status: Warn,
			Detail: fmt.Sprintf("%s is not readable: %v", dir, err),
			Fix:    "lantern daemon --data-dir " + dir,
		}
	case !exists:
		return Check{
			Name:   "data-dir",
			Status: Warn,
			Detail: fmt.Sprintf("%s does not exist, so a daemon run without --data-dir will mint a new identity and lose every pairing", dir),
			Fix:    "lantern daemon --data-dir " + dir,
		}
	default:
		return Check{
			Name:   "data-dir",
			Status: Pass,
			Detail: fmt.Sprintf("%s (identity, pairings, and %s live here)",
				dir, filepath.Join(dir, lanternclient.TokenFile)),
		}
	}
}

// daemonCheck turns a failed status call into a diagnosis. Connection refused
// and 401 are different problems and need different fixes, which is why
// APIError carries the status code.
func daemonCheck(host string, err error, local bool) Check {
	var api *lanternclient.APIError
	if errors.As(err, &api) {
		switch api.Code {
		case 401:
			fix := remoteTokenFix
			if local {
				fix = fmt.Sprintf("export LANTERN_DAEMON_TOKEN=$(cat %s)", lanternclient.TokenPath())
			}
			return Check{
				Name:   "daemon",
				Status: Fail,
				Detail: fmt.Sprintf("daemon at %s refused the token (401)", host),
				Fix:    fix,
			}
		default:
			return Check{
				Name:   "daemon",
				Status: Fail,
				Detail: fmt.Sprintf("daemon at %s returned %d: %s", host, api.Code, api.Message),
				Fix:    "lantern daemon",
			}
		}
	}
	return Check{
		Name:   "daemon",
		Status: Fail,
		Detail: fmt.Sprintf("no daemon answering at %s: %v", host, err),
		Fix:    "lantern daemon",
	}
}

// addServiceCheck runs the service check only when a provider was supplied.
// A daemon on another machine has no local service to inspect, so the CLI
// leaves the provider nil for a non-loopback URL.
func addServiceCheck(add func(Check), opts Options) {
	if opts.ServiceStatus == nil {
		return
	}
	add(checkService(opts.ServiceStatus))
}

// checkService reports whether the daemon is installed as a per-user service
// and running. A foreground daemon works but stops with its terminal, so that
// is a warning rather than a failure; a registration that exists but is not
// running is a failure, because the next reboot will not bring it back.
func checkService(status func() (service.Status, error)) Check {
	st, err := status()
	if err != nil {
		return Check{
			Name:   "service",
			Status: Warn,
			Detail: fmt.Sprintf("cannot read the daemon service state: %v", err),
			Fix:    "lantern service status",
		}
	}
	if !st.Supported {
		return Check{
			Name:   "service",
			Status: Skip,
			Detail: "no per-user service mechanism on " + st.Platform + "; run lantern daemon under your init system",
		}
	}
	switch {
	case !st.Installed:
		return Check{
			Name:   "service",
			Status: Warn,
			Detail: "the daemon is not installed as a service, so it stops when its terminal closes",
			Fix:    "lantern service install",
		}
	case !st.Running:
		return Check{
			Name:   "service",
			Status: Fail,
			Detail: st.Detail,
			Fix:    st.Fix,
		}
	case st.Linger != nil && !*st.Linger:
		return Check{
			Name:   "service",
			Status: Warn,
			Detail: st.Detail,
			Fix:    "loginctl enable-linger $USER",
		}
	default:
		return Check{Name: "service", Status: Pass, Detail: st.Detail}
	}
}

// checkListenAddrs separates bindable addresses from ones another machine can
// actually reach. Loopback on the listen side is normal; loopback advertised
// to peers is not, and only loopback plus link-local means nothing is
// dialable from elsewhere on the network.
func checkListenAddrs(addrs []string) Check {
	var routable []string
	for _, a := range addrs {
		if isRoutableAddr(a) {
			routable = append(routable, a)
		}
	}
	if len(addrs) == 0 {
		return Check{
			Name:   "listen-addresses",
			Status: Fail,
			Detail: "the daemon reports no libp2p listen addresses",
			Fix:    "lantern daemon --p2p-port 41001",
		}
	}
	if len(routable) == 0 {
		return Check{
			Name:   "listen-addresses",
			Status: Fail,
			Detail: fmt.Sprintf("only loopback or link-local addresses are advertised (%s), so no other device can dial this one", strings.Join(addrs, ", ")),
			Fix:    "lantern daemon --p2p-port 41001   # a fixed port, so --peer addresses stay valid across restarts",
		}
	}
	return Check{
		Name:   "listen-addresses",
		Status: Pass,
		Detail: fmt.Sprintf("%d routable of %d advertised: %s", len(routable), len(addrs), strings.Join(routable, ", ")),
	}
}

// checkP2PPortPinned warns about the failure mode that costs an afternoon:
// with a random libp2p port, any --peer address recorded for this device
// stops being valid at the next restart, and the symptom looks like the other
// side going offline.
//
// It reads the daemon's own reported p2p_port rather than inferring from an
// address: any single observed port looks plausible, so guessing would either
// miss the problem or cry wolf on a deliberate choice of port.
func checkP2PPortPinned(status lanternclient.Status) Check {
	observed := 0
	for _, a := range status.Addrs {
		if _, port, ok := tcpAddr(a); ok {
			observed = port
			break
		}
	}
	if status.P2PPort == 0 {
		return Check{
			Name:   "p2p-port",
			Status: Warn,
			Detail: fmt.Sprintf("the daemon was started without --p2p-port, so its listen port is random (%d this time) and a --peer address pointing at this device breaks on restart", observed),
			Fix:    "lantern daemon --p2p-port 41001   # then record the new address on the other device with --peer",
		}
	}
	return Check{
		Name:   "p2p-port",
		Status: Pass,
		Detail: fmt.Sprintf("libp2p port pinned at %d, so --peer addresses stay valid across restarts", status.P2PPort),
	}
}

// checkSharedDirs reports whether the directories the daemon shares exist and
// can be read. A missing root fails rather than warns: the daemon was told to
// share it, so the read path that was promised does not exist, and every later
// symptom (an empty listing, a read that looks like a missing file) points
// somewhere else.
//
// A daemon too old to report shared_dirs skips instead of guessing from
// /v1/files, where a missing root is indistinguishable from a root with
// nothing in it.
func checkSharedDirs(status lanternclient.Status, local bool) Check {
	if !local {
		return Check{
			Name:   "shared-dirs",
			Status: Skip,
			Detail: "not checked: the shared directories are on the daemon's machine",
		}
	}
	if status.SharedDirs == nil {
		return Check{
			Name:   "shared-dirs",
			Status: Skip,
			Detail: "the daemon does not report its shared dirs (older build)",
		}
	}
	if len(status.SharedDirs) == 0 {
		return Check{
			Name:   "shared-dirs",
			Status: Warn,
			Detail: "no shared directories: a paired device can list and read nothing here",
			Fix:    "mkdir -p ~/Share && lantern daemon --shared-dirs ~/Share",
		}
	}

	var missing, notDir, unreadable []string
	for _, dir := range status.SharedDirs {
		fi, err := os.Stat(dir)
		switch {
		case os.IsNotExist(err):
			missing = append(missing, dir)
		case err != nil:
			unreadable = append(unreadable, fmt.Sprintf("%s (%v)", dir, err))
		case !fi.IsDir():
			notDir = append(notDir, dir)
		default:
			// Open is enough to learn whether the daemon's user can read the
			// directory without walking it; ReadDir would read every name.
			f, err := os.Open(dir)
			if err != nil {
				unreadable = append(unreadable, fmt.Sprintf("%s (%v)", dir, err))
				continue
			}
			_ = f.Close()
		}
	}

	if len(missing) == 0 && len(notDir) == 0 && len(unreadable) == 0 {
		return Check{
			Name:   "shared-dirs",
			Status: Pass,
			Detail: fmt.Sprintf("%d readable: %s", len(status.SharedDirs), strings.Join(status.SharedDirs, ", ")),
		}
	}

	var problems []string
	if len(missing) > 0 {
		problems = append(problems, "does not exist: "+strings.Join(missing, ", "))
	}
	if len(notDir) > 0 {
		problems = append(problems, "is not a directory: "+strings.Join(notDir, ", "))
	}
	if len(unreadable) > 0 {
		problems = append(problems, "cannot be read: "+strings.Join(unreadable, ", "))
	}
	var fixes []string
	if len(missing) > 0 {
		fixes = append(fixes, "mkdir -p "+strings.Join(quotePaths(missing), " "))
	}
	if len(notDir) > 0 || len(unreadable) > 0 {
		fixes = append(fixes, "move it out of the way or start the daemon with a different --shared-dirs")
	}
	return Check{
		Name:   "shared-dirs",
		Status: Fail,
		Detail: "shared root " + strings.Join(problems, "; "),
		Fix:    strings.Join(fixes, "   # "),
	}
}

// quotePaths makes a path with spaces safe in the fix line without touching
// paths that do not need it.
func quotePaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if strings.ContainsAny(p, " \t'\"") {
			p = "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
		}
		out = append(out, p)
	}
	return out
}

var openMDNSSocket = listenMDNS

// checkMDNS tests whether mDNS announcements can leave this host at all.
//
// It deliberately does not ask whether a peer answered. A silent two-second
// window is the expected result on a single-device machine and on any network
// where nothing else runs Lantern, so "no response" says almost nothing. What
// is worth knowing is whether the multicast socket can be opened and a query
// can be sent, which is the step WSL2 NAT, Docker bridges, and VPN interfaces
// break: the packets never leave, and it looks identical to a device that is
// switched off.
func checkMDNS(ctx context.Context, addrs []string, local bool) Check {
	if !local {
		return Check{
			Name:   "mdns",
			Status: Skip,
			Detail: "not checked: mDNS is a local-network check, and the daemon runs on another machine",
		}
	}
	if len(addrs) == 0 {
		return Check{Name: "mdns", Status: Skip, Detail: "no addresses to announce"}
	}

	conn, err := openMDNSSocket()
	if err != nil {
		return Check{
			Name:   "mdns",
			Status: Warn,
			Detail: fmt.Sprintf("cannot open the multicast socket on UDP 5353: %v", err),
			Fix:    "lantern daemon --peer /ip4/<other-device-ip>/tcp/<port>/p2p/<peer-id>   # static peers skip discovery entirely",
		}
	}
	defer conn.Close()

	listenCtx, cancel := context.WithTimeout(ctx, mdnsListenWindow)
	defer cancel()
	go drainMDNS(conn, listenCtx)

	if err := sendMDNSQuery(conn); err != nil {
		return Check{
			Name:   "mdns",
			Status: Warn,
			Detail: fmt.Sprintf("the multicast socket is open but a query could not be sent: %v", err),
			Fix:    "lantern daemon --peer /ip4/<other-device-ip>/tcp/<port>/p2p/<peer-id>",
		}
	}

	// Nothing answered in the window. That is normal, so this is a Warn with
	// the routes around it rather than a Fail — mDNS is one discovery path
	// and --peer or the DHT cover the gap.
	return Check{
		Name:   "mdns",
		Status: Warn,
		Detail: fmt.Sprintf("multicast works locally, but no Lantern answered within %s; if devices on the same network never appear, multicast is being dropped (WSL2 NAT, Docker, VPN, or corporate Wi-Fi)", mdnsListenWindow),
		Fix:    "lantern daemon --peer /ip4/<other-device-ip>/tcp/<port>/p2p/<peer-id>   # or --no-lan to use the public DHT",
	}
}

// checkFirewall warns on Windows, where the first daemon start raises a
// firewall prompt that silences all inbound discovery if dismissed. Linux and
// macOS need no equivalent, so the check skips rather than inventing a rule
// to inspect.
func checkFirewall(addrs []string, local bool) Check {
	if !local {
		return Check{
			Name:   "firewall",
			Status: Skip,
			Detail: "not checked: the firewall is on the daemon's machine, not this one",
		}
	}
	if runtime.GOOS != "windows" {
		return Check{
			Name:   "firewall",
			Status: Skip,
			Detail: "not applicable on " + runtime.GOOS,
		}
	}
	var ports []string
	for _, a := range addrs {
		if _, port, ok := tcpAddr(a); ok {
			ports = append(ports, strconv.Itoa(port))
		}
	}
	return Check{
		Name:   "firewall",
		Status: Warn,
		Detail: fmt.Sprintf("on Windows, allow inbound TCP for port(s) %s on private networks; a dismissed prompt makes discovery fail silently", orDash(strings.Join(ports, ", "))),
		Fix:    "Windows Security > Firewall & network protection > Allow an app > lantern.exe (Private networks)",
	}
}

// checkDevices reports each paired device: whether it has any known address,
// whether it is connected, and — when probing — whether a dial succeeds.
func checkDevices(ctx context.Context, client *lanternclient.Client, probe bool) Check {
	devices, err := client.DevicesContext(ctx, probe)
	if err != nil {
		return Check{
			Name:   "paired-devices",
			Status: Fail,
			Detail: fmt.Sprintf("cannot list paired devices: %v", err),
			Fix:    "lantern --daemon trust list",
		}
	}
	if len(devices) == 0 {
		return Check{
			Name:   "paired-devices",
			Status: Warn,
			Detail: "no devices are paired, so nothing can be read from or pushed to",
			Fix:    "lantern --daemon pair   # paste the invitation on the other device; or trust add <peer-id> <alias> on each, since trust is one-directional",
		}
	}

	var missing, failed, limited bool
	var details, fixes []string
	for _, d := range devices {
		name := orDash(d.Alias)
		var detail string
		switch {
		case d.Reachable != nil && !*d.Reachable:
			failed = true
			detail = fmt.Sprintf("%s unreachable (probe failed: %s)", name, orDash(d.Error))
			if !d.Online && len(d.ObservedPaths) == 0 && d.KnownAddresses == 0 {
				missing = true
				detail += ", no known address"
			}
		case d.Reachable != nil:
			detail = name + " probe succeeded"
		case d.Online || len(d.ObservedPaths) > 0:
			detail = name + " online"
		case d.KnownAddresses > 0:
			detail = fmt.Sprintf("%s idle (%d addresses, dials on demand)", name, d.KnownAddresses)
		default:
			missing = true
			detail = name + " has no known address yet"
		}
		if len(d.ObservedPaths) > 0 {
			detail += " (connections: " + strings.Join(d.ObservedPaths, ", ") + ")"
			if len(d.ObservedPaths) == 1 && d.ObservedPaths[0] == "limited-circuit" {
				limited = true
				detail += " coordination only"
			}
		}
		details = append(details, detail)
	}
	if failed {
		fixes = append(fixes, "Confirm the remote daemon is running and check its current port and firewall rules.")
	}
	if limited {
		fixes = append(fixes, "For transfers, establish a direct connection on a shared network or allow the peer's TCP or QUIC (UDP) port.")
	}
	if missing {
		fixes = append(fixes, "Check LAN discovery or supply the peer's current address with lantern daemon --peer /ip4/<other-device-ip>/tcp/<port>/p2p/<peer-id>")
	}
	c := Check{Name: "paired-devices", Status: Pass, Detail: strings.Join(details, "; "), Fix: strings.Join(fixes, " ")}
	if len(fixes) > 0 {
		c.Status = Warn
	}
	return c
}

// tcpAddr extracts host and port from a /ip[46]/../tcp/N multiaddr. The host
// defaults to loopback when the multiaddr carries no IP component, which is
// the case for a bare /tcp/N listen address.
func tcpAddr(addr string) (host string, port int, ok bool) {
	parts := strings.Split(strings.TrimPrefix(addr, "/"), "/")
	host = "127.0.0.1"
	for i := 0; i+1 < len(parts); i++ {
		switch parts[i] {
		case "ip4", "ip6":
			host = parts[i+1]
		case "tcp":
			p, err := strconv.Atoi(parts[i+1])
			if err != nil {
				return "", 0, false
			}
			return host, p, true
		}
	}
	return "", 0, false
}

// isRoutableAddr reports whether an address is worth handing to another
// machine: not loopback, not unspecified, and not link-local, which by
// definition only reaches the local segment. IPv6 link-local (fe80::) counts
// as link-local too: it needs a scope and only works on one link.
func isRoutableAddr(addr string) bool {
	host, _, ok := tcpAddr(addr)
	if !ok {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
		return false
	}
	return true
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// clientHost recovers the host:port a client is pointed at, for messages.
func clientHost(c *lanternclient.Client) string {
	base := c.BaseURL()
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}
