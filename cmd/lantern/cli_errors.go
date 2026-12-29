package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"syscall"
	"unicode"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// Exact human-facing guidance for failures a person can act on. These are
// deliberately fixed sentences: diagnostics stay on a separate Details line so
// the next step is always unambiguous.
const (
	cliMsgNoPairedDevice      = "Lantern could not find a paired device by that name. Run lantern devices to check the name."
	cliMsgDaemonRefused       = "Lantern could not connect to the daemon. Run lantern doctor to check the setup."
	cliMsgPeerUnreachable     = "Lantern could not reach the other device. Check that both devices are connected to the network."
	cliMsgPairUnreachable     = "Lantern could not reach the inviting device. Check that Lantern is running on both devices."
	cliMsgRemotePathMissing   = "Lantern could not find that path in the shared folders. Run lantern ls <device>: to check the available folders."
	cliMsgPushDestination     = "Lantern could not use that destination. Check the writable folders on the receiving device."
	cliMsgLocalSharedMissing  = "Lantern could not find that shared folder. Run lantern ls to check the local folders."
	cliMsgSourceMissing       = "Lantern could not find the source. Check the file or folder path."
	cliMsgDestinationMissing  = "The destination folder is missing. Choose an existing folder."
	cliMsgShareMissing        = "Lantern could not find the share. Ask the sender to check that the share is active."
	cliMsgReadDenied          = "The other device denied read access. Run lantern devices on that device to check this pairing."
	cliMsgWriteDenied         = "The other device did not allow this write. Check the pairing and writable folders on that device."
	cliMsgPermissionDenied    = "Access was denied. Check the file or folder permissions."
	cliMsgInvitationExpired   = "This invitation has expired. Run lantern pair on the inviting device to create a new one."
	cliMsgInvitationUsed      = "This invitation has already been used. Run lantern pair on the inviting device to create a new one."
	cliMsgInvitationUnknown   = "The other device does not recognize this invitation. Run lantern pair on the inviting device to create a new one."
	cliMsgInvitationMalformed = "Lantern could not read this invitation. Run lantern pair on the inviting device to create a new one."
	cliMsgUploadUnconfirmed   = "Lantern could not confirm the upload. The other device may have saved the data. Check the destination before retrying."
)

type cliOp int

const (
	opOther cliOp = iota
	opLocalFiles
	opRemoteFiles
	opGet
	opPush
	opDevices
	opPair
	opSend
	opReceive
)

type cliDiagnosis struct {
	message string
	detail  string
}

// These wrappers read the terminal state at call time, so tests can stub
// either these seams or the setup_guided.go ones.
var (
	cliStdinIsTerminal  = func(f *os.File) bool { return setupStdinIsTerminal(f) }
	cliStdoutIsTerminal = func(f *os.File) bool { return setupStdoutIsTerminal(f) }
	cliStderrIsTerminal = func(f *os.File) bool { return setupTerminalFile(f) }
)

// cliHumanGuidanceEnabled gates the new human-only guidance on a real
// interactive terminal on all three streams and off JSON mode. Redirected and
// scripted output keeps its existing exact format.
func cliHumanGuidanceEnabled(jsonOut bool) bool {
	if jsonOut {
		return false
	}
	return cliStdinIsTerminal(os.Stdin) &&
		cliStdoutIsTerminal(os.Stdout) &&
		cliStderrIsTerminal(os.Stderr)
}

// fatalCommand reports a command failure, adding actionable guidance only for
// known failures in an interactive human terminal. Unknown failures and all
// machine/redirected paths defer to fatal unchanged.
func fatalCommand(op cliOp, opts cliOptions, err error) {
	if !opts.jsonOut && cliHumanGuidanceEnabled(opts.jsonOut) {
		message, detail := cliHumanError(op, err)
		writeCLIError(os.Stderr, message, detail)
		exit(1)
		return
	}
	fatal(opts.jsonOut, err)
}

