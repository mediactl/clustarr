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

package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

const (
	partialSuffix = ".partial"
	maxRetries    = 5
	progressEvery = time.Second
)

// retryable marks a failure another attempt may not meet: a transport error,
// a short body, a 429 or a 5xx.
type retryable struct{ err error }

func (r retryable) Error() string { return r.err.Error() }
func (r retryable) Unwrap() error { return r.err }

// meter counts bytes across every file and reports them, at most about once
// a second.
type meter struct {
	report func(done, total int64)
	total  int64
	before int64 // the bytes of the files already finished
	last   time.Time
}

func (m *meter) at(offset int64, force bool) {
	if m.report == nil || (!force && time.Since(m.last) < progressEvery) {
		return
	}
	m.last = time.Now()
	m.report(m.before+offset, m.total)
}

// Fetch makes files present under dir, at dir/<repo>/<File.Path>, and returns
// the local path of the first. A file already there with the right size is
// kept (and, when verify is true, its checksum checked); a partial one is
// resumed. progress, if not nil, is called with bytes done and total across
// all files, at most about once a second, and once more when all are there.
func (c *Client) Fetch(ctx context.Context, dir, repo string, files []File, verify bool, progress func(done, total int64)) (string, error) {
	ctx, span := tracing.Start(ctx, "hub.fetch")
	defer span.End()
	first, err := c.fetch(ctx, dir, repo, files, verify, progress)
	if err != nil {
		tracing.RecordError(span, err)
		return "", fmt.Errorf("hub: fetch %s: %w", repo, err)
	}
	return first, nil
}

func (c *Client) fetch(ctx context.Context, dir, repo string, files []File, verify bool, progress func(done, total int64)) (string, error) {
	if len(files) == 0 {
		return "", errors.New("no files")
	}
	if !validRepo(repo) {
		return "", fmt.Errorf("%w: repository %q", ErrUnsafePath, repo)
	}
	// Every path and size is checked before anything is written.
	m := &meter{report: progress}
	for _, f := range files {
		if !validPath(f.Path) {
			return "", fmt.Errorf("%w: file %q", ErrUnsafePath, f.Path)
		}
		if f.Size <= 0 {
			return "", fmt.Errorf("file %s: no size", f.Path)
		}
		m.total += f.Size
	}
	hc, done := c.httpClient()
	defer done()

	var first string
	for i, f := range files {
		final := filepath.Join(dir, filepath.FromSlash(repo), filepath.FromSlash(f.Path))
		if i == 0 {
			first = final
		}
		if err := c.fetchFile(ctx, hc, repo, f, final, verify, m); err != nil {
			return "", fmt.Errorf("file %s: %w", f.Path, err)
		}
		m.before += f.Size
	}
	m.at(0, true)
	return first, nil
}

func (c *Client) fetchFile(ctx context.Context, hc *http.Client, repo string, f File, final string, verify bool, m *meter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	want := ""
	if verify {
		want = strings.ToLower(f.SHA256)
	}
	part := final + partialSuffix

	info, err := os.Stat(final)
	switch {
	case err == nil && info.Mode().IsRegular() && info.Size() == f.Size:
		if err := checkSum(ctx, final, want, nil); err != nil {
			return err
		}
		if err := os.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return err
	}

	url := c.base() + "/" + repo + "/resolve/main/" + escapePath(f.Path)
	sum := &running{}
	log := logging.FromContext(ctx)
	log.InfoContext(ctx, "downloading model file", "repo", repo, "file", f.Path, "size", f.Size)
	for retry := 0; ; retry++ {
		err := c.attempt(ctx, hc, url, part, f.Size, sum, m)
		if err == nil {
			break
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		var again retryable
		if !errors.As(err, &again) || retry == maxRetries {
			return err
		}
		wait := time.Second << retry
		if c.Backoff != nil {
			wait = c.Backoff(retry)
		}
		log.WarnContext(ctx, "model download interrupted, retrying", "repo", repo, "file", f.Path, "wait", wait, "err", err)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}

	if err := checkSum(ctx, part, want, sum.complete(f.Size)); err != nil {
		return err
	}
	if err := os.Rename(part, final); err != nil {
		return err
	}
	return syncDir(filepath.Dir(final))
}

// running is the hash of a download that started from zero, kept across the
// retries that resume exactly where it stopped.
type running struct {
	h hash.Hash
	n int64
}

func (r *running) Write(p []byte) (int, error) {
	if r.h != nil {
		r.h.Write(p)
		r.n += int64(len(p))
	}
	return len(p), nil
}

// from readies r for bytes written at offset.
func (r *running) from(offset int64) {
	switch {
	case offset == 0:
		r.h, r.n = sha256.New(), 0
	case offset != r.n:
		r.h = nil
	}
}

// complete is the hash of all size bytes, or nil when the file must be read.
func (r *running) complete(size int64) []byte {
	if r.h == nil || r.n != size {
		return nil
	}
	return r.h.Sum(nil)
}

// bodyReader keeps the error the body failed with, to tell it from a failure
// to write.
type bodyReader struct {
	r   io.Reader
	err error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		b.err = err
	}
	return n, err
}

