package mcpserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

func TestDeleteRequiresAcknowledgement(t *testing.T) {
	for _, drop := range []bool{true, false} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if drop {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		c := lanternclient.New(ts.URL, "")
		for _, name := range []string{"cancel", "trust_remove"} {
			got, err := callTool(t.Context(), c, name, map[string]any{"id": "code", "peer_id": "peer"})
			if (err != nil) != drop || (got == nil) != drop {
				t.Errorf("%s drop=%v: got %v, %v", name, drop, got, err)
			}
		}
		ts.Close()
	}
}

func TestTransferToolsPreserveResponseAndCancel(t *testing.T) {
	for _, name := range []string{"read", "push"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.URL.Query().Get("path") == "block" || strings.Contains(string(body), "block") {
					cancel()
					select {
					case <-r.Context().Done():
					case <-time.After(3 * time.Second):
						t.Error("request remained active")
					}
					return
				}
				io.WriteString(w, `{"extra":"preserved"}`)
			}))
			defer ts.Close()
			c := lanternclient.New(ts.URL, "")
			args := map[string]any{"path": "file"}
			if name == "read" {
				args["device"] = "peer"
			} else {
				args["to"] = "peer"
			}
			got, err := callTool(ctx, c, name, args)
			if err != nil || got.(map[string]any)["extra"] != "preserved" {
				t.Fatalf("got %v, %v", got, err)
			}
			args["path"] = "block"
			if _, err := callTool(ctx, c, name, args); !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v, want cancellation", err)
			}
		})
	}
}
