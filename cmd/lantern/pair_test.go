package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// The whole point of `lantern pair` is that the invitation is the only thing a
// person has to move. The CLI has to print it so it can be copied, and say what
// to do with it on the other side.
func TestPairPrintsAnInvitationToPaste(t *testing.T) {
	d := newFakeDaemon(t)

	stdout, stderr, code := d.runAgainst(t, "pair")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"lantern-pair1.invitation", "lantern pair <invitation>", "Single use"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("pair output is missing %q:\n%s", want, stdout)
		}
	}
	if !strings.Contains(strings.Join(d.called(), " "), "POST /v1/pairing/invitations") {
		t.Errorf("pair did not ask the daemon for an invitation: %v", d.called())
	}
}

// A redeemed invitation names who was paired, so the next command can use the
// alias instead of a 52-character peer ID.
func TestPairRedeemingNamesTheOtherDevice(t *testing.T) {
	d := newFakeDaemon(t)

	stdout, stderr, code := d.runAgainst(t, "pair", "lantern-pair1.invitation")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"paired with laptop", "12D3kooLAPTOP", "read", "lantern remote-files laptop"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("redeem output is missing %q:\n%s", want, stdout)
		}
	}
}

func TestPairJSONIsOneObjectEitherWay(t *testing.T) {
	d := newFakeDaemon(t)

	stdout, stderr, code := d.runAgainst(t, "--json", "pair")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var inv map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &inv); err != nil {
		t.Fatalf("--json pair is not one JSON object: %v\n%s", err, stdout)
	}
	if inv["invitation"] == "" || inv["expires_at"] == "" {
		t.Errorf("--json pair lost a field: %v", inv)
	}

	stdout, stderr, code = d.runAgainst(t, "--json", "pair", "lantern-pair1.invitation")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &res); err != nil {
		t.Fatalf("--json redeem is not one JSON object: %v\n%s", err, stdout)
	}
	if res["peer_id"] != "12D3kooLAPTOP" || res["tier"] != "read" {
		t.Errorf("--json redeem lost a field: %v", res)
	}
}

// A pasted share code, a peer ID, or two invitations is a usage problem, and it
// must be named rather than sent to the daemon as an invitation.
func TestPairRefusesExtraArguments(t *testing.T) {
	d := newFakeDaemon(t)
	_, stderr, code := d.runAgainst(t, "pair", "one", "two")
	if code == 0 {
		t.Fatal("two invitations were accepted")
	}
	if !strings.Contains(stderr, "usage: lantern pair") {
		t.Errorf("refusal does not show the usage:\n%s", stderr)
	}
}

// --ttl is a duration, so "0" or a negative value is refused by the CLI rather
// than turned into an invitation that is already dead.
func TestPairRefusesANonPositiveTTL(t *testing.T) {
	d := newFakeDaemon(t)
	for _, ttl := range []string{"-5m", "500ms"} {
		_, stderr, code := d.runAgainst(t, "pair", "--ttl", ttl)
		if code == 0 {
			t.Errorf("--ttl %s was accepted", ttl)
			continue
		}
		if !strings.Contains(stderr, "--ttl") {
			t.Errorf("--ttl %s failed with %q, which does not name the flag", ttl, stderr)
		}
	}
}

// pairTestDaemon is an isolated daemon for the interactive pair flow. It
// records every request so a test can prove that only the returned peer was
// asked for its shared roots.
type pairTestDaemon struct {
	*httptest.Server
	mu          sync.Mutex
	requests    []string
	invitation  string
	expiresAt   string
	redeem      map[string]any
	redeemError string
	roots       []map[string]any
	rootsStatus int
	rootsWait   bool
}

func newPairTestDaemon(t *testing.T) *pairTestDaemon {
	t.Helper()
	d := &pairTestDaemon{
		invitation: "lantern-pair1.c2VjcmV0.1760000000",
		expiresAt:  "2026-11-21T10:10:00Z",
		redeem: map[string]any{
			"peer_id": "12D3kooLAPTOP", "device_name": "laptop", "tier": "read",
		},
		roots: []map[string]any{{"name": "/home/me/Documents", "is_dir": true}},
	}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.requests = append(d.requests, r.Method+" "+r.URL.RequestURI())
		invitation, expiresAt := d.invitation, d.expiresAt
		redeem, redeemError := d.redeem, d.redeemError
		roots, rootsStatus, rootsWait := d.roots, d.rootsStatus, d.rootsWait
		d.mu.Unlock()

		ok := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/pairing/invitations":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"invitation": invitation, "expires_at": expiresAt})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/pairing/redeem":
			if redeemError != "" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": redeemError})
				return
			}
			ok(redeem)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/peers/") && strings.HasSuffix(r.URL.Path, "/files"):
			if rootsWait {
				<-r.Context().Done()
				return
			}
			if rootsStatus != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(rootsStatus)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "shared roots unavailable"})
				return
			}
			ok(map[string]any{"files": roots})
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "no route for " + r.URL.Path})
		}
	}))
	t.Cleanup(d.Close)
	return d
}