// cliHumanError turns a failure into the message and optional Details text
// shown in an interactive terminal. Known failures get fixed, actionable
// guidance; unknown ones keep their original text with known secrets redacted,
// so an unexpected message never echoes an invitation or a credential.
func cliHumanError(op cliOp, err error) (message, detail string) {
	if d, ok := diagnoseCLIError(op, err); ok {
		return d.message, d.detail
	}
	return sanitizeCLIDetail(err.Error()), ""
}

// writeCLIError is the one rendering used for fatal command errors and transfer
// events, so both keep the same shape.
func writeCLIError(w io.Writer, message, detail string) {
	fmt.Fprintf(w, "error: %s\n", message)
	if detail != "" {
		fmt.Fprintf(w, "Details: %s\n", detail)
	}
}

// cliDisplayError preserves the daemon's rendered failure text while keeping
// the underlying typed error available for classification (for example, a
// polling fallback that wraps a connection-refused cause).
type cliDisplayError struct {
	display string
	cause   error
}

func (e cliDisplayError) Error() string { return e.display }
func (e cliDisplayError) Unwrap() error { return e.cause }

func terminalCLIError(display string, cause error) error {
	if cause == nil {
		return errors.New(display)
	}
	if cause.Error() == display {
		return cause
	}
	return cliDisplayError{display: display, cause: cause}
}

func cliErrorText(err error) string {
	var apiErr *lanternclient.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Message
	}
	return err.Error()
}

func cliErrorAPI(err error) *lanternclient.APIError {
	var apiErr *lanternclient.APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return nil
}

// diagnoseCLIError is pure: it classifies an error by operation using typed
// signals where the error still carries them and narrowly anchored source
// messages where the daemon's HTTP API has flattened the cause. Unknown
// signals return false so the caller preserves the original error.
func diagnoseCLIError(op cliOp, err error) (cliDiagnosis, bool) {
	if err == nil {
		return cliDiagnosis{}, false
	}
	text := cliErrorText(err)
	apiErr := cliErrorAPI(err)

	// A refused daemon connection is the most specific transport diagnosis.
	// For send/receive, p2p errors can also mention a refused connection to a
	// peer, so only the daemon client's own request shape counts there.
	if connectionRefused(err) && cliDaemonRefusalApplies(op, err, text) {
		return cliDiagnosis{message: cliMsgDaemonRefused}, true
	}

	switch op {
	case opRemoteFiles, opGet, opPush, opDevices:
		if apiErr != nil && apiErr.Code == 404 && strings.HasPrefix(apiErr.Message, "no paired device named ") {
			return cliDiagnosis{message: cliMsgNoPairedDevice}, true
		}
	}

	if op == opPair {
		if d, ok := pairInvitationDiagnosis(text); ok {
			return d, true
		}
	}

	// An upload that may already have landed is the most consequential push
	// outcome, so it is decided before permission and path tests: a receipt
	// lost mid-read often ends in text like "permission denied" that describes
	// the missing receipt, not a local file.
	if op == opPush {
		if d, ok := pushUnconfirmedDiagnosis(err, text); ok {
			return d, true
		}
	}

	// Permission is checked before operation-specific "not found" messages so
	// an OS permission refusal is never misreported as a missing path.
	if cliFileOperation(op) && isFilesystemPermission(err, text) {
		return cliDiagnosisDetailed(cliMsgPermissionDenied, err)
	}

	switch op {
	case opLocalFiles:
		if isLocalSharedFolderMissing(text) {
			return cliDiagnosisDetailed(cliMsgLocalSharedMissing, err)
		}
	case opRemoteFiles, opGet:
		if isReadDenied(text) {
			return cliDiagnosis{message: cliMsgReadDenied}, true
		}
		if hasPeerReachabilitySignal(text) {
			return cliDiagnosisDetailed(cliMsgPeerUnreachable, err)
		}
		if isRemotePathMissing(text, true) {
			return cliDiagnosisDetailed(cliMsgRemotePathMissing, err)
		}
		if op == opGet && isDestinationMissing(err, text) {
			return cliDiagnosisDetailed(cliMsgDestinationMissing, err)
		}
	case opPush:
		if isWriteDenied(text) {
			return cliDiagnosisDetailed(cliMsgWriteDenied, err)
		}
		if hasPeerReachabilitySignal(text) {
			return cliDiagnosisDetailed(cliMsgPeerUnreachable, err)
		}
		if isRemotePathMissing(text, false) {
			return cliDiagnosisDetailed(cliMsgPushDestination, err)
		}
		if isSourceMissing(opPush, err, text) {
			return cliDiagnosisDetailed(cliMsgSourceMissing, err)
		}
	case opPair:
		if hasPairReachabilitySignal(text) {
			return cliDiagnosisDetailed(cliMsgPairUnreachable, err)
		}
	case opSend:
		if isSourceMissing(opSend, err, text) {
			return cliDiagnosisDetailed(cliMsgSourceMissing, err)
		}
		if hasPeerReachabilitySignal(text) {
			return cliDiagnosisDetailed(cliMsgPeerUnreachable, err)
		}
	case opReceive:
		if isNoPeersForCode(text) {
			return cliDiagnosisDetailed(cliMsgShareMissing, err)
		}
		if isReadDenied(text) {
			return cliDiagnosis{message: cliMsgReadDenied}, true
		}
		if hasPeerReachabilitySignal(text) {
			return cliDiagnosisDetailed(cliMsgPeerUnreachable, err)
		}
		if isRemotePathMissing(text, false) {
			return cliDiagnosisDetailed(cliMsgRemotePathMissing, err)
		}
	}
	return cliDiagnosis{}, false
}

