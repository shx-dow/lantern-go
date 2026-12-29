package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/pkg/lantern"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func stubCLITerminal(t *testing.T, in, out, errOut bool) {
	t.Helper()
	oldIn, oldOut, oldErr := cliStdinIsTerminal, cliStdoutIsTerminal, cliStderrIsTerminal
	cliStdinIsTerminal = func(*os.File) bool { return in }
	cliStdoutIsTerminal = func(*os.File) bool { return out }
	cliStderrIsTerminal = func(*os.File) bool { return errOut }
	t.Cleanup(func() {
		cliStdinIsTerminal, cliStdoutIsTerminal, cliStderrIsTerminal = oldIn, oldOut, oldErr
	})
}

type cliTestTimeoutError struct{}

func (cliTestTimeoutError) Error() string   { return "i/o timeout" }
func (cliTestTimeoutError) Timeout() bool   { return true }
func (cliTestTimeoutError) Temporary() bool { return true }

func apiErr(code int, message string) error {
	return &lanternclient.APIError{Code: code, Message: message}
}

type diagCase struct {
	name      string
	op        cliOp
	err       error
	want      string
	noDetail  bool
	exact     string
	contains  string
	forbidden []string
}

func runDiagCases(t *testing.T, cases []diagCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, ok := diagnoseCLIError(tc.op, tc.err)
			if !ok {
				t.Fatalf("did not classify %v", tc.err)
			}
			if d.message != tc.want {
				t.Fatalf("message = %q, want %q", d.message, tc.want)
			}
			if tc.noDetail && d.detail != "" {
				t.Fatalf("detail = %q, want omitted", d.detail)
			}
			if !tc.noDetail && d.detail == "" {
				t.Fatalf("detail is empty, want diagnostic detail")
			}
			if tc.exact != "" && d.detail != tc.exact {
				t.Fatalf("detail = %q, want %q", d.detail, tc.exact)
			}
			if tc.contains != "" && !strings.Contains(d.detail, tc.contains) {
				t.Fatalf("detail = %q, want it to contain %q", d.detail, tc.contains)
			}
			for _, secret := range tc.forbidden {
				if strings.Contains(d.message, secret) || strings.Contains(d.detail, secret) {
					t.Fatalf("diagnosis leaked %q: message=%q detail=%q", secret, d.message, d.detail)
				}
			}
		})
	}
}