func (d *pairTestDaemon) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.requests...)
}

func (d *pairTestDaemon) client() *lanternclient.Client {
	return lanternclient.New(d.URL, "")
}

func TestInteractivePairInvitationPrintsCopyableCommandOnce(t *testing.T) {
	d := newPairTestDaemon(t)
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{}, strings.NewReader(""), &out, true)
	got := out.String()

	expires, err := time.Parse(time.RFC3339, d.expiresAt)
	if err != nil {
		t.Fatal(err)
	}
	wantExpiry := expires.Local().Format("2006-01-02 15:04:05 -0700")
	for _, want := range []string{
		"Keep this one-time invitation private. It expires at " + wantExpiry + ".",
		"For a new pairing, each device can read the other's shared folders.",
		"Pairing never grants write access. Existing permissions stay the same.",
		"On the other device, run lantern pair - first",
		"At the prompt, paste this entire line before it expires:",
		"  lantern pair " + d.invitation,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("interactive invitation is missing %q:\n%s", want, got)
		}
	}
	if strings.Count(got, d.invitation) != 1 {
		t.Errorf("invitation was shown %d times, want once:\n%s", strings.Count(got, d.invitation), got)
	}
	if strings.Contains(got, "Send this invitation") {
		t.Errorf("interactive invitation kept the non-interactive copy:\n%s", got)
	}
	if calls := d.calls(); len(calls) != 1 || calls[0] != "POST /v1/pairing/invitations" {
		t.Errorf("interactive mint called more than the invitation route: %v", calls)
	}
}

func TestInteractivePairInvitationWithoutExpirySaysSo(t *testing.T) {
	var out bytes.Buffer
	inv := lanternclient.PairInvitation{
		Invitation: "lantern-pair1.c2VjcmV0.1760000000",
		ExpiresAt:  "not a time",
	}
	if err := printPairInvitation(&out, inv); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "Keep this one-time invitation private. The expiry time is unavailable.") {
		t.Errorf("malformed expiry did not use the fallback sentence:\n%s", got)
	}
	if !strings.Contains(got, "  lantern pair "+inv.Invitation) {
		t.Errorf("malformed expiry lost the command:\n%s", got)
	}
}

func TestInteractivePairInvitationRejectsUnsafeText(t *testing.T) {
	for _, invitation := range []string{
		"",
		"not-an-invitation",
		"lantern-pair1.secret\nlantern pair",
		"lantern-pair1.secret;rm -rf /",
		"lantern-pair1.\x1b[31mred",
	} {
		var out bytes.Buffer
		err := printPairInvitation(&out, lanternclient.PairInvitation{
			Invitation: invitation,
			ExpiresAt:  "2026-11-21T10:10:00Z",
		})
		if err == nil || err.Error() != "the daemon returned an invalid invitation" {
			t.Errorf("invitation %q failed with %v, want the invalid-invitation error", invitation, err)
		}
		if out.Len() != 0 {
			t.Errorf("unsafe invitation %q was printed:\n%s", invitation, out.String())
		}
	}
}

func TestInteractivePairRedemptionListsReturnedPeerRoots(t *testing.T) {
	d := newPairTestDaemon(t)
	d.redeem = map[string]any{
		"peer_id": "12D3kooLAPTOP", "device_name": "x", "tier": "read",
	}
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{
		positional: []string{d.invitation},
	}, strings.NewReader(""), &out, true)
	got := out.String()

	for _, want := range []string{
		"Paired with x.",
		"Checking shared folders...",
		"Shared folders on x:",
		"  /home/me/Documents",
		"Find up to five files:",
		`  lantern find 12D3kooLAPTOP: "*" --limit 5`,
		"lantern read with the returned path and --head 10",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("interactive redemption is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "lantern find x:") {
		t.Errorf("the command used the device name instead of the peer ID:\n%s", got)
	}
	if strings.Contains(got, "remote-files") {
		t.Errorf("interactive redemption kept the non-interactive hint:\n%s", got)
	}
	wantCalls := []string{
		"POST /v1/pairing/redeem",
		"GET /v1/peers/12D3kooLAPTOP/files",
	}
	if calls := d.calls(); strings.Join(calls, "\n") != strings.Join(wantCalls, "\n") {
		t.Errorf("interactive redemption called %v, want %v", calls, wantCalls)
	}
}