func cliDiagnosisDetailed(message string, err error) (cliDiagnosis, bool) {
	return cliDiagnosis{message: message, detail: sanitizeCLIDetail(err.Error())}, true
}

func cliFileOperation(op cliOp) bool {
	switch op {
	case opLocalFiles, opRemoteFiles, opGet, opPush, opSend, opReceive:
		return true
	}
	return false
}

func cliDaemonRefusalApplies(op cliOp, err error, text string) bool {
	if op != opSend && op != opReceive && op != opPair {
		return true
	}
	if strings.HasPrefix(text, "daemon /v1/") {
		return true
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if strings.HasPrefix(e.Error(), "daemon /v1/") {
			return true
		}
	}
	return false
}

func pairInvitationDiagnosis(text string) (cliDiagnosis, bool) {
	t := strings.TrimSpace(text)
	switch {
	case strings.HasPrefix(t, "invitation expired"):
		return cliDiagnosis{message: cliMsgInvitationExpired}, true
	case strings.HasPrefix(t, "invitation already used"):
		return cliDiagnosis{message: cliMsgInvitationUsed}, true
	case strings.HasPrefix(t, "invitation is not known to that device"):
		return cliDiagnosis{message: cliMsgInvitationUnknown}, true
	case strings.HasPrefix(t, "malformed invitation:"),
		strings.HasPrefix(t, "that is not a pairing invitation"),
		t == "pairing invitation is empty",
		t == "invitation must not be empty":
		return cliDiagnosis{message: cliMsgInvitationMalformed}, true
	}
	return cliDiagnosis{}, false
}

func trimRemotePrefix(s string) string {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "remote: "); ok {
		return strings.TrimSpace(rest)
	}
	return s
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func lastColonSegment(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, ": "); i >= 0 {
		return strings.TrimSpace(s[i+2:])
	}
	return s
}

func hasNotExistTail(text string) bool {
	tail := strings.ToLower(lastColonSegment(text))
	switch tail {
	case "no such file or directory", "no such file", "file does not exist",
		"the system cannot find the file specified.", "the system cannot find the path specified.":
		return true
	}
	switch strings.TrimSuffix(tail, ".") {
	case "the system cannot find the file specified", "the system cannot find the path specified":
		return true
	}
	return false
}

func hasPermissionTail(text string) bool {
	tail := strings.ToLower(lastColonSegment(text))
	switch tail {
	case "permission denied", "operation not permitted":
		return true
	}
	return strings.TrimSuffix(tail, ".") == "access is denied"
}

