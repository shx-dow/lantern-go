package main

import (
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const devicesUsage = `lantern devices [--json]

List paired devices and the access each has on this device. The other
device controls what you can do there.

A connection is shown only while it is open. A device can be available
without an open connection. An unknown connection means Lantern could
not confirm its state. This command does not contact paired devices.

In a terminal, Lantern shows connection status. Piped or redirected output
uses the same format as lantern trust list.

Use lantern trust list for peer IDs and writable roots. Use lantern
discover for connection details.

Flags:
  --json    print the same JSON as lantern trust list --json
`

// encodeTrustList is the JSON form shared by `trust list` and `devices`.
func encodeTrustList(enc *json.Encoder, trusted []lanternclient.TrustEntry) {
	enc.Encode(map[string]any{"trusted": trusted})
}

// renderTrustList is the plain text form shared by `trust list` and redirected
// `devices` output.
func renderTrustList(w io.Writer, trusted []lanternclient.TrustEntry) {
	if len(trusted) == 0 {
		fmt.Fprintln(w, "no paired devices")
		return
	}
	for _, p := range trusted {
		name := p.Alias
		if name == "" {
			name = "(no alias)"
		}
		fmt.Fprintf(w, "%s  %-24s  %-10s %s\n", p.PeerID, name, p.Tier, rootSummary(p.WritableRoots))
	}
}

func renderDevices(w io.Writer, paired []lanternclient.TrustEntry, snapshot []lanternclient.Device) {
	if len(paired) == 0 {
		fmt.Fprintln(w, "No paired devices.")
		fmt.Fprintln(w, "Run lantern pair on the device with your files, then lantern pair - on the other device.")
		return
	}

	online := make(map[string]bool, len(snapshot))
	for _, d := range snapshot {
		online[d.PeerID] = d.Online
	}

	noun := "devices"
	if len(paired) == 1 {
		noun = "device"
	}
	fmt.Fprintf(w, "%d paired %s\n", len(paired), noun)

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Device\tConnection\tAccess on this device")
	writes := false
	for _, p := range paired {
		name := p.Alias
		if name == "" {
			name = p.PeerID
		}
		connection := "unknown"
		if on, ok := online[p.PeerID]; ok {
			if on {
				connection = "connected"
			} else {
				connection = "not connected"
			}
		}
		access := deviceAccess(p.Tier)
		if access == "read and write" {
			writes = true
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", name, connection, access)
	}
	tw.Flush()
	if writes {
		fmt.Fprintln(w, "Writes also require this device to allow writes to the destination.")
	}
}

func deviceAccess(tier string) string {
	switch tier {
	case "read":
		return "read only"
	case "read-write":
		return "read and write"
	case "none":
		return "none"
	default:
		return "unknown"
	}
}