func TestDiagnoseCLIKnownErrors(t *testing.T) {
	pathErr := func(op, path string, err error) error {
		return &os.PathError{Op: op, Path: path, Err: err}
	}
	daemonRefused := func(path string) error {
		return fmt.Errorf("daemon %s: %w (is lanternd running at http://127.0.0.1:43782?)", path,
			&url.Error{Op: "Post", URL: "http://127.0.0.1:43782" + path,
				Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}})
	}
	noSuchFile := func(prefix string) error {
		return fmt.Errorf("%s: %w", prefix, pathErr("stat", filepath.Join("tmp", "missing.txt"), fs.ErrNotExist))
	}

	runDiagCases(t, []diagCase{
		// Daemon connection refused.
		{name: "local daemon refused", op: opLocalFiles,
			err:  &url.Error{Op: "Get", URL: "http://127.0.0.1:43782/v1/files", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}},
			want: cliMsgDaemonRefused, noDetail: true},
		{name: "send daemon refused", op: opSend, err: daemonRefused("/v1/shares"), want: cliMsgDaemonRefused, noDetail: true},
		{name: "pair daemon refused", op: opPair, err: daemonRefused("/v1/pair/redeem"), want: cliMsgDaemonRefused, noDetail: true},

		// Unknown paired device.
		{name: "remote unknown device", op: opRemoteFiles, want: cliMsgNoPairedDevice, noDetail: true,
			err: apiErr(http.StatusNotFound, `no paired device named "nas" (see lantern trust list)`)},
		{name: "push unknown device", op: opPush, want: cliMsgNoPairedDevice, noDetail: true,
			err: apiErr(http.StatusNotFound, `no paired device named "nas" (see lantern trust list)`)},
		{name: "devices unknown device", op: opDevices, want: cliMsgNoPairedDevice, noDetail: true,
			err: apiErr(http.StatusNotFound, `no paired device named "nas" (see lantern trust list)`)},
		{name: "get unknown device", op: opGet, want: cliMsgNoPairedDevice, noDetail: true,
			err: apiErr(http.StatusNotFound, `no paired device named "nas" (see lantern trust list)`)},

		// Pair invitations.
		{name: "pair expired", op: opPair, want: cliMsgInvitationExpired, noDetail: true,
			err: apiErr(http.StatusBadRequest, `invitation expired; run "lantern pair" again for a new one`)},
		{name: "pair used", op: opPair, want: cliMsgInvitationUsed, noDetail: true,
			err: errors.New(`invitation already used; run "lantern pair" again for a new one`)},
		{name: "pair unknown", op: opPair, want: cliMsgInvitationUnknown, noDetail: true,
			err: errors.New(`invitation is not known to that device; run "lantern pair" there for a new one`)},
		{name: "pair malformed", op: opPair, want: cliMsgInvitationMalformed, noDetail: true,
			err: errors.New("malformed invitation: bad secret")},
		{name: "pair not an invitation", op: opPair, want: cliMsgInvitationMalformed, noDetail: true,
			err: errors.New(`that is not a pairing invitation (it starts with "lantern-pair1.")`)},
		{name: "pair empty local invitation", op: opPair, want: cliMsgInvitationMalformed, noDetail: true,
			err: errors.New("pairing invitation is empty")},
		{name: "pair empty daemon invitation", op: opPair, want: cliMsgInvitationMalformed, noDetail: true,
			err: apiErr(http.StatusBadRequest, "invitation must not be empty")},
		{name: "pair expired does not echo invitation", op: opPair, want: cliMsgInvitationExpired, noDetail: true,
			err:       apiErr(http.StatusBadRequest, "invitation expired; lantern-pair1.super-secret.1760000000"),
			forbidden: []string{"super-secret", "lantern-pair1."}},
		{name: "pair peer lookup multiline", op: opPair, want: cliMsgPairUnreachable,
			contains: "find the device that minted this invitation",
			err:      apiErr(http.StatusBadGateway, "dial supplied pairing addresses: dial backoff\nfind the device that minted this invitation (are both devices online?): no peers found for code: context deadline exceeded")},
		{name: "pair reach other device", op: opPair, err: errors.New("reach the other device: context deadline exceeded"),
			want: cliMsgPairUnreachable, contains: "reach the other device"},

		// Push uploads that may have landed are decided before permission/path tests.
		{name: "push unconfirmed receipt detail", op: opPush, want: cliMsgUploadUnconfirmed, exact: "unexpected EOF",
			err: apiErr(http.StatusBadGateway, "push unconfirmed. The receiver may have saved the data. Check the destination before retrying. Could not read the full receipt: unexpected EOF")},
		{name: "push unconfirmed permission receipt stays unconfirmed", op: opPush, want: cliMsgUploadUnconfirmed, exact: "permission denied",
			err: apiErr(http.StatusBadGateway, "push unconfirmed. The receiver may have saved the data. Check the destination before retrying. Could not read the full receipt: permission denied")},
		{name: "push unconfirmed without marker", op: opPush, want: cliMsgUploadUnconfirmed, contains: "push unconfirmed",
			err: errors.New("push unconfirmed. The receiver may have saved the data. Check the destination before retrying.")},
		{name: "push digest missing unconfirmed", op: opPush, want: cliMsgUploadUnconfirmed,
			contains: "reported no digest, so the copy cannot be verified (sent abc123)",
			err:      apiErr(http.StatusBadGateway, "the receiving device reported no digest, so the copy cannot be verified (sent abc123)")},
		{name: "push digest mismatch unconfirmed", op: opPush, want: cliMsgUploadUnconfirmed,
			contains: "digest mismatch: sent abc123, remote reported def456",
			err:      apiErr(http.StatusBadGateway, "digest mismatch: sent abc123, remote reported def456")},
		{name: "push transport unexpected EOF strips url error", op: opPush, want: cliMsgUploadUnconfirmed, exact: "unexpected EOF",
			err: fmt.Errorf("daemon /v1/pushes: %w (is lanternd running at http://alice:hunter2@127.0.0.1:43782?)",
				&url.Error{Op: "Post", URL: "http://alice:hunter2@127.0.0.1:43782/v1/pushes", Err: io.ErrUnexpectedEOF}),
			forbidden: []string{"alice", "hunter2", "is lanternd running", "http://"}},
		{name: "push transport EOF", op: opPush, want: cliMsgUploadUnconfirmed, exact: "EOF",
			err: fmt.Errorf("daemon /v1/pushes: %w", &url.Error{Op: "Post", URL: "http://127.0.0.1:43782/v1/pushes", Err: io.EOF})},
		{name: "push transport reset", op: opPush, want: cliMsgUploadUnconfirmed,
			err: fmt.Errorf("daemon /v1/pushes: %w", &url.Error{Op: "Post", URL: "http://127.0.0.1:43782/v1/pushes",
				Err: &net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)}})},
		{name: "push transport winsock reset", op: opPush, want: cliMsgUploadUnconfirmed,
			err: fmt.Errorf("daemon /v1/pushes: %w", &url.Error{Op: "Post", URL: "http://127.0.0.1:43782/v1/pushes",
				Err: os.NewSyscallError("read", syscall.Errno(10054))})},
		{name: "push transport deadline strips credentials", op: opPush, want: cliMsgUploadUnconfirmed, exact: "context deadline exceeded",
			err: fmt.Errorf("daemon /v1/pushes: %w (is lanternd running at http://alice:hunter2@127.0.0.1:43782?)",
				&url.Error{Op: "Post", URL: "http://alice:hunter2@127.0.0.1:43782/v1/pushes?token=tok123", Err: context.DeadlineExceeded}),
			forbidden: []string{"alice", "hunter2", "tok123", "http://"}},
		{name: "push transport net timeout", op: opPush, want: cliMsgUploadUnconfirmed, contains: "i/o timeout",
			err: fmt.Errorf("daemon /v1/pushes: %w", cliTestTimeoutError{})},
		{name: "push transport os deadline", op: opPush, want: cliMsgUploadUnconfirmed, exact: "daemon /v1/pushes: i/o timeout",
			err: fmt.Errorf("daemon /v1/pushes: %w", os.ErrDeadlineExceeded)},

		// Filesystem permissions.
		{name: "local typed permission", op: opLocalFiles, want: cliMsgPermissionDenied, contains: "notes",
			err: pathErr("readdir", filepath.Join("shared", "notes"), fs.ErrPermission)},
		{name: "remote files permission text", op: opRemoteFiles, want: cliMsgPermissionDenied, contains: "permission denied",
			err: apiErr(http.StatusBadGateway, "open /shared/notes: permission denied")},
		{name: "get operation not permitted", op: opGet, want: cliMsgPermissionDenied, contains: "operation not permitted",
			err: errors.New("open /shared/notes: operation not permitted")},
		{name: "push windows access denied", op: opPush, want: cliMsgPermissionDenied, contains: "Access is denied.",
			err: apiErr(http.StatusBadGateway, `open C:\shared\notes: Access is denied.`)},
		{name: "send typed permission", op: opSend, want: cliMsgPermissionDenied, contains: "secret.txt",
			err: fmt.Errorf("stat path: %w", pathErr("stat", "secret.txt", fs.ErrPermission))},
		{name: "receive staging permission text", op: opReceive, want: cliMsgPermissionDenied, contains: "permission denied",
			err: errors.New("create staging file: permission denied")},

		// Local shared folders.
		{name: "local listing outside shared dirs", op: opLocalFiles, want: cliMsgLocalSharedMissing, contains: "outside shared dirs",
			err: apiErr(http.StatusBadRequest, `dir "missing" is outside shared dirs`)},
		{name: "local resolve dir missing", op: opLocalFiles, want: cliMsgLocalSharedMissing, contains: "resolve dir:",
			err: errors.New("resolve dir: lstat /srv/missing: no such file or directory")},
		{name: "local read dir windows missing", op: opLocalFiles, want: cliMsgLocalSharedMissing, contains: "The system cannot find the path specified.",
			err: errors.New(`read dir: open C:\missing: The system cannot find the path specified.`)},

		// Read denial, peer reachability, remote paths, destination missing.
		{name: "read denied", op: opRemoteFiles, want: cliMsgReadDenied, noDetail: true,
			err: apiErr(http.StatusBadGateway, "remote: not paired for read access")},
		{name: "receive read denied", op: opReceive, want: cliMsgReadDenied, noDetail: true,
			err: errors.New("remote: not paired for read access")},
		{name: "remote peer not on network yet", op: opRemoteFiles, want: cliMsgPeerUnreachable, contains: "not on this network yet",
			err: apiErr(http.StatusBadGateway, "peer 12D3kooONE is not on this network yet; pair it, or make sure it is switched on")},
		{name: "get could not dial", op: opGet, want: cliMsgPeerUnreachable, contains: "could not dial known addresses",
			err: errors.New("could not dial known addresses or refresh them for 12D3kooONE: dial backoff")},
		{name: "remote could not connect after lookup", op: opRemoteFiles, want: cliMsgPeerUnreachable, contains: "after address lookup",
			err: errors.New("could not connect to 12D3kooONE after address lookup: context deadline exceeded")},
		{name: "receive connect failure", op: opReceive, want: cliMsgPeerUnreachable, contains: "connect:",
			err: errors.New("connect: dial tcp 127.0.0.1:4001: connection refused")},
		{name: "remote path not in shared dirs", op: opRemoteFiles, want: cliMsgRemotePathMissing, contains: "notes.md",
			err: apiErr(http.StatusBadGateway, `remote: path "notes.md" is not in any shared dir on this device`)},
		{name: "get path outside shared dirs", op: opGet, want: cliMsgRemotePathMissing, contains: "outside shared dirs",
			err: errors.New(`path "..\\secret" is outside shared dirs`)},
		{name: "remote path must name entry", op: opRemoteFiles, want: cliMsgRemotePathMissing, contains: "must name a file or directory",
			err: apiErr(http.StatusBadGateway, `remote: path "x" must name a file or directory inside a shared dir`)},
		{name: "get open missing", op: opGet, want: cliMsgRemotePathMissing, contains: "missing.txt",
			err: errors.New("open /shared/missing.txt: no such file or directory")},
		{name: "get no entry for path", op: opGet, want: cliMsgRemotePathMissing, contains: "missing.txt",
			err: errors.New(`remote: no entry for "missing.txt"`)},
		{name: "get resolve path missing", op: opGet, want: cliMsgRemotePathMissing, contains: "resolve path:",
			err: errors.New("resolve path: lstat /shared/missing: no such file or directory")},
		{name: "receive remote path missing", op: opReceive, want: cliMsgRemotePathMissing, contains: "outside shared dirs",
			err: errors.New(`path "missing" is outside shared dirs`)},
		{name: "get destination typed not exist", op: opGet, want: cliMsgDestinationMissing, contains: "missing-parent",
			err: pathErr("stat", filepath.Join("missing-parent", "notes.md"), fs.ErrNotExist)},
		{name: "get destination not available missing tail", op: opGet, want: cliMsgDestinationMissing, contains: "destination directory",
			err: errors.New(`destination directory C:\missing is not available: stat C:\missing: The system cannot find the file specified.`)},
		{name: "get destination trailing separator", op: opGet, want: cliMsgDestinationMissing, contains: "./out/",
			err: errors.New("destination directory ./out/ does not exist")},

		// Push write denials.
		{name: "push not paired for write access", op: opPush, want: cliMsgWriteDenied, contains: "not paired for write access",
			err: apiErr(http.StatusBadGateway, "not paired for write access")},
		{name: "push remote not paired for write access", op: opPush, want: cliMsgWriteDenied, contains: "not paired for write access",
			err: errors.New("remote: not paired for write access")},
		{name: "push not paired with peer", op: opPush, want: cliMsgWriteDenied, contains: "not paired with",
			err: apiErr(http.StatusBadGateway, "not paired with 12D3kooONE...")},
		{name: "push writes not permitted", op: opPush, want: cliMsgWriteDenied, contains: "writes are not permitted",
			err: apiErr(http.StatusBadGateway, "writes are not permitted on this device; it must be started with write access enabled")},
		{name: "push read only tier", op: opPush, want: cliMsgWriteDenied, contains: "does not allow writes",
			err: apiErr(http.StatusBadGateway, `this device is paired at tier "read", which does not allow writes (it must be "read-write")`)},
		{name: "push no writable roots", op: opPush, want: cliMsgWriteDenied, contains: "no writable roots",
			err: apiErr(http.StatusBadGateway, "no writable roots are configured on this device")},
		{name: "push pairing not configured", op: opPush, want: cliMsgWriteDenied, contains: "pairing is not configured",
			err: apiErr(http.StatusBadGateway, "pairing is not configured on this device")},
		{name: "push legacy device not paired for writes", op: opPush, want: cliMsgWriteDenied, contains: "device is not paired for writes",
			err: apiErr(http.StatusBadGateway, "device is not paired for writes")},
		{name: "push legacy not paired for writes", op: opPush, want: cliMsgWriteDenied, contains: "not paired for writes",
			err: errors.New("not paired for writes")},
		{name: "push confinement path", op: opPush, want: cliMsgWriteDenied, contains: "this peer may write only in",
			err: apiErr(http.StatusBadGateway, `path "/etc" is outside shared dirs; this peer may write only in: C:\shared`)},
		{name: "push confinement resolve path", op: opPush, want: cliMsgWriteDenied, contains: "this peer may write only in",
			err: errors.New(`resolve path: lstat /x: The system cannot find the file specified.; this peer may write only in: /safe`)},
		{name: "push confinement no existing ancestor", op: opPush, want: cliMsgWriteDenied, contains: "no existing ancestor",
			err: errors.New(`no existing ancestor for "/x"; this peer may write only in: /safe`)},
		{name: "push confinement resolve writable root", op: opPush, want: cliMsgWriteDenied, contains: "resolve writable root",
			err: errors.New(`resolve writable root: lstat /x: no such file or directory; this peer may write only in: /safe`)},

		// Push peer, path, and source failures.
		{name: "push peer unreachable", op: opPush, want: cliMsgPeerUnreachable, contains: "not on this network yet",
			err: apiErr(http.StatusBadGateway, "peer 12D3kooONE is not on this network yet; pair it, or make sure it is switched on")},
		{name: "push remote path missing", op: opPush, want: cliMsgPushDestination, contains: "missing", forbidden: []string{"lantern ls"},
			err: apiErr(http.StatusBadGateway, `path "missing" is outside shared dirs`)},
		{name: "push source typed not exist", op: opPush, want: cliMsgSourceMissing, contains: "missing.txt",
			err: pathErr("stat", filepath.Join("tmp", "missing.txt"), fs.ErrNotExist)},
		{name: "push source read source missing", op: opPush, want: cliMsgSourceMissing, contains: "missing.txt",
			err: apiErr(http.StatusBadRequest, `read source: stat C:\missing.txt: The system cannot find the file specified.`)},
		{name: "push source open file missing", op: opPush, want: cliMsgSourceMissing, contains: "missing.txt",
			err: errors.New("open file: open /tmp/missing.txt: no such file or directory")},
		{name: "push source archive directory missing", op: opPush, want: cliMsgSourceMissing, contains: "archive directory",
			err: errors.New("archive directory: zip /tmp/missing: lstat /tmp/missing: no such file or directory")},

		// Send and receive.
		{name: "send stat path wrapped not exist", op: opSend, want: cliMsgSourceMissing, contains: "missing.txt",
			err: noSuchFile("stat path")},
		{name: "send open file missing", op: opSend, want: cliMsgSourceMissing, contains: "missing.txt",
			err: errors.New("open file: open /tmp/missing.txt: no such file or directory")},
		{name: "send peer unreachable", op: opSend, want: cliMsgPeerUnreachable, contains: "not on this network yet",
			err: errors.New("peer 12D3kooONE is not on this network yet; pair it, or make sure it is switched on")},
		{name: "receive no peers wrapped", op: opReceive, want: cliMsgShareMissing, contains: "no peers found for code",
			err: fmt.Errorf("discover: %w", errors.New("no peers found for code: context deadline exceeded"))},
		{name: "receive no peers direct", op: opReceive, want: cliMsgShareMissing, contains: "context deadline exceeded",
			err: errors.New("no peers found for code: context deadline exceeded")},
	})
}

