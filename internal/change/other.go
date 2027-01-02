//go:build !windows

package change

import "os"

func pin(*os.File) (*os.File, string) { return nil, "" }
func stamp(*os.File) string           { return "" }

func Saver() bool { return false }
