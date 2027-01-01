package lanternclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shx-dow/lantern-go/internal/filewire"
)

// StartDownload writes a verified binary response to a private staging file.
// A legacy server returns the first JSON range instead, leaving dst untouched.
func (c *Client) StartDownload(ctx context.Context, peer, path string, dst io.Writer) (int64, *ReadChunk, error) {
	if err := c.checkAuthTransport(); err != nil {
		return 0, nil, err
	}
	q := url.Values{"path": {path}, "offset": {"0"}, "length": {"8388608"}, "want_file_sha256": {"true"}}
	route := "/v1/peers/" + url.PathEscape(peer) + "/read?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+route, nil)
	if err != nil {
		return 0, nil, err
	}
	c.setAuth(req)
	req.Header.Set("Accept", filewire.MediaType)
	resp, err := c.transfer.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("daemon download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, nil, apiError(route, resp)
	}
	if resp.Header.Get("Content-Type") != filewire.MediaType {
		var first ReadChunk
		if err := json.NewDecoder(resp.Body).Decode(&first); err != nil {
			return 0, nil, err
		}
		first, err = decodeReadChunk(first, path, peer)
		return 0, &first, err
	}
	size, err := strconv.ParseInt(resp.Header.Get("Lantern-Size"), 10, 64)
	if err != nil {
		return 0, nil, fmt.Errorf("invalid download size: %w", err)
	}
	length, err := filewire.Length(size)
	if err != nil || length != resp.ContentLength {
		return 0, nil, fmt.Errorf("invalid framed download length %d", resp.ContentLength)
	}
	if err := filewire.Receive(dst, resp.Body, size, resp.Header.Get("Lantern-SHA256")); err != nil {
		return 0, nil, err
	}
	return size, nil, nil
}
