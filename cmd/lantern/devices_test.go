package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestRenderDevices(t *testing.T) {
	var empty bytes.Buffer
	renderDevices(&empty, nil, nil)
	wantEmpty := "No paired devices.\nRun lantern pair here, then accept the invitation on the other device.\n"
	if empty.String() != wantEmpty {
		t.Errorf("empty output:\n%q\nwant:\n%q", empty.String(), wantEmpty)
	}

	paired := []lanternclient.TrustEntry{
		{PeerID: "12D3one", Alias: "nas", Tier: "read-write"},
		{PeerID: "12D3two", Tier: "read"},
		{PeerID: "12D3three", Alias: "tablet", Tier: "none"},
		{PeerID: "12D3four", Alias: "odd", Tier: "other"},
		{PeerID: "12D3five", Alias: "second", Tier: "read-write"},
	}
	snapshot := []lanternclient.Device{
		{PeerID: "12D3one", Online: false, KnownAddresses: 2},
		{PeerID: "12D3two", Online: true},
		{PeerID: "12D3three", Online: true},
		{PeerID: "12D3five", Online: false, KnownAddresses: 4},
	}
	var buf bytes.Buffer
	renderDevices(&buf, paired, snapshot)
	got := buf.String()
	for _, want := range []string{
		"5 paired devices\n",
		"Device", "Connection", "Access on this device",
		"nas      not connected  read and write",
		"12D3two  connected      read only",
		"tablet   connected      none",
		"odd      unknown        unknown",
		"second   not connected  read and write",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output is missing %q:\n%s", want, got)
		}
	}
	footer := "Writes also require this device to allow writes to the destination."
	if strings.Count(got, footer) != 1 {
		t.Errorf("footer appears %d times, want once:\n%s", strings.Count(got, footer), got)
	}
	for _, lowLevel := range []string{"known address", "/ip4/", "peer_id"} {
		if strings.Contains(got, lowLevel) {
			t.Errorf("output leaked %q:\n%s", lowLevel, got)
		}
	}

	var single bytes.Buffer
	renderDevices(&single, []lanternclient.TrustEntry{{PeerID: "12D3peer", Tier: "read"}}, nil)
	wantSingle := "1 paired device\n" +
		"Device    Connection  Access on this device\n" +
		"12D3peer  unknown     read only\n"
	if single.String() != wantSingle {
		t.Errorf("single device output:\n%s\nwant:\n%s", single.String(), wantSingle)
	}
}

func TestRenderTrustListShared(t *testing.T) {
	var empty bytes.Buffer
	renderTrustList(&empty, nil)
	if got, want := empty.String(), "no paired devices\n"; got != want {
		t.Errorf("empty output = %q, want %q", got, want)
	}

	var buf bytes.Buffer
	renderTrustList(&buf, []lanternclient.TrustEntry{
		{PeerID: "12D3one", Alias: "nas", Tier: "read-write", WritableRoots: []string{"/srv/share", "/mnt/notes"}},
		{PeerID: "12D3two", Tier: "read"},
	})
	got := buf.String()
	for _, want := range []string{
		"12D3one", "nas", "read-write", "/srv/share,/mnt/notes",
		"12D3two", "(no alias)", "read", "(this device's writable dirs)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("trust list output is missing %q:\n%s", want, got)
		}
	}
}

