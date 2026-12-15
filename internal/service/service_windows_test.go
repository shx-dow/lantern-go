//go:build windows

package service

import (
	"context"
	"errors"
	"testing"
)

func TestInspectWindowsDaemon(t *testing.T) {
	old := commandRunner
	t.Cleanup(func() { commandRunner = old })
	for _, tt := range []struct {
		name, processes string
		running, failed bool
	}{
		{"status alone", `["lantern.exe service status"]`, false, false},
		{"daemon argument", `["lantern.exe help daemon","lantern.exe daemonize"]`, false, false},
		{"quoted daemon alongside status", `["lantern.exe service status","\"C:\\Program Files\\Lantern.EXE\" daemon --allow-writes"]`, true, false},
		{"empty", `[]`, false, false},
		{"query failed", "", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			commandRunner = func(_ context.Context, name string, args ...string) ([]byte, error) {
				switch name {
				case "reg":
					return []byte("Lantern REG_SZ lantern.exe daemon"), nil
				case "tasklist":
					return []byte("lantern.exe 1234 Console"), nil
				case "powershell.exe":
					if tt.failed {
						return nil, errors.New("query failed")
					}
					return []byte(tt.processes), nil
				default:
					t.Fatalf("unexpected command %q", name)
					return nil, nil
				}
			}
			st, err := Inspect(context.Background())
			if (err != nil) != tt.failed || !st.Installed || st.Running != tt.running {
				t.Fatalf("Inspect = %+v, %v", st, err)
			}
			if !tt.failed && !tt.running && st.Fix != "lantern daemon" {
				t.Errorf("Fix = %q", st.Fix)
			}
		})
	}
}
