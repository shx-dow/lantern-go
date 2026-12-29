// Package lineread selects text lines using verified remote byte ranges.
package lineread

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/shx-dow/lantern-go/pkg/lanternclient"
)

const (
	block     = 64 << 10
	maxScan   = 8 << 20
	maxOutput = 256 << 10
)

type Selection struct {
	first, last int
	tail        bool
}

func Parse(mode, value string) (Selection, error) {
	a, b := "1", value
	switch mode {
	case "lines":
		a, b, _ = strings.Cut(value, "-")
	case "head", "tail":
	default:
		return Selection{}, fmt.Errorf("choose head, tail or lines")
	}
	first, err1 := strconv.Atoi(a)
	last, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || first < 1 || last < first {
		return Selection{}, fmt.Errorf("use a positive line count or an inclusive range such as 5-10")
	}
	return Selection{first, last, mode == "tail"}, nil
}

type Result struct {
	Content string `json:"content"`
	Offset  int64  `json:"offset"`
	Length  int    `json:"length"`
	Total   int64  `json:"total"`
	EOF     bool   `json:"eof"`
}

// VerifiedRange checks the requested extent and digest before exposing bytes.
func VerifiedRange(ctx context.Context, c *lanternclient.Client, device, path string, offset, length int64) (lanternclient.ReadChunk, error) {
	chunk, err := c.ReadContext(ctx, device, path, offset, length)
	if err != nil {
		return lanternclient.ReadChunk{}, err
	}
	if chunk.Offset != offset || chunk.Length > length || chunk.Total < offset || chunk.Length != min(length, chunk.Total-offset) {
		return lanternclient.ReadChunk{}, fmt.Errorf("unexpected read range at byte %d", offset)
	}
	if !strings.EqualFold(fmt.Sprintf("%x", sha256.Sum256(chunk.Data)), chunk.SHA256) {
		return lanternclient.ReadChunk{}, fmt.Errorf("digest mismatch at byte %d", offset)
	}
	return chunk, nil
}

func Read(ctx context.Context, c *lanternclient.Client, device, path string, s Selection) (Result, error) {
	if device == "" || device == "." || device == ".." || strings.ContainsAny(device, "/\\") || path == "" || s.first < 1 {
		return Result{}, fmt.Errorf("specify a device, file and line selection")
	}
	var meta *lanternclient.FileEntry
	var end int64
	if s.tail {
		entry, err := c.StatContext(ctx, device, path)
		if err != nil {
			return Result{}, err
		}
		if entry.IsDir || entry.Size < 0 {
			return Result{}, fmt.Errorf("expected a regular file")
		}
		meta = &entry
		end = entry.Size
	}
	var parts [][]byte
	scanned, breaks := 0, 0
	for {
		if scanned >= maxScan {
			return Result{}, fmt.Errorf("line search exceeds 8 MiB; use a smaller range or lantern get")
		}
		offset, length := int64(scanned), int64(block)
		if s.tail {
			length = min(length, end)
			offset = end - length
			if length == 0 {
				break
			}
		}
		chunk, err := VerifiedRange(ctx, c, device, path, offset, length)
		if err != nil {
			return Result{}, err
		}
		if chunk.Entry == nil || chunk.Entry.Size != chunk.Total || meta != nil && (meta.Size != chunk.Total || meta.ModTime != chunk.Entry.ModTime) {
			return Result{}, fmt.Errorf("file metadata changed or missing; retry the read")
		}
		meta = chunk.Entry
		parts = append(parts, chunk.Data)
		if s.tail && scanned == 0 && bytes.HasSuffix(chunk.Data, []byte("\n")) {
			// A final newline terminates the last line, without adding an empty one.
			breaks--
		}
		scanned += len(chunk.Data)
		breaks += bytes.Count(chunk.Data, []byte("\n"))
		if s.tail {
			end = offset
		}
		if breaks >= s.last || (s.tail && end == 0) || (!s.tail && int64(scanned) == meta.Size) {
			break
		}
	}
	if s.tail {
		slices.Reverse(parts)
	}
	data := bytes.Join(parts, nil)
	start, stop := 0, len(data)
	if s.tail {
		start = afterLines(data, breaks-s.last+1)
	} else {
		start = afterLines(data, s.first-1)
		stop = afterLines(data, s.last)
	}
	selected := data[start:stop]
	if len(selected) > maxOutput {
		return Result{}, fmt.Errorf("selected text exceeds 256 KiB; request fewer lines")
	}
	if !utf8.Valid(selected) || bytes.IndexByte(selected, 0) >= 0 {
		return Result{}, fmt.Errorf("expected UTF-8 text; use lantern get for binary files")
	}
	off := end + int64(start)
	return Result{Content: string(selected), Offset: off, Length: len(selected), Total: meta.Size, EOF: off+int64(len(selected)) == meta.Size}, nil
}

func afterLines(data []byte, n int) int {
	pos := 0
	for n > 0 {
		i := bytes.IndexByte(data[pos:], '\n')
		if i < 0 {
			return len(data)
		}
		pos += i + 1
		n--
	}
	return pos
}
