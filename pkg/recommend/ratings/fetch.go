/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package ratings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/fsops"
)

var (
	// ErrChecksum is an archive whose SHA-256 is not the registry's.
	ErrChecksum = errors.New("ratings: checksum mismatch")
	// ErrResponseTooLarge is a download over its cap.
	ErrResponseTooLarge = errors.New("ratings: response body exceeds size limit")
	// ErrStatus is an answer other than 200.
	ErrStatus = errors.New("ratings: unexpected status")
)

const (
	// sizeMargin is how far over the registry's size a download may run
	// before it is refused.
	sizeMargin    = 16 << 20
	headerTimeout = 30 * time.Second
)

// Fetcher downloads a dataset's archive. The zero value fetches with no
// rate limit.
type Fetcher struct {
	// HTTP is the client; nil means one with a timeout for the response
	// headers and none for the body.
	HTTP *http.Client
	// Limiter, when set, is waited on before the request. The caller owns
	// rate limiting.
	Limiter *rate.Limiter
}

// Fetch downloads ds's archive to <dir>/<name>.zip and returns that path.
// The body is capped and its SHA-256 checked as it streams; on any failure
// no file is left (ErrChecksum, ErrResponseTooLarge, ErrStatus, or ctx's
// error). It does not retry.
func (f Fetcher) Fetch(ctx context.Context, ds Dataset, dir string) (string, error) {
	if f.Limiter != nil {
		if err := f.Limiter.Wait(ctx); err != nil {
			return "", fmt.Errorf("ratings: wait for rate limiter: %w", err)
		}
	}
	hc := f.HTTP
	if hc == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.ResponseHeaderTimeout = headerTimeout
		defer tr.CloseIdleConnections()
		hc = &http.Client{Transport: tr}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ds.URL, nil)
	if err != nil {
		return "", fmt.Errorf("ratings: build request: %w", err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("ratings: fetch %s: %w", ds.Name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: fetch %s: %d", ErrStatus, ds.Name, resp.StatusCode)
	}
	limit := ds.Size + sizeMargin
	if resp.ContentLength > limit {
		return "", fmt.Errorf("%w: %d bytes declared, cap %d", ErrResponseTooLarge, resp.ContentLength, limit)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("ratings: scratch directory: %w", err)
	}
	path := filepath.Join(dir, ds.Name+".zip")
	body := &verifier{r: io.LimitReader(resp.Body, limit+1), sum: sha256.New(), want: ds.SHA256, limit: limit}
	if err := fsops.AtomicWrite(path, body, 0o640); err != nil {
		return "", fmt.Errorf("ratings: fetch %s: %w", ds.Name, err)
	}
	return path, nil
}

// verifier passes r through and, where r ends, returns the refusal instead
// of io.EOF, so the writer reading it discards what it wrote.
type verifier struct {
	r     io.Reader
	sum   hash.Hash
	want  string
	limit int64
	n     int64
}

func (v *verifier) Read(p []byte) (int, error) {
	n, err := v.r.Read(p)
	v.n += int64(n)
	v.sum.Write(p[:n])
	if v.n > v.limit {
		return n, fmt.Errorf("%w: over %d bytes", ErrResponseTooLarge, v.limit)
	}
	if errors.Is(err, io.EOF) {
		if got := hex.EncodeToString(v.sum.Sum(nil)); got != v.want {
			return n, fmt.Errorf("%w: got %s, want %s", ErrChecksum, got, v.want)
		}
	}
	return n, err
}

// Verify checks a local copy of ds's archive against its SHA-256.
func Verify(ctx context.Context, ds Dataset, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("ratings: open archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	v := &verifier{r: &contextReader{ctx: ctx, r: f}, sum: sha256.New(), want: ds.SHA256, limit: ds.Size + sizeMargin}
	if _, err := io.Copy(io.Discard, v); err != nil {
		return fmt.Errorf("ratings: verify %s: %w", path, err)
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
