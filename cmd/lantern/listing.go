package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

// listsRoots reports whether dir asks for the shared roots rather than one
// directory. It mirrors the daemon's own rule (clean "." or empty), so the
// rendering and the empty message always agree with what was actually listed.
func listsRoots(dir string) bool {
	return filepath.Clean(strings.TrimSpace(dir)) == "."
}

// renderListing prints one directory's entries. A directory gets a trailing
// slash and no size, because `lantern get` copies files and not directories:
// "notes" and "notes/" are different things, and this listing is the only
// place a person can tell which one they are about to ask for. A dash where
// the size goes is the same convention ls uses.
func renderListing(w io.Writer, entries []lanternclient.FileEntry) {
	for _, f := range entries {
		if f.IsDir {
			fmt.Fprintf(w, "%s/ - %s\n", f.Name, f.ModTime)
			continue
		}
		fmt.Fprintf(w, "%s %d %s\n", f.Name, f.Size, f.ModTime)
	}
}

// renderRoots prints the shared roots themselves. They are absolute paths
// rather than names inside a directory, so a size and a timestamp would be
// noise; the path is the whole answer.
func renderRoots(w io.Writer, entries []lanternclient.FileEntry) {
	for _, f := range entries {
		fmt.Fprintln(w, f.Name)
	}
}

// parseLsTarget decides whether an ls argument names a paired device. The
// device and directory split at the first colon, leaving any further colons
// in the directory. A drive letter or a separator before the colon is a local
// path, including Windows paths such as C:, C:foo, C:/foo and C:\foo.
func parseLsTarget(arg string) (device, dir string, remote bool) {
	device, dir, found := strings.Cut(arg, ":")
	if !found || device == "" {
		return "", "", false
	}
	if len(device) == 1 && ((device[0] >= 'a' && device[0] <= 'z') || (device[0] >= 'A' && device[0] <= 'Z')) {
		return "", "", false
	}
	if strings.ContainsAny(device, `/\`) {
		return "", "", false
	}
	return device, dir, true
}

func runLs(c *lanternclient.Client, opts cliOptions) {
	arg := ""
	if len(opts.positional) > 0 {
		arg = opts.positional[0]
	}
	if device, dir, remote := parseLsTarget(arg); remote {
		runRemoteFiles(c, opts, device, dir)
		return
	}
	runLocalFiles(c, opts, arg)
}

func runLocalFiles(c *lanternclient.Client, opts cliOptions, dir string) {
	files, err := c.Files(dir)
	if err != nil {
		fatalCommand(opLocalFiles, opts, err)
	}
	renderFileList(opts, files, dir, true)
}

func runRemoteFiles(c *lanternclient.Client, opts cliOptions, device, dir string) {
	files, err := c.RemoteFiles(device, dir)
	if err != nil {
		fatalCommand(opRemoteFiles, opts, err)
	}
	renderFileList(opts, files, dir, false)
}

func renderFileList(opts cliOptions, files []lanternclient.FileEntry, dir string, local bool) {
	roots := listsRoots(dir)
	if opts.jsonOut {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"files": files})
	} else if len(files) == 0 {
		if local {
			if roots {
				fmt.Println("no shared roots (configure --shared-dirs on lanternd)")
			} else {
				fmt.Printf("no files in %s\n", dir)
			}
		} else {
			if roots {
				fmt.Println("no shared roots")
			} else {
				fmt.Printf("no files in %s\n", dir)
			}
		}
	} else if roots {
		renderRoots(os.Stdout, files)
	} else {
		renderListing(os.Stdout, files)
	}
}