func TestInteractivePairRedemptionReportsNoSharedFolders(t *testing.T) {
	d := newPairTestDaemon(t)
	d.roots = []map[string]any{}
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{
		positional: []string{d.invitation},
	}, strings.NewReader(""), &out, true)
	got := out.String()

	for _, want := range []string{
		"laptop responded with no shared folders.",
		"To share a folder, run lantern setup on that device.",
		"You do not need to pair again.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("empty-root output is missing %q:\n%s", want, got)
		}
	}
	wantCalls := []string{
		"POST /v1/pairing/redeem",
		"GET /v1/peers/12D3kooLAPTOP/files",
	}
	if calls := d.calls(); strings.Join(calls, "\n") != strings.Join(wantCalls, "\n") {
		t.Errorf("empty-root check called %v, want %v", calls, wantCalls)
	}
}

func TestInteractivePairRedemptionMissingRootsKeepsPairingUnverified(t *testing.T) {
	d := newPairTestDaemon(t)
	d.roots = nil
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{
		positional: []string{d.invitation},
	}, strings.NewReader(""), &out, true)
	got := out.String()

	for _, want := range []string{
		"Paired with laptop.",
		"Pairing succeeded, but Lantern could not verify access to shared folders.",
		"  lantern ls 12D3kooLAPTOP:",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing-root output is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "no shared folders") {
		t.Errorf("missing roots were reported as confirmed empty:\n%s", got)
	}
}

func TestInteractivePairRedemptionFailureKeepsPairing(t *testing.T) {
	d := newPairTestDaemon(t)
	d.rootsStatus = http.StatusBadGateway
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{
		positional: []string{d.invitation},
	}, strings.NewReader(""), &out, true)
	got := out.String()

	for _, want := range []string{
		"Pairing succeeded, but Lantern could not verify access to shared folders.",
		"Check sharing on the other device, then try:",
		"  lantern ls 12D3kooLAPTOP:",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("failed-root output is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(strings.ToLower(got), "unreachable") {
		t.Errorf("root failure implied the device is unreachable:\n%s", got)
	}
	wantCalls := []string{
		"POST /v1/pairing/redeem",
		"GET /v1/peers/12D3kooLAPTOP/files",
	}
	if calls := d.calls(); strings.Join(calls, "\n") != strings.Join(wantCalls, "\n") {
		t.Errorf("failed-root check called %v, want %v", calls, wantCalls)
	}
}

func TestInteractivePairRedemptionTimeoutKeepsPairing(t *testing.T) {
	oldTimeout := pairRootsTimeout
	pairRootsTimeout = 25 * time.Millisecond
	t.Cleanup(func() { pairRootsTimeout = oldTimeout })

	d := newPairTestDaemon(t)
	d.rootsWait = true
	start := time.Now()
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{
		positional: []string{d.invitation},
	}, strings.NewReader(""), &out, true)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("root check took %s, want the short bound", elapsed)
	}
	got := out.String()
	for _, want := range []string{
		"Pairing succeeded, but Lantern could not verify access to shared folders.",
		"  lantern ls 12D3kooLAPTOP:",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("timed-out root output is missing %q:\n%s", want, got)
		}
	}
}

func TestInteractivePairRedemptionOmitsUnsafePeerCommand(t *testing.T) {
	d := newPairTestDaemon(t)
	d.redeem = map[string]any{
		"peer_id": "bad peer;rm -rf /", "device_name": "laptop", "tier": "read",
	}
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{
		positional: []string{d.invitation},
	}, strings.NewReader(""), &out, true)
	got := out.String()

	if strings.Contains(got, "lantern ls") || strings.Contains(got, "lantern find") {
		t.Errorf("unsafe peer ID became a command:\n%s", got)
	}
	if !strings.Contains(got, "Run lantern devices to review the pairing.") {
		t.Errorf("unsafe peer ID did not use the review fallback:\n%s", got)
	}
	if calls := d.calls(); len(calls) != 1 || calls[0] != "POST /v1/pairing/redeem" {
		t.Errorf("unsafe peer ID still triggered a root request: %v", calls)
	}
}

func TestInteractivePairRedemptionSanitizesUntrustedText(t *testing.T) {
	d := newPairTestDaemon(t)
	d.redeem = map[string]any{
		"peer_id": "12D3kooLAPTOP", "device_name": "bad\x1b[31mname", "tier": "read",
	}
	d.roots = []map[string]any{{"name": "/home/\x1b[31msecret", "is_dir": true}}
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{
		positional: []string{d.invitation},
	}, strings.NewReader(""), &out, true)
	got := out.String()

	if strings.ContainsAny(got, "\x1b\r") {
		t.Errorf("interactive output contains terminal control characters:\n%q", got)
	}
	if strings.Contains(got, "bad\x1b") || strings.Contains(got, "\x1b[31msecret") {
		t.Errorf("untrusted text was printed unchanged:\n%q", got)
	}
	if !strings.Contains(got, "  lantern find 12D3kooLAPTOP:") {
		t.Errorf("sanitized output lost the real peer command:\n%s", got)
	}
}