func TestDiagnoseCLINegativeCases(t *testing.T) {
	cases := []struct {
		name string
		op   cliOp
		err  error
	}{
		{"unknown local error", opLocalFiles, errors.New("disk full")},
		{"generic 502", opGet, apiErr(http.StatusBadGateway, "bad gateway")},
		{"unknown device on send", opSend, apiErr(http.StatusNotFound, `no paired device named "nas"`)},
		{"arbitrary write denial substring", opPush, errors.New("failed while warning: not paired for write access")},
		{"misleading write path prefix", opRemoteFiles, errors.New(`warning: path "x" is not in any shared dir on this device`)},
		{"read denial with extra words", opRemoteFiles, apiErr(http.StatusBadGateway, "not paired for read access because older")},
		{"local open missing is not listing missing", opLocalFiles, errors.New("open notes: no such file or directory")},
		{"ungrounded not exist tail", opRemoteFiles, errors.New("disk full: no such file or directory")},
		{"network permission is not file permission", opRemoteFiles, errors.New("dial tcp 10.0.0.1:443: permission denied")},
		{"bind permission is not file permission", opPush, errors.New("listen tcp :80: bind: permission denied")},
		{"arbitrary permission tail", opRemoteFiles, apiErr(http.StatusBadGateway, "proxy request failed: permission denied")},
		{"destination not available disk io is not missing", opGet, errors.New("destination directory /tmp/out is not available: disk I/O error")},
		{"filename contains permission phrase", opPush, errors.New("open /tmp/notes: permission denied.txt")},
		{"permission phrase not at tail", opRemoteFiles, errors.New("open /tmp/a: operation not permitted to edit")},
		{"push source prefix without not-exist tail", opPush, errors.New("open file: open /tmp/a: disk full")},
		{"plain reset text is not typed", opPush, errors.New("connection reset by peer")},
		{"timeout outside push is not diagnosed", opRemoteFiles, context.DeadlineExceeded},
		{"timeout on get is not unconfirmed", opGet, &url.Error{Op: "Get", URL: "http://127.0.0.1/v1/read", Err: context.DeadlineExceeded}},
		{"push canceled request is not unconfirmed", opPush, fmt.Errorf("daemon /v1/pushes: %w", context.Canceled)},
		{"push unconfirmed text only for push", opGet, errors.New("push unconfirmed. The receiver may have saved the data.")},
		{"push digest text only for push", opGet, errors.New("digest mismatch: sent abc123, remote reported def456")},
		{"pair permission is not file operation", opPair, &os.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}},
		{"devices peer message is unrelated", opDevices, errors.New("peer x is not on this network yet; pair it")},
		{"push tier mention without denial", opPush, apiErr(http.StatusBadGateway, `this device is paired at tier "read"`)},
		{"pair different device is unknown", opPair, errors.New("discovery returned a different device than the expected inviter")},
		{"remote path different wording", opGet, errors.New(`path "x" is not in shared folder`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if d, ok := diagnoseCLIError(tc.op, tc.err); ok {
				t.Fatalf("unexpected diagnosis %+v for %v", d, tc.err)
			}
		})
	}
}

