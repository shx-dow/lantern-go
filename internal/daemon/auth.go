package daemon

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/shx-dow/lantern-go/internal/paths"
	"github.com/shx-dow/lantern-go/internal/storage"
)

// TokenFileName is the owner-only file holding the daemon bearer token. It is
// exported so the daemon can tell the operator where to find it: an agent
// client needs this token, and nothing else reveals it.
const TokenFileName = ".lanternd-token"

// TokenPath returns the file the daemon's bearer token is read from or
// written to for a given data directory.
func TokenPath(dir string) string {
	if strings.TrimSpace(dir) == "" {
		dir = paths.Data()
	}
	return filepath.Join(dir, TokenFileName)
}

// GenerateToken mints a 256-bit hex bearer token.
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// LoadOrCreateToken returns the token in dir, creating and persisting one
// with owner-only permissions when absent. An explicit token (flag/env)
// takes precedence and is never written to disk by us.
func LoadOrCreateToken(dir, explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit), nil
	}
	if dir == "" {
		dir = paths.Data()
	}
	path := TokenPath(dir)
	if err := ownerOnlyTokenFile(path); err == nil {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read token file: %w", err)
		}
		if tok := strings.TrimSpace(string(data)); tok != "" {
			return tok, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	tok, err := GenerateToken()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("create token dir: %w", err)
	}
	if err := storage.WritePrivateFile(path, []byte(tok+"\n")); err != nil {
		return "", fmt.Errorf("persist token: %w", err)
	}
	return tok, nil
}

// ownerOnlyTokenFile narrows an existing token file to owner-only and refuses
// one that is not a regular file. A token readable by another account is a
// credential leak, and a symlink here would make the chmod follow it somewhere
// outside the data dir.
func ownerOnlyTokenFile(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("check token file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("token file %s is not a regular file; remove it and restart so a fresh token can be written", path)
	}
	if fi.Mode().Perm()&0o077 == 0 {
		return nil
	}
	if err := os.Chmod(path, 0600); err != nil {
		return fmt.Errorf("token file %s is readable by other accounts and could not be narrowed to owner-only: %w", path, err)
	}
	return nil
}

// RequireAuth wraps next, rejecting requests without the bearer token.
// Comparison is constant-time. Empty token disables auth (tests only);
// production daemons always set one.
func RequireAuth(next http.Handler, token string) http.Handler {
	if token == "" {
		return next
	}
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(bearer(r.Header.Get("Authorization")))
		if len(got) == 0 || subtle.ConstantTimeCompare(got, want) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="lanternd"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "missing or invalid daemon token (use --daemon-token, $LANTERN_DAEMON_TOKEN, or the daemon's token file)",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearer(header string) string {
	if rest, ok := strings.CutPrefix(header, "Bearer "); ok {
		return strings.TrimSpace(rest)
	}
	return ""
}