func TestPairPromptAcceptsOnlyInvitationOrPrintedCommand(t *testing.T) {
	const inv = "lantern-pair1.c2VjcmV0.1760000000"
	for _, line := range []string{inv, "  lantern pair " + inv + "\r\n"} {
		var out bytes.Buffer
		got, err := promptPairInvitation(strings.NewReader(line), &out)
		if err != nil || got != inv || !strings.Contains(out.String(), "Paste the invitation") || strings.Contains(out.String(), inv) {
			t.Fatalf("prompt: %q, %v, output %q", got, err, out.String())
		}
	}
	for _, line := range []string{"", "lantern pair", "lantern pair " + inv + " --json", inv + ";echo", "other pair " + inv} {
		var out bytes.Buffer
		got, err := promptPairInvitation(strings.NewReader(line), &out)
		if err == nil || got != "" || strings.Contains(err.Error()+out.String(), inv) {
			t.Errorf("unsafe or malformed input: %q, %v", got, err)
		}
	}
}

func TestInteractivePairRedemptionReadsInvitationFromStdin(t *testing.T) {
	d := newPairTestDaemon(t)
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{
		positional: []string{"-"},
	}, strings.NewReader(d.invitation+"\n"), &out, true)
	got := out.String()

	if !strings.Contains(got, "Paired with laptop.") {
		t.Errorf("stdin redemption did not pair:\n%s", got)
	}
	wantCalls := []string{
		"POST /v1/pairing/redeem",
		"GET /v1/peers/12D3kooLAPTOP/files",
	}
	if calls := d.calls(); strings.Join(calls, "\n") != strings.Join(wantCalls, "\n") {
		t.Errorf("stdin redemption called %v, want %v", calls, wantCalls)
	}
}

func TestNonInteractivePairKeepsLegacyCopy(t *testing.T) {
	d := newPairTestDaemon(t)
	var out bytes.Buffer
	runPairWith(context.Background(), d.client(), cliOptions{
		positional: []string{d.invitation},
	}, strings.NewReader(""), &out, false)
	got := out.String()

	for _, want := range []string{
		"paired with laptop (12D3kooLAPTOP) at tier read",
		"both devices are paired; try `lantern remote-files laptop`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("non-interactive output is missing %q:\n%s", want, got)
		}
	}
	if calls := d.calls(); len(calls) != 1 || calls[0] != "POST /v1/pairing/redeem" {
		t.Errorf("non-interactive redemption should not check roots: %v", calls)
	}
}

func TestShouldGuidePairOnlyForPlainInteractiveTerminals(t *testing.T) {
	oldIn, oldOut := pairStdinIsTerminal, pairStdoutIsTerminal
	t.Cleanup(func() {
		pairStdinIsTerminal, pairStdoutIsTerminal = oldIn, oldOut
	})

	for _, tc := range []struct {
		name string
		opts cliOptions
		in   bool
		out  bool
		want bool
	}{
		{"plain", cliOptions{}, true, true, true},
		{"json", cliOptions{jsonOut: true}, true, true, false},
		{"check peer", cliOptions{pairCheckPeer: "p"}, true, true, false},
		{"verify read", cliOptions{pairReadPath: "x"}, true, true, false},
		{"stdin redirected", cliOptions{}, false, true, false},
		{"stdout redirected", cliOptions{}, true, false, false},
	} {
		pairStdinIsTerminal = func(*os.File) bool { return tc.in }
		pairStdoutIsTerminal = func(*os.File) bool { return tc.out }
		if got := shouldGuidePair(tc.opts, nil, nil); got != tc.want {
			t.Errorf("%s: shouldGuidePair = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestInteractivePairRedemptionRedactsInvitationEcho(t *testing.T) {
	invitation := "lantern-pair1.c2VjcmV0.1760000000"
	for _, msg := range []string{
		"could not redeem " + invitation,
		"could not redeem c2VjcmV0",
	} {
		err := redactPairInvitationError(errors.New(msg), invitation)
		if err == nil || err.Error() != "could not redeem the invitation" {
			t.Errorf("error %q was not redacted: %v", msg, err)
		}
	}
	plain := errors.New("invitation expired")
	if got := redactPairInvitationError(plain, invitation); got != plain {
		t.Errorf("a non-echoing error was changed: %v", got)
	}
}
