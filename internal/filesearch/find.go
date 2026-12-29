// Package filesearch searches metadata through the existing remote listing API.
package filesearch

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const (
	DefaultLimit = 50
	MaxLimit     = 200
	maxListings  = 128
	maxEntries   = 10000
	// The list protocol doesn't indicate whether it dropped additional entries.
	listingCap = 1000
)

type Options struct {
	Device   string `json:"device"`
	Dir      string `json:"dir"`
	Pattern  string `json:"pattern"`
	Limit    int    `json:"limit"`
	MinBytes *int64 `json:"min_bytes"`
	MaxBytes *int64 `json:"max_bytes"`
	Since    string `json:"since"`
	Before   string `json:"before"`
}

type File struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
}

type Result struct {
	Files     []File `json:"files"`
	Truncated bool   `json:"truncated"`
}

func (o Options) validate() error {
	if strings.TrimSpace(o.Device) == "" || o.Device == "." || o.Device == ".." || strings.ContainsAny(o.Device, "/\\") {
		return fmt.Errorf("specify a paired device")
	}
	if o.Dir != strings.TrimSpace(o.Dir) {
		return fmt.Errorf("directory cannot start or end with whitespace")
	}
	for _, part := range strings.FieldsFunc(o.Dir, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return fmt.Errorf("specify a directory without .. components")
		}
	}
	if o.Pattern == "" || len(o.Pattern) > 256 || strings.Contains(o.Pattern, "/") {
		return fmt.Errorf("use a filename glob of up to 256 bytes, such as *.pdf")
	}
	if _, err := path.Match(o.Pattern, ""); err != nil {
		return fmt.Errorf("invalid filename glob: %w", err)
	}
	if o.Limit < 1 || o.Limit > MaxLimit {
		return fmt.Errorf("limit must be between 1 and %d", MaxLimit)
	}
	if o.MinBytes != nil && *o.MinBytes < 0 || o.MaxBytes != nil && *o.MaxBytes < 0 {
		return fmt.Errorf("byte limits must be nonnegative")
	}
	if o.MinBytes != nil && o.MaxBytes != nil && *o.MinBytes > *o.MaxBytes {
		return fmt.Errorf("min_bytes exceeds max_bytes")
	}
	for _, d := range []string{o.Since, o.Before} {
		if d != "" {
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				return fmt.Errorf("use YYYY-MM-DD for dates")
			}
		}
	}
	if o.Before != "" && o.Since >= o.Before {
		return fmt.Errorf("since must be earlier than before")
	}
	return nil
}

// Find walks breadth first. Each request goes through the peer's read gate.
func Find(ctx context.Context, c *lanternclient.Client, o Options) (Result, error) {
	if err := o.validate(); err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := Result{Files: []File{}}
	// The peer treats ./ and repeated dot segments as a root listing.
	if path.Clean(o.Dir) == "." {
		o.Dir = ""
	}
	dirs := []string{o.Dir}
	budget := maxListings
	seen := map[string]bool{o.Dir: true}
	scanned := 0
	for i := 0; i < len(dirs); i++ {
		if scanned == maxEntries {
			out.Truncated = true
			return out, nil
		}
		dir := dirs[i]
		entries, err := c.RemoteFilesContext(ctx, o.Device, dir)
		if err != nil {
			return Result{}, err
		}
		if len(entries) >= listingCap {
			out.Truncated = true
		}
		// A bare name can address a root, but "root/child" is resolved
		// relative to each root. Let the peer reject ambiguous names first.
		bare := path.Clean(strings.ReplaceAll(dir, "\\", "/"))
		if i == 0 && len(entries) > 0 && bare != "." && !strings.ContainsAny(bare, "/:") {
			roots, err := c.RemoteFilesContext(ctx, o.Device, "")
			if err != nil {
				return Result{}, err
			}
			budget--
			if len(roots) > maxEntries {
				out.Truncated = true
				return out, nil
			}
			scanned += len(roots)
			for _, root := range roots {
				full, base := entryPath("", root.Name)
				if root.IsDir && root.NameB64 == "" && base == bare {
					dir = full
					break
				}
			}
		}
		for j, e := range entries {
			if scanned == maxEntries {
				out.Truncated = true
				return out, nil
			}
			scanned++
			full, name := entryPath(dir, e.Name)
			if e.NameB64 != "" || full == "" || strings.TrimSpace(full) != full {
				out.Truncated = true
				continue
			}
			if seen[full] {
				continue
			}
			if e.IsDir {
				if len(dirs) == budget {
					out.Truncated = true
					continue
				}
				seen[full] = true
				dirs = append(dirs, full)
				continue
			}
			matched, _ := path.Match(o.Pattern, name)
			if !matched || o.MinBytes != nil && e.Size < *o.MinBytes || o.MaxBytes != nil && e.Size > *o.MaxBytes {
				continue
			}
			// Listing timestamps are RFC3339 UTC, so date prefixes sort chronologically.
			if o.Since != "" || o.Before != "" {
				day, _, ok := strings.Cut(e.ModTime, "T")
				if !ok {
					out.Truncated = true
					continue
				}
				if day < o.Since || o.Before != "" && day >= o.Before {
					continue
				}
			}
			seen[full] = true
			out.Files = append(out.Files, File{Path: full, Size: e.Size, ModTime: e.ModTime})
			if len(out.Files) == o.Limit {
				out.Truncated = out.Truncated || j+1 < len(entries) || i+1 < len(dirs)
				return out, nil
			}
		}
	}
	return out, nil
}

// Root listings contain absolute paths. Child listings contain single names.
// The peer's path separator can differ from the local operating system's.
func entryPath(dir, name string) (string, string) {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, 0) {
		return "", ""
	}
	if dir == "" || dir == "." {
		return name, path.Base(strings.ReplaceAll(name, "\\", "/"))
	}
	if strings.ContainsAny(name, "/\\") {
		return "", ""
	}
	sep := "/"
	if strings.HasPrefix(dir, "\\\\") || len(dir) >= 3 && dir[1:3] == ":\\" {
		sep = "\\"
	}
	return strings.TrimSuffix(dir, sep) + sep + name, name
}