func wantDiagnosis(t *testing.T, op cliOp, err error, want string, wantDetail bool) {
	t.Helper()
	d, ok := diagnoseCLIError(op, err)
	if !ok || d.message != want {
		t.Fatalf("diagnosis = %+v, %v; want %q", d, ok, want)
	}
	if wantDetail != (d.detail != "") {
		t.Fatalf("detail = %q, want present=%v", d.detail, wantDetail)
	}
}

func TestCLIDiagnosisPriorities(t *testing.T) {
	refusedPeer := fmt.Errorf("connect: %w", &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)})
	wantDiagnosis(t, opSend, refusedPeer, cliMsgPeerUnreachable, true)
	wantDiagnosis(t, opPair, fmt.Errorf("reach the other device: %w", refusedPeer), cliMsgPairUnreachable, true)

	wantDiagnosis(t, opPush, fmt.Errorf("daemon /v1/pushes: %w: not paired for write access",
		&url.Error{Op: "Post", URL: "http://127.0.0.1/v1/pushes", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}),
		cliMsgDaemonRefused, false)
	wantDiagnosis(t, opPush, fmt.Errorf("daemon /v1/pushes: %w", &url.Error{Op: "Post", URL: "http://127.0.0.1/v1/pushes",
		Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}), cliMsgDaemonRefused, false)
	wantDiagnosis(t, opRemoteFiles, apiErr(http.StatusNotFound, `no paired device named "path \"x\" is outside shared dirs"`),
		cliMsgNoPairedDevice, false)
	wantDiagnosis(t, opPush, errors.New("read source: stat /tmp/report.txt: permission denied"), cliMsgPermissionDenied, true)
	wantDiagnosis(t, opGet, errors.New("destination directory /tmp/out is not available: stat /tmp/out: permission denied"),
		cliMsgPermissionDenied, true)
	wantDiagnosis(t, opPush, errors.New(`path "/etc" is outside shared dirs; this peer may write only in: /srv/share`),
		cliMsgWriteDenied, true)
}

