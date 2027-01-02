//go:build !windows

package p2p

import (
	"github.com/shx-dow/lantern-go/internal/treewire"
	"os"
)

// The existing recovery journal handles filesystems without group commit.
func publishEdits(string, string, os.FileInfo, []treewire.Edit, os.FileMode, func() error) (bool, error) {
	return false, nil
}