// cliFilesystemPrefixes are the leading message shapes produced by local
// filesystem operations in the daemon and download packages. A permission
// phrase only proves a file refusal inside one of these contexts, or on a
// typed PathError: a socket, bind or proxy refusal can end in the same words.
var cliFilesystemPrefixes = []string{
	"open ", "read ", "write ", "stat ", "lstat ", "readdir ", "mkdir ",
	"remove ", "rename ", "chmod ",
	"create a staging file in ", "create staging file",
	"set permissions on the staging file", "finish the staging file",
	"resolve dir: ", "read dir: ", "resolve path: ", "stat path: ",
	"open file: ", "stat file: ", "read source: ", "archive directory: ",
	"zip ", "destination directory ", "check destination ",
}

func isFilesystemPermission(err error, text string) bool {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && errors.Is(pathErr.Err, fs.ErrPermission) {
		return true
	}
	t := trimRemotePrefix(text)
	return hasPermissionTail(t) && hasAnyPrefix(t, cliFilesystemPrefixes...)
}

func isLocalSharedFolderMissing(text string) bool {
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, `dir "`) && strings.Contains(t, `" is outside shared dirs`) {
		return true
	}
	if hasAnyPrefix(t, "resolve dir: ", "read dir: ") && hasNotExistTail(t) {
		return true
	}
	return false
}

func isReadDenied(text string) bool {
	return trimRemotePrefix(text) == "not paired for read access"
}

func hasPeerReachabilitySignal(text string) bool {
	t := trimRemotePrefix(text)
	if strings.HasPrefix(t, "peer ") && strings.Contains(t, " is not on this network yet;") {
		return true
	}
	if strings.HasPrefix(t, "could not dial known addresses or refresh them for ") {
		return true
	}
	if strings.HasPrefix(t, "could not connect to ") && strings.Contains(t, " after address lookup:") {
		return true
	}
	if strings.HasPrefix(t, "connect: ") {
		return true
	}
	return false
}

func hasPairReachabilitySignal(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if hasAnyPrefix(line,
			"find the device that minted this invitation",
			"reach the other device:",
			"dial supplied pairing addresses:") {
			return true
		}
	}
	return false
}

func isRemotePathMissing(text string, includeOpen bool) bool {
	t := trimRemotePrefix(text)
	if strings.HasPrefix(t, `path "`) {
		if strings.Contains(t, `" is not in any shared dir on this device`) ||
			strings.Contains(t, `" is outside shared dirs`) ||
			strings.Contains(t, `" must name a file or directory inside a shared dir`) {
			return true
		}
	}
	if strings.HasPrefix(t, `no entry for "`) {
		return true
	}
	if hasAnyPrefix(t, "resolve path: ", "read dir: ") && hasNotExistTail(t) {
		return true
	}
	return includeOpen && strings.HasPrefix(t, "open ") && hasNotExistTail(t)
}

func isDestinationMissing(err error, text string) bool {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
		return true
	}
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "destination directory ") {
		return false
	}
	// "is not available" alone is not proof: a disk or network I/O failure
	// there is not a missing folder. Require a real not-exist signal.
	return strings.HasSuffix(t, " does not exist") || hasNotExistTail(t)
}

func isWriteDenied(text string) bool {
	t := trimRemotePrefix(text)
	switch {
	case t == "not paired for write access",
		t == "no writable roots are configured on this device",
		t == "pairing is not configured on this device",
		t == "device is not paired for writes",
		t == "not paired for writes":
		return true
	case strings.HasPrefix(t, "not paired with "):
		return true
	case strings.HasPrefix(t, "writes are not permitted on this device"):
		return true
	case strings.HasPrefix(t, "this device is paired at tier "):
		return strings.Contains(t, "which does not allow writes")
	}
	return strings.Contains(t, "; this peer may write only in:") &&
		hasAnyPrefix(t, `path "`, "resolve path: ", "no existing ancestor for ", "resolve writable root: ")
}