func TestSanitizeCLIDetail(t *testing.T) {
	input := "line one\nline two\tcontrol\x1b[31m\n" +
		"invite lantern-pair1.c2VjcmV0MTIz.1760000000 and lantern-pair1.OtherSecret.99\n" +
		"url http://alice:hunter2@example.test/v1/files?token=tok123&password=pw&code=0123456789abcdef0123456789abcdef\n" +
		"auth Bearer abc.def-123\n" +
		"share deadbeefdeadbeefdeadbeefdeadbeef"
	got := sanitizeCLIDetail(input)
	if strings.ContainsAny(got, "\n\r\t\x1b") {
		t.Fatalf("detail still has control characters: %q", got)
	}
	for _, leaked := range []string{
		"c2VjcmV0MTIz", "1760000000", "OtherSecret",
		"alice", "hunter2", "tok123", "pw",
		"0123456789abcdef0123456789abcdef", "deadbeefdeadbeefdeadbeefdeadbeef",
		"abc.def-123", "Bearer abc",
	} {
		if strings.Contains(got, leaked) {
			t.Fatalf("sanitized detail leaked %q: %q", leaked, got)
		}
	}
	for _, want := range []string{
		"lantern-pair1.<redacted>",
		"http://<redacted>@example.test",
		"token=<redacted>",
		"password=<redacted>",
		"Bearer <redacted>",
		"<share-code>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("sanitized detail is missing %q: %q", want, got)
		}
	}
}

func TestDiagnosisSanitizesDetails(t *testing.T) {
	cases := []struct {
		name string
		op   cliOp
		err  error
		want string
		bad  []string
	}{
		{
			name: "peer detail redacts credentials URL",
			op:   opRemoteFiles,
			err:  apiErr(http.StatusBadGateway, "peer 12D3kooONE is not on this network yet; dial http://user:pass@10.0.0.1:4001/p?token=abc failed"),
			want: cliMsgPeerUnreachable,
			bad:  []string{"user", "pass", "token=abc"},
		},
		{
			name: "receive detail redacts share code",
			op:   opReceive,
			err:  apiErr(http.StatusBadGateway, "discover: no peers found for code: context deadline exceeded; code=deadbeefdeadbeefdeadbeefdeadbeef"),
			want: cliMsgShareMissing,
			bad:  []string{"deadbeefdeadbeefdeadbeefdeadbeef"},
		},
		{
			name: "unconfirmed receipt detail redacts invitation",
			op:   opPush,
			err:  apiErr(http.StatusBadGateway, "push unconfirmed. The receiver may have saved the data. Check the destination before retrying. Could not read the full receipt: lantern-pair1.Secret123.99 Bearer topsecret"),
			want: cliMsgUploadUnconfirmed,
			bad:  []string{"Secret123", "topsecret"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, ok := diagnoseCLIError(tc.op, tc.err)
			if !ok || d.message != tc.want {
				t.Fatalf("got %+v, %v; want %q", d, ok, tc.want)
			}
			for _, bad := range tc.bad {
				if strings.Contains(d.message, bad) || strings.Contains(d.detail, bad) {
					t.Fatalf("diagnosis leaked %q: message=%q detail=%q", bad, d.message, d.detail)
				}
			}
		})
	}
}