type meterWriter struct {
	m      *meter
	offset int64
}

func (w *meterWriter) Write(p []byte) (int, error) {
	w.offset += int64(len(p))
	w.m.at(w.offset, false)
	return len(p), nil
}

// attempt is one request that brings part up to size bytes, or as near as the
// connection lasts. What it wrote is synced before it reports success.
func (c *Client) attempt(ctx context.Context, hc *http.Client, url, part string, size int64, sum *running, m *meter) (err error) {
	file, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := file.Close(); err == nil {
			err = cerr
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	have := info.Size()
	if have > size {
		have = 0
		if err := file.Truncate(0); err != nil {
			return err
		}
	}

	// identity: the sizes and ranges are of the file, not of an encoding.
	header := http.Header{"User-Agent": {userAgent}, "Accept-Encoding": {"identity"}}
	if have > 0 {
		header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := c.do(ctx, hc, url, header)
	if err != nil {
		return retryable{err}
	}
	defer func() { _ = resp.Body.Close() }()

	switch code := resp.StatusCode; {
	case code == http.StatusPartialContent && have > 0:
		if !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", have)) {
			if err := file.Truncate(0); err != nil {
				return err
			}
			return retryable{fmt.Errorf("asked from byte %d, got range %q", have, resp.Header.Get("Content-Range"))}
		}
	case code == http.StatusOK:
		have = 0
		if err := file.Truncate(0); err != nil {
			return err
		}
	case code == http.StatusRequestedRangeNotSatisfiable && have == size:
		return file.Sync()
	case code == http.StatusRequestedRangeNotSatisfiable && have > 0:
		if err := file.Truncate(0); err != nil {
			return err
		}
		return retryable{fmt.Errorf("status %d with %d of %d bytes", code, have, size)}
	case code == http.StatusTooManyRequests || code >= http.StatusInternalServerError:
		return retryable{c.statusError(code)}
	default:
		return c.statusError(code)
	}
	if resp.ContentLength > size-have {
		return fmt.Errorf("the hub is sending %d bytes where %d are left of %d: the file has changed", resp.ContentLength, size-have, size)
	}

	if _, err := file.Seek(have, io.SeekStart); err != nil {
		return err
	}
	sum.from(have)
	counted := &meterWriter{m: m, offset: have}
	body := &bodyReader{r: io.LimitReader(resp.Body, size-have)}
	n, err := io.Copy(io.MultiWriter(file, sum, counted), body)
	switch {
	case body.err != nil:
		return retryable{fmt.Errorf("read body: %w", body.err)}
	case err != nil:
		return fmt.Errorf("write %s: %w", part, err)
	case have+n < size:
		return retryable{fmt.Errorf("body ended at %d of %d bytes: %w", have+n, size, io.ErrUnexpectedEOF)}
	}
	return file.Sync()
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// checkSum compares the file at name with want, deleting it on a mismatch.
// got is its hash when already known. An empty want checks nothing.
func checkSum(ctx context.Context, name, want string, got []byte) error {
	if want == "" {
		return nil
	}
	if got == nil {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		h := sha256.New()
		if _, err := io.Copy(h, ctxReader{ctx, f}); err != nil {
			return fmt.Errorf("hash %s: %w", name, err)
		}
		got = h.Sum(nil)
	}
	if sum := hex.EncodeToString(got); sum != want {
		if err := os.Remove(name); err != nil {
			return fmt.Errorf("%w: got %s, want %s; delete: %w", ErrChecksum, sum, want, err)
		}
		return fmt.Errorf("%w: got %s, want %s; %s deleted", ErrChecksum, sum, want, name)
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
