// SPDX-License-Identifier: Apache-2.0
package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// HTTPFetch is a Fetcher over HTTPS: it follows redirects only to https:// (GitHub's release files
// redirect to its download host) and gives up on a transfer that stalls. What it downloads is checked
// against the signed manifest, so the transport is not what makes it safe.
func HTTPFetch(userAgent string) Fetcher {
	c := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" {
				return fmt.Errorf("redirect to %s:// refused", req.URL.Scheme)
			}
			return nil
		},
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: time.Minute,
			IdleConnTimeout:       time.Minute,
		},
	}
	return func(ctx context.Context, url string, w io.Writer, limit int64) error {
		ctx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := c.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		if resp.ContentLength > limit {
			return fmt.Errorf("%d bytes, more than the %d expected", resp.ContentLength, limit)
		}
		// A transfer with no data for stallAfter is given up (the request's context ends).
		progress := time.AfterFunc(stallAfter, func() { cancel(errStalled) })
		defer progress.Stop()
		n, err := io.Copy(w, &progressReader{r: io.LimitReader(resp.Body, limit+1), t: progress})
		if err != nil {
			if c := context.Cause(ctx); c != nil {
				return c
			}
			return err
		}
		if n > limit {
			return fmt.Errorf("more than the %d bytes expected", limit)
		}
		return nil
	}
}

// stallAfter: a download with no data for this long is given up.
const stallAfter = 2 * time.Minute

var errStalled = fmt.Errorf("no data for %s", stallAfter)

// progressReader resets t on every read that returned data.
type progressReader struct {
	r io.Reader
	t *time.Timer
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.t.Reset(stallAfter)
	}
	return n, err
}