func TestCLIHumanGuidanceEnabled(t *testing.T) {
	cases := []struct {
		name                  string
		in, out, errOut, json bool
		want                  bool
	}{
		{"interactive human", true, true, true, false, true},
		{"stderr redirected", true, true, false, false, false},
		{"stdout redirected", true, false, true, false, false},
		{"stdin redirected", false, true, true, false, false},
		{"json suppresses guidance", true, true, true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubCLITerminal(t, tc.in, tc.out, tc.errOut)
			if got := cliHumanGuidanceEnabled(tc.json); got != tc.want {
				t.Fatalf("cliHumanGuidanceEnabled = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCLITerminalWrappersFollowSetupSeams(t *testing.T) {
	oldIn, oldOut := setupStdinIsTerminal, setupStdoutIsTerminal
	oldErr := cliStderrIsTerminal
	t.Cleanup(func() {
		setupStdinIsTerminal, setupStdoutIsTerminal = oldIn, oldOut
		cliStderrIsTerminal = oldErr
	})
	setupStdinIsTerminal = func(*os.File) bool { return true }
	setupStdoutIsTerminal = func(*os.File) bool { return true }
	cliStderrIsTerminal = func(*os.File) bool { return true }
	if !cliHumanGuidanceEnabled(false) {
		t.Fatal("stubbing setup stdin/stdout and stderr did not enable guidance")
	}
}

func TestFatalCommandTerminalGatingAndFormats(t *testing.T) {
	known := apiErr(http.StatusBadGateway, "not paired for write access")

	t.Run("non-terminal keeps raw output and exit 1", func(t *testing.T) {
		stubCLITerminal(t, false, false, false)
		stdout, stderr, code := capture(t, func() {
			fatalCommand(opPush, cliOptions{}, known)
		})
		if code != 1 || stdout != "" {
			t.Fatalf("code=%d stdout=%q; want 1 and empty stdout", code, stdout)
		}
		if stderr != "error: daemon: not paired for write access (status 502)\n" {
			t.Fatalf("stderr = %q, want raw original error", stderr)
		}
	})

	t.Run("interactive terminal prints copy and details", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		stdout, stderr, code := capture(t, func() {
			fatalCommand(opPush, cliOptions{}, known)
		})
		if code != 1 || stdout != "" {
			t.Fatalf("code=%d stdout=%q; want 1 and empty stdout", code, stdout)
		}
		want := "error: " + cliMsgWriteDenied + "\nDetails: daemon: not paired for write access (status 502)\n"
		if stderr != want {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	})

	t.Run("interactive unknown error preserves original", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		_, stderr, code := capture(t, func() {
			fatalCommand(opPush, cliOptions{}, errors.New("disk full"))
		})
		if code != 1 || stderr != "error: disk full\n" {
			t.Fatalf("code=%d stderr=%q; want raw unknown error", code, stderr)
		}
	})

	t.Run("interactive unknown error redacts secrets and keeps diagnostics", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		err := errors.New("unexpected: http://alice:hunter2@example.test/x?token=tok123 lantern-pair1.secret.99 deadbeefdeadbeefdeadbeefdeadbeef")
		_, stderr, code := capture(t, func() {
			fatalCommand(opGet, cliOptions{}, err)
		})
		want := "error: unexpected: http://<redacted>@example.test/x?token=<redacted> lantern-pair1.<redacted> <share-code>\n"
		if code != 1 || stderr != want {
			t.Fatalf("code=%d stderr=%q; want %q", code, stderr, want)
		}
	})

	t.Run("interactive stderr redirect keeps raw", func(t *testing.T) {
		stubCLITerminal(t, true, true, false)
		_, stderr, code := capture(t, func() {
			fatalCommand(opPush, cliOptions{}, known)
		})
		if code != 1 || stderr != "error: daemon: not paired for write access (status 502)\n" {
			t.Fatalf("code=%d stderr=%q; want raw redirected output", code, stderr)
		}
	})

	t.Run("json suppresses guidance even on terminal", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		stdout, stderr, code := capture(t, func() {
			fatalCommand(opPush, cliOptions{jsonOut: true}, known)
		})
		if code != 1 || stderr != "" {
			t.Fatalf("code=%d stderr=%q; want 1 and empty stderr", code, stderr)
		}
		if strings.Contains(stdout, cliMsgWriteDenied) {
			t.Fatalf("json output contains human guidance: %q", stdout)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &got); err != nil {
			t.Fatalf("json output is invalid: %v: %q", err, stdout)
		}
		if got["type"] != "error" || got["error"] != "daemon: not paired for write access (status 502)" {
			t.Fatalf("unexpected json error output: %v", got)
		}
	})
}

func TestTerminalTransferFailures(t *testing.T) {
	event := func(err error) <-chan lantern.Event {
		ch := make(chan lantern.Event, 1)
		ch <- lantern.Event{Type: lantern.EventError, Err: err}
		close(ch)
		return ch
	}

	t.Run("runTransfer interactive known event", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		_, stderr, _ := capture(t, func() {
			var sink strings.Builder
			failed := runTransfer(context.Background(), event(errors.New("remote: not paired for read access")),
				json.NewEncoder(&sink), false, "received:", "")
			if !failed {
				t.Error("event failure reported success")
			}
		})
		if stderr != "\nerror: "+cliMsgReadDenied+"\n" {
			t.Fatalf("stderr = %q", stderr)
		}
	})

	t.Run("runTransfer interactive source missing has detail", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		_, stderr, _ := capture(t, func() {
			var sink strings.Builder
			runTransfer(context.Background(), event(errors.New("open file: open /tmp/missing.txt: no such file or directory")),
				json.NewEncoder(&sink), false, "sent", "")
		})
		if !strings.Contains(stderr, "error: "+cliMsgSourceMissing+"\n") ||
			!strings.Contains(stderr, "Details: open file: open /tmp/missing.txt: no such file or directory\n") {
			t.Fatalf("stderr = %q", stderr)
		}
	})

	t.Run("runTransfer non-terminal raw", func(t *testing.T) {
		stubCLITerminal(t, false, false, false)
		_, stderr, _ := capture(t, func() {
			var sink strings.Builder
			runTransfer(context.Background(), event(errors.New("remote: not paired for read access")),
				json.NewEncoder(&sink), false, "received:", "")
		})
		if stderr != "\nerror: remote: not paired for read access\n" {
			t.Fatalf("stderr = %q, want raw original", stderr)
		}
	})

	t.Run("runTransfer json ignores terminal guidance", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		var sink strings.Builder
		_, stderr, _ := capture(t, func() {
			runTransfer(context.Background(), event(errors.New("remote: not paired for read access")),
				json.NewEncoder(&sink), true, "received:", "")
		})
		if stderr != "" {
			t.Fatalf("stderr = %q, want empty in json mode", stderr)
		}
		if !strings.Contains(sink.String(), `"error":"remote: not paired for read access"`) ||
			strings.Contains(sink.String(), cliMsgReadDenied) {
			t.Fatalf("json event changed: %q", sink.String())
		}
	})

	t.Run("daemon failure interactive known record", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		_, stderr, _ := capture(t, func() {
			var sink strings.Builder
			rec := lanternclient.Record{ID: "t1", State: "failed", Error: `remote: path "notes.md" is not in any shared dir on this device`}
			emitDaemonRecord(json.NewEncoder(&sink), false, rec, "received:", "", opReceive, nil)
		})
		if !strings.HasPrefix(stderr, "\nerror: "+cliMsgRemotePathMissing+"\nDetails: ") {
			t.Fatalf("unexpected stderr: %q", stderr)
		}
	})

	t.Run("daemon failure json stays raw", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		var sink strings.Builder
		_, stderr, _ := capture(t, func() {
			rec := lanternclient.Record{ID: "t1", State: "failed", Error: "remote: not paired for read access"}
			emitDaemonRecord(json.NewEncoder(&sink), true, rec, "received:", "", opReceive, nil)
		})
		if stderr != "" || !strings.Contains(sink.String(), `"error":"remote: not paired for read access"`) {
			t.Fatalf("json failure changed: stderr=%q sink=%q", stderr, sink.String())
		}
	})

	t.Run("polling lost contact preserves typed connection refused", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		display := "lost contact with the daemon: daemon /v1/transfers/t1: Get \"http://127.0.0.1:43782/v1/transfers/t1\": connectex: refused (is lanternd running at http://127.0.0.1:43782?)"
		cause := fmt.Errorf("daemon /v1/transfers/t1: %w (is lanternd running at http://127.0.0.1:43782?)",
			&url.Error{Op: "Get", URL: "http://127.0.0.1:43782/v1/transfers/t1",
				Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}})
		_, stderr, _ := capture(t, func() {
			var sink strings.Builder
			emitDaemonFailure(json.NewEncoder(&sink), false, "t1", display, opSend, cause)
		})
		if stderr != "\nerror: "+cliMsgDaemonRefused+"\n" {
			t.Fatalf("stderr = %q, want daemon refused copy without detail", stderr)
		}
	})

	t.Run("polling lost contact unknown preserves display string", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		display := "lost contact with the daemon: EOF"
		_, stderr, _ := capture(t, func() {
			var sink strings.Builder
			emitDaemonFailure(json.NewEncoder(&sink), false, "t1", display, opSend, errors.New("EOF"))
		})
		if stderr != "\nerror: "+display+"\n" {
			t.Fatalf("stderr = %q, want original display text", stderr)
		}
	})
}