func TestDevicesRedirectedMatchesTrustList(t *testing.T) {
	withTerminalSeams(t, true, false)
	body := `{"trusted":[{"peer_id":"12D3kooONE","alias":"nas","tier":"read-write","writable_roots":["/srv/share"]}]}`
	d := newEmptyDaemon(t, body)
	stdout, stderr, code := drive(t, d, "devices")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	trustD := newEmptyDaemon(t, body)
	trustOut, stderr, code := drive(t, trustD, "trust", "list")
	if code != 0 {
		t.Fatalf("trust list exit %d: %s", code, stderr)
	}
	if stdout != trustOut {
		t.Errorf("redirected devices differs from trust list:\n%s\n---\n%s", stdout, trustOut)
	}
	for _, want := range []string{"12D3kooONE", "nas", "read-write", "/srv/share"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("redirected devices output is missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "Connection") || strings.Contains(stdout, "read and write") {
		t.Errorf("redirected devices printed the terminal table:\n%s", stdout)
	}
	if got, want := d.calledURIs(), []string{"GET /v1/trust"}; !reflect.DeepEqual(got, want) {
		t.Errorf("redirected devices called %v, want %v (no snapshot)", got, want)
	}
}

func TestDevicesTerminalUsesTrustAndSnapshot(t *testing.T) {
	withTerminalSeams(t, false, true)
	d := newFakeDaemon(t)
	stdout, stderr, code := drive(t, d, "devices")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{
		"1 paired device", "nas", "connected", "read and write",
		"Writes also require this device to allow writes to the destination.",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("devices output is missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "12D3kooONE") {
		t.Errorf("devices should show the alias rather than the peer ID:\n%s", stdout)
	}
	if got, want := d.calledURIs(), []string{"GET /v1/trust", "GET /v1/devices"}; !reflect.DeepEqual(got, want) {
		t.Errorf("terminal devices called %v, want %v (without probing)", got, want)
	}
}

func TestDevicesJSONMatchesTrustListJSON(t *testing.T) {
	d := newFakeDaemon(t)
	stdoutDevices, stderr, code := drive(t, d, "--json", "devices")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got, want := d.calledURIs(), []string{"GET /v1/trust"}; !reflect.DeepEqual(got, want) {
		t.Errorf("devices --json called %v, want %v", got, want)
	}

	dTrust := newFakeDaemon(t)
	stdoutTrust, stderr, code := drive(t, dTrust, "--json", "trust", "list")
	if code != 0 {
		t.Fatalf("trust list exit %d: %s", code, stderr)
	}
	if stdoutDevices != stdoutTrust {
		t.Errorf("devices --json differs from trust list --json:\n%s\n---\n%s", stdoutDevices, stdoutTrust)
	}
}

func TestDevicesDegradesToUnknownWhenSnapshotFails(t *testing.T) {
	withTerminalSeams(t, false, true)
	d := newFakeDaemon(t)
	d.fail("/v1/devices", 503)
	stdout, stderr, code := drive(t, d, "devices")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"nas", "unknown", "read and write"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("degraded output is missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "connected") && !strings.Contains(stdout, "not connected") {
		t.Errorf("a failed snapshot reported a connection state:\n%s", stdout)
	}
}

func TestDevicesFailsWhenTrustListFails(t *testing.T) {
	d := newFakeDaemon(t)
	d.fail("/v1/trust", 500)
	stdout, stderr, code := drive(t, d, "devices")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr, "refused on purpose") {
		t.Errorf("error does not name the trust failure: %q", stderr)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Errorf("failed devices printed to stdout: %q", stdout)
	}
	if requested(d, "GET /v1/devices") {
		t.Errorf("devices still asked for a snapshot after the trust error: %v", d.called())
	}
}

func TestDevicesEmptySkipsSnapshot(t *testing.T) {
	d := newEmptyDaemon(t, `{"trusted":[]}`)
	stdout, stderr, code := drive(t, d, "devices")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if want := "no paired devices\n"; stdout != want {
		t.Errorf("empty output:\n%q\nwant:\n%q", stdout, want)
	}
	if got, want := d.calledURIs(), []string{"GET /v1/trust"}; !reflect.DeepEqual(got, want) {
		t.Errorf("empty devices called %v, want %v", got, want)
	}
}

func TestDevicesTerminalEmptySkipsSnapshot(t *testing.T) {
	withTerminalSeams(t, false, true)
	d := newEmptyDaemon(t, `{"trusted":[]}`)
	stdout, stderr, code := drive(t, d, "devices")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := "No paired devices.\nRun lantern pair here, then accept the invitation on the other device.\n"
	if stdout != want {
		t.Errorf("empty terminal output:\n%q\nwant:\n%q", stdout, want)
	}
	if got, want := d.calledURIs(), []string{"GET /v1/trust"}; !reflect.DeepEqual(got, want) {
		t.Errorf("empty terminal devices called %v, want %v", got, want)
	}
}

func TestDevicesBuiltCLIRedirectedMatchesTrustList(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "paired with roots",
			body: `{"trusted":[{"peer_id":"12D3kooONE","alias":"nas","tier":"read-write","writable_roots":["/srv/share","/mnt/notes"]},{"peer_id":"12D3kooTWO","tier":"read"}]}`,
		},
		{name: "empty", body: `{"trusted":[]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newEmptyDaemon(t, tc.body)
			devicesOut, stderr, code := d.runAgainst(t, "devices")
			if code != 0 {
				t.Fatalf("devices exit %d: %s", code, stderr)
			}
			if got, want := d.calledURIs(), []string{"GET /v1/trust"}; !reflect.DeepEqual(got, want) {
				t.Errorf("built CLI redirected devices called %v, want %v", got, want)
			}

			trustD := newEmptyDaemon(t, tc.body)
			trustOut, stderr, code := trustD.runAgainst(t, "trust", "list")
			if code != 0 {
				t.Fatalf("trust list exit %d: %s", code, stderr)
			}
			if devicesOut != trustOut {
				t.Errorf("built CLI redirected devices differs from trust list:\n%s\n---\n%s", devicesOut, trustOut)
			}
			if tc.name == "paired with roots" {
				for _, want := range []string{
					"12D3kooONE", "nas", "read-write", "/srv/share,/mnt/notes",
					"12D3kooTWO", "(no alias)", "(this device's writable dirs)",
				} {
					if !strings.Contains(devicesOut, want) {
						t.Errorf("built CLI output is missing %q:\n%s", want, devicesOut)
					}
				}
			} else if want := "no paired devices\n"; devicesOut != want {
				t.Errorf("built CLI empty output = %q, want %q", devicesOut, want)
			}
		})
	}
}
