package filesearch

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shx-dow/lantern-go/internal/lineread"
	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const (
	maxCandidates  = 100
	maxPerFile     = 1 << 20
	maxSearchBytes = 8 << 20
	maxMatchBytes  = 256 << 10
)

type GrepOptions struct {
	Device     string `json:"device"`
	Dir        string `json:"dir"`
	Query      string `json:"query"`
	Glob       string `json:"glob"`
	IgnoreCase bool   `json:"ignore_case"`
	Limit      int    `json:"limit"`
}

type Match struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type GrepResult struct {
	Matches       []Match `json:"matches"`
	Truncated     bool    `json:"truncated"`
	BinarySkipped int     `json:"binary_skipped"`
}

// Grep searches complete lines from a bounded prefix of each candidate.
// Errors invalidate the result, including a permission change during the walk.
func Grep(ctx context.Context, c *lanternclient.Client, o GrepOptions) (GrepResult, error) {
	if o.Query == "" || len(o.Query) > 1024 || !utf8.ValidString(o.Query) || strings.ContainsAny(o.Query, "\r\n\x00") {
		return GrepResult{}, fmt.Errorf("use a single nonempty line of UTF-8 text up to 1024 bytes")
	}
	if o.Limit < 1 || o.Limit > MaxLimit {
		return GrepResult{}, fmt.Errorf("limit must be between 1 and %d", MaxLimit)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Empty files cannot match. Avoid opening zero-size special files as well.
	minimum := int64(1)
	files, err := Find(ctx, c, Options{Device: o.Device, Dir: o.Dir, Pattern: o.Glob, Limit: maxCandidates, MinBytes: &minimum})
	if err != nil {
		return GrepResult{}, err
	}
	pattern := regexp.QuoteMeta(o.Query)
	if o.IgnoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return GrepResult{}, err
	}
	out := GrepResult{Matches: []Match{}, Truncated: files.Truncated}
	remaining := int64(maxSearchBytes)
	output := maxMatchBytes
	for i, f := range files.Files {
		if remaining == 0 {
			out.Truncated = true
			break
		}
		chunk, err := lineread.VerifiedRange(ctx, c, o.Device, f.Path, 0, min(remaining, maxPerFile))
		if err != nil {
			return GrepResult{}, fmt.Errorf("read %q: %w", f.Path, err)
		}
		remaining -= chunk.Length
		data := chunk.Data
		if chunk.Length < chunk.Total {
			out.Truncated = true
			// The last bytes may split a line or even a UTF-8 character.
			data = data[:bytes.LastIndexByte(data, '\n')+1]
		}
		if bytes.IndexByte(chunk.Data, 0) >= 0 || !utf8.Valid(data) {
			out.BinarySkipped++
			continue
		}
		for line := 1; len(data) > 0; line++ {
			raw, rest, _ := bytes.Cut(data, []byte("\n"))
			data = rest
			raw = bytes.TrimSuffix(raw, []byte("\r"))
			if !re.Match(raw) {
				continue
			}
			size := len(raw) + len(f.Path)
			if size > output {
				out.Truncated = true
				continue
			}
			output -= size
			out.Matches = append(out.Matches, Match{Path: f.Path, Line: line, Text: string(raw)})
			if len(out.Matches) == o.Limit {
				out.Truncated = out.Truncated || len(data) > 0 || i+1 < len(files.Files)
				return out, nil
			}
		}
	}
	return out, nil
}