func newCLIResponseDaemon(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runDaemonArgs(t *testing.T, daemonURL string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	opts, err := parseArgs(append([]string{"--daemon-url", daemonURL}, args...))
	if err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	return capture(t, func() { runDaemonCommand(t.Context(), opts) })
}

func TestDaemonSmokeInteractiveGuidance(t *testing.T) {
	t.Run("remote files missing remote path", func(t *testing.T) {
		srv := newCLIResponseDaemon(t, http.StatusBadGateway, `{"error":"remote: path \"missing\" is not in any shared dir on this device"}`)
		stubCLITerminal(t, true, true, true)
		stdout, stderr, code := runDaemonArgs(t, srv.URL, "ls", "nas:missing")
		if code != 1 || stdout != "" {
			t.Fatalf("code=%d stdout=%q; want exit 1 and empty stdout", code, stdout)
		}
		if !strings.HasPrefix(stderr, "error: "+cliMsgRemotePathMissing+"\nDetails: ") {
			t.Fatalf("stderr = %q, want remote path guidance and details", stderr)
		}
		if !strings.Contains(stderr, `path \"missing\"`) && !strings.Contains(stderr, `path "missing"`) {
			t.Fatalf("detail lost the daemon diagnostic: %q", stderr)
		}
	})

	t.Run("local files missing shared folder", func(t *testing.T) {
		srv := newCLIResponseDaemon(t, http.StatusBadRequest, `{"error":"dir \"missing\" is outside shared dirs"}`)
		stubCLITerminal(t, true, true, true)
		_, stderr, code := runDaemonArgs(t, srv.URL, "files", "missing")
		if code != 1 || !strings.HasPrefix(stderr, "error: "+cliMsgLocalSharedMissing+"\nDetails: ") {
			t.Fatalf("code=%d stderr=%q; want local shared folder guidance", code, stderr)
		}
	})

	t.Run("get missing destination folder", func(t *testing.T) {
		srv := newCLIResponseDaemon(t, http.StatusBadGateway, `{"error":"should not be reached"}`)
		stubCLITerminal(t, true, true, true)
		dest := filepath.Join(t.TempDir(), "missing-parent", "notes.md")
		_, stderr, code := runDaemonArgs(t, srv.URL, "get", "nas:notes.md", dest)
		if code != 1 || !strings.HasPrefix(stderr, "error: "+cliMsgDestinationMissing+"\nDetails: ") {
			t.Fatalf("code=%d stderr=%q; want destination guidance", code, stderr)
		}
	})

	t.Run("get unknown paired device", func(t *testing.T) {
		srv := newCLIResponseDaemon(t, http.StatusNotFound, `{"error":"no paired device named \"nas\" (see lantern trust list)"}`)
		stubCLITerminal(t, true, true, true)
		dest := filepath.Join(t.TempDir(), "notes.md")
		_, stderr, code := runDaemonArgs(t, srv.URL, "get", "nas:notes.md", dest)
		if code != 1 || stderr != "error: "+cliMsgNoPairedDevice+"\n" {
			t.Fatalf("code=%d stderr=%q; want device guidance without detail", code, stderr)
		}
	})

	t.Run("push write denial", func(t *testing.T) {
		srv := newCLIResponseDaemon(t, http.StatusBadGateway, `{"error":"not paired for write access"}`)
		stubCLITerminal(t, true, true, true)
		local := writeCLIFile(t)
		_, stderr, code := runDaemonArgs(t, srv.URL, "put", local, "nas:report.txt")
		if code != 1 || !strings.HasPrefix(stderr, "error: "+cliMsgWriteDenied+"\nDetails: ") {
			t.Fatalf("code=%d stderr=%q; want write denial guidance", code, stderr)
		}
		if !strings.Contains(stderr, "not paired for write access") {
			t.Fatalf("detail lost original reason: %q", stderr)
		}
	})

	t.Run("send missing source", func(t *testing.T) {
		srv := newCLIResponseDaemon(t, http.StatusBadRequest, `{"error":"read source: stat C:\\missing.txt: The system cannot find the file specified."}`)
		stubCLITerminal(t, true, true, true)
		_, stderr, code := runDaemonArgs(t, srv.URL, "send", "missing.txt")
		if code != 1 || !strings.HasPrefix(stderr, "error: "+cliMsgSourceMissing+"\nDetails: ") {
			t.Fatalf("code=%d stderr=%q; want source guidance", code, stderr)
		}
	})

	t.Run("receive share missing", func(t *testing.T) {
		srv := newCLIResponseDaemon(t, http.StatusBadGateway, `{"error":"discover: no peers found for code: context deadline exceeded"}`)
		stubCLITerminal(t, true, true, true)
		_, stderr, code := runDaemonArgs(t, srv.URL, "receive", strings.Repeat("a", 32))
		if code != 1 || !strings.HasPrefix(stderr, "error: "+cliMsgShareMissing+"\nDetails: ") {
			t.Fatalf("code=%d stderr=%q; want share guidance", code, stderr)
		}
	})

	t.Run("pair expired invitation", func(t *testing.T) {
		srv := newCLIResponseDaemon(t, http.StatusBadRequest, `{"error":"invitation expired; lantern-pair1.super-secret.1760000000"}`)
		stubCLITerminal(t, true, true, true)
		invitation := "lantern-pair1.super-secret.1760000000"
		_, stderr, code := runDaemonArgs(t, srv.URL, "pair", invitation)
		if code != 1 || stderr != "error: "+cliMsgInvitationExpired+"\n" {
			t.Fatalf("code=%d stderr=%q; want expired invitation guidance", code, stderr)
		}
		if strings.Contains(stderr, "super-secret") || strings.Contains(stderr, invitation) {
			t.Fatalf("stderr leaked invitation: %q", stderr)
		}
	})

	t.Run("pair peer unreachable multiline", func(t *testing.T) {
		body := `{"error":"dial supplied pairing addresses: dial backoff\nfind the device that minted this invitation (are both devices online?): no peers found for code: context deadline exceeded"}`
		srv := newCLIResponseDaemon(t, http.StatusBadGateway, body)
		stubCLITerminal(t, true, true, true)
		_, stderr, code := runDaemonArgs(t, srv.URL, "pair", "lantern-pair1.secret.1760000000")
		if code != 1 || !strings.HasPrefix(stderr, "error: "+cliMsgPairUnreachable+"\nDetails: ") {
			t.Fatalf("code=%d stderr=%q; want pair guidance", code, stderr)
		}
		if strings.Count(stderr, "Details: ") != 1 {
			t.Fatalf("multiline detail was not flattened to one line: %q", stderr)
		}
	})

	t.Run("devices daemon connection refused", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		_, stderr, code := runDaemonArgs(t, closedCLIURL(t), "devices")
		if code != 1 || stderr != "error: "+cliMsgDaemonRefused+"\n" {
			t.Fatalf("code=%d stderr=%q; want daemon refused guidance without detail", code, stderr)
		}
	})
}