func isSourceMissing(op cliOp, err error, text string) bool {
	if op != opSend && op != opPush {
		return false
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
		return true
	}
	t := trimRemotePrefix(text)
	if hasAnyPrefix(t,
		"stat path: ", "open file: ", "stat file: ", "read source: ", "archive directory: ", "zip ") {
		return hasNotExistTail(t)
	}
	return false
}

func isNoPeersForCode(text string) bool {
	t := trimRemotePrefix(text)
	return strings.HasPrefix(t, "discover: no peers found for code:") ||
		strings.HasPrefix(t, "no peers found for code:")
}

// pushUnconfirmedDiagnosis reports a push whose bytes may already have landed.
// The daemon flattens several such failures into HTTP errors, so the receipt
// text, the digest check it performs, and a lost response are all recognized.
func pushUnconfirmedDiagnosis(err error, text string) (cliDiagnosis, bool) {
	if isExplicitPushUnconfirmed(text) {
		return cliDiagnosis{message: cliMsgUploadUnconfirmed, detail: pushReceiptDetail(err, text)}, true
	}
	if isPushDigestUnconfirmed(text) {
		return cliDiagnosisDetailed(cliMsgUploadUnconfirmed, err)
	}
	if isPushTransportLoss(err, cliErrorAPI(err)) {
		return cliDiagnosis{message: cliMsgUploadUnconfirmed, detail: pushTransportDetail(err)}, true
	}
	return cliDiagnosis{}, false
}

func isExplicitPushUnconfirmed(text string) bool {
	return strings.HasPrefix(trimRemotePrefix(text), "push unconfirmed.")
}

// isPushDigestUnconfirmed matches verifyRemoteDigest's failures in the daemon:
// the receiver either reported no digest at all or a different one, so the
// copy cannot be confirmed even though the bytes may have been stored.
func isPushDigestUnconfirmed(text string) bool {
	t := trimRemotePrefix(text)
	return strings.HasPrefix(t, "the receiving device reported no digest, so the copy cannot be verified") ||
		strings.HasPrefix(t, "digest mismatch: sent ")
}

func isPushTransportLoss(err error, apiErr *lanternclient.APIError) bool {
	if apiErr != nil || err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || connectionRefused(err) {
		return false
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.Errno(10054)) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

const cliReceiptMarker = "Could not read the full receipt: "

func pushReceiptDetail(err error, text string) string {
	if i := strings.Index(text, cliReceiptMarker); i >= 0 {
		if detail := sanitizeCLIDetail(text[i+len(cliReceiptMarker):]); detail != "" {
			return detail
		}
	}
	return sanitizeCLIDetail(err.Error())
}

func pushTransportDetail(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	return sanitizeCLIDetail(err.Error())
}

var (
	cliURLUserinfoRE     = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^/\s@]+)@`)
	cliBearerRE          = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	cliCredentialQueryRE = regexp.MustCompile(`(?i)\b(token|secret|password|passwd|authorization|api[_-]?key|access[_-]?token|code)=([^\s&]+)`)
	cliShareCodeRE       = regexp.MustCompile(`\b[0-9a-fA-F]{32}\b`)
)

// sanitizeCLIDetail makes a diagnostic safe for a single Details line: no
// invitation secrets, credential-bearing URLs, bearer tokens, credential query
// values, or standalone share codes, and no control characters or newlines.
func sanitizeCLIDetail(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = redactInvitationTokens(s)
	s = cliURLUserinfoRE.ReplaceAllString(s, `${1}<redacted>@`)
	s = cliBearerRE.ReplaceAllString(s, "Bearer <redacted>")
	s = cliCredentialQueryRE.ReplaceAllString(s, `${1}=<redacted>`)
	s = cliShareCodeRE.ReplaceAllString(s, "<share-code>")
	return strings.TrimSpace(s)
}

func redactInvitationTokens(s string) string {
	const prefix = "lantern-pair1."
	var b strings.Builder
	for {
		i := strings.Index(s, prefix)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString(prefix)
		b.WriteString("<redacted>")
		j := i + len(prefix)
		for j < len(s) && isInvitationTokenChar(s[j]) {
			j++
		}
		s = s[j:]
	}
}

func isInvitationTokenChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_'
}
