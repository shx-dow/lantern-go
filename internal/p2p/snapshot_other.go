//go:build !windows

package p2p

func reserveSnapshot(int64) ([]byte, func()) { return nil, nil }