func TestGuidancePreservesJSONAndRedirectedOutput(t *testing.T) {
	const serverError = "not paired for write access"
	srv := newCLIResponseDaemon(t, http.StatusBadGateway, `{"error":"`+serverError+`"}`)
	local := writeCLIFile(t)

	t.Run("redirected human output stays raw", func(t *testing.T) {
		stubCLITerminal(t, true, true, false)
		stdout, stderr, code := runDaemonArgs(t, srv.URL, "push", "nas:report.txt", local)
		if code != 1 || stdout != "" {
			t.Fatalf("code=%d stdout=%q; want exit 1 and empty stdout", code, stdout)
		}
		want := "error: daemon: not paired for write access (status 502)\n"
		if stderr != want {
			t.Fatalf("stderr = %q, want raw %q", stderr, want)
		}
		if strings.Contains(stderr, cliMsgWriteDenied) {
			t.Fatalf("redirected output got human guidance: %q", stderr)
		}
	})

	t.Run("non-terminal human output stays raw", func(t *testing.T) {
		stubCLITerminal(t, false, false, false)
		stdout, stderr, code := runDaemonArgs(t, srv.URL, "push", "nas:report.txt", local)
		if code != 1 || stdout != "" {
			t.Fatalf("code=%d stdout=%q; want exit 1 and empty stdout", code, stdout)
		}
		if stderr != "error: daemon: not paired for write access (status 502)\n" {
			t.Fatalf("stderr = %q, want raw original", stderr)
		}
	})

	t.Run("json mode stays machine-readable with terminal stubs", func(t *testing.T) {
		stubCLITerminal(t, true, true, true)
		stdout, stderr, code := runDaemonArgs(t, srv.URL, "--json", "push", "nas:report.txt", local)
		if code != 1 || stderr != "" {
			t.Fatalf("code=%d stderr=%q; want exit 1 and empty stderr", code, stderr)
		}
		if strings.Contains(stdout, cliMsgWriteDenied) {
			t.Fatalf("json output contains human guidance: %q", stdout)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &got); err != nil {
			t.Fatalf("json output invalid: %v: %q", err, stdout)
		}
		if got["type"] != "error" || got["error"] != "daemon: not paired for write access (status 502)" {
			t.Fatalf("unexpected json output: %v", got)
		}
	})
}

func writeCLIFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func closedCLIURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return "http://" + addr
}

func TestPushUnconfirmedSmoke(t *testing.T) {
	t.Run("explicit unconfirmed receipt", func(t *testing.T) {
		srv := newCLIResponseDaemon(t, http.StatusBadGateway,
			`{"error":"push unconfirmed. The receiver may have saved the data. Check the destination before retrying. Could not read the full receipt: unexpected EOF"}`)
		stubCLITerminal(t, true, true, true)
		local := writeCLIFile(t)
		_, stderr, code := runDaemonArgs(t, srv.URL, "push", "nas:report.txt", local)
		want := "error: " + cliMsgUploadUnconfirmed + "\nDetails: unexpected EOF\n"
		if code != 1 || stderr != want {
			t.Fatalf("code=%d stderr=%q; want %q", code, stderr, want)
		}
	})

	t.Run("explicit unconfirmed keeps json raw", func(t *testing.T) {
		const body = `{"error":"push unconfirmed. The receiver may have saved the data. Check the destination before retrying. Could not read the full receipt: unexpected EOF"}`
		srv := newCLIResponseDaemon(t, http.StatusBadGateway, body)
		stubCLITerminal(t, true, true, true)
		local := writeCLIFile(t)
		stdout, stderr, code := runDaemonArgs(t, srv.URL, "--json", "push", "nas:report.txt", local)
		if code != 1 || stderr != "" {
			t.Fatalf("code=%d stderr=%q; want exit 1 and empty stderr", code, stderr)
		}
		if strings.Contains(stdout, cliMsgUploadUnconfirmed) {
			t.Fatalf("json output contains guidance: %q", stdout)
		}
		if !strings.Contains(stdout, "push unconfirmed.") || !strings.Contains(stdout, "unexpected EOF") {
			t.Fatalf("json error lost daemon detail: %q", stdout)
		}
	})

	t.Run("lost daemon response EOF redacts credentials", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				return
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}))
		t.Cleanup(srv.Close)
		u, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		u.User = url.UserPassword("alice", "hunter2")
		credURL := u.String()
		local := writeCLIFile(t)
		stubCLITerminal(t, true, true, true)
		c := lanternclient.New(credURL, "")
		_, stderr, code := capture(t, func() {
			pushLocal(t.Context(), c, cliOptions{daemonURL: credURL}, "nas", "report.txt", local)
		})
		if code != 1 || !strings.HasPrefix(stderr, "error: "+cliMsgUploadUnconfirmed+"\nDetails: ") {
			t.Fatalf("code=%d stderr=%q; want unconfirmed guidance and details", code, stderr)
		}
		for _, leaked := range []string{"alice", "hunter2", credURL, "is lanternd running"} {
			if strings.Contains(stderr, leaked) {
				t.Fatalf("stderr leaked %q: %q", leaked, stderr)
			}
		}
	})

	t.Run("lost daemon response timeout", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		t.Cleanup(func() {
			close(release)
			srv.Close()
		})
		local := writeCLIFile(t)
		stubCLITerminal(t, true, true, true)
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		c := lanternclient.New(srv.URL, "")
		_, stderr, code := capture(t, func() {
			pushLocal(ctx, c, cliOptions{daemonURL: srv.URL}, "nas", "report.txt", local)
		})
		if code != 1 || !strings.HasPrefix(stderr, "error: "+cliMsgUploadUnconfirmed+"\nDetails: ") {
			t.Fatalf("code=%d stderr=%q; want unconfirmed guidance for timeout", code, stderr)
		}
		if !strings.Contains(stderr, "context deadline exceeded") {
			t.Fatalf("timeout detail missing: %q", stderr)
		}
	})

	t.Run("connection refused stays daemon refused", func(t *testing.T) {
		local := writeCLIFile(t)
		stubCLITerminal(t, true, true, true)
		url := closedCLIURL(t)
		c := lanternclient.New(url, "")
		_, stderr, code := capture(t, func() {
			pushLocal(t.Context(), c, cliOptions{daemonURL: url}, "nas", "report.txt", local)
		})
		if code != 1 || stderr != "error: "+cliMsgDaemonRefused+"\n" {
			t.Fatalf("code=%d stderr=%q; want daemon refused guidance without detail", code, stderr)
		}
	})
}
