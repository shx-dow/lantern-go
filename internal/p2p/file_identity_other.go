//go:build !linux && !darwin && !windows

package p2p

import (
	"errors"
	"os"
)

func objectIDFromFile(*os.File) (string, error) {
	return "", errors.New("persistent filesystem identity is not supported on this platform")
}
