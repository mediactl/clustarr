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

// Package pages reads one page of a comic archive (.cbz, .cbr, .cb7, .cbt)
// for an OPDS-PSE stream. A page is an entry pagecount.IsPage admits, so page
// N is always drawn from the set pagecount.Of counted.
package pages

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"

	"github.com/mediactl/clustarr/pkg/mediainfo/pagecount"
)

// MaxPageSize caps one page's bytes.
const MaxPageSize = 64 << 20

var (
	// ErrUnsupported is the answer for a file that is not a .cbz, .cbr, .cb7
	// or .cbt.
	ErrUnsupported = errors.New("pages: unsupported archive type")
	// ErrNoPage is the answer for a page number outside the archive.
	ErrNoPage = errors.New("pages: no such page")
	// ErrPageTooLarge is the answer for a page over MaxPageSize.
	ErrPageTooLarge = errors.New("pages: page too large")
)

// Page is one page's bytes. The caller closes Body, which closes the archive.
type Page struct {
	Name        string
	ContentType string
	Size        int64 // -1 when unknown
	Body        io.ReadCloser
}

var contentTypes = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".webp": "image/webp",
	".gif": "image/gif", ".bmp": "image/bmp", ".avif": "image/avif", ".jxl": "image/jxl",
}

func contentType(name string) string {
	if t, ok := contentTypes[strings.ToLower(filepath.Ext(name))]; ok {
		return t
	}
	return "application/octet-stream"
}

// Names lists the page entries of the archive in reading order.
func Names(path string) ([]string, error) {
	var (
		names []string
		err   error
	)
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cbz":
		names, err = zipNames(path)
	case ".cbr":
		names, err = rarNames(path)
	case ".cb7":
		names, err = sevenNames(path)
	case ".cbt":
		names, err = tarNames(path)
	default:
		return nil, ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	sort.SliceStable(names, func(i, j int) bool { return naturalLess(names[i], names[j]) })
	return names, nil
}

// Open returns page n (0-based) of the archive.
func Open(path string, n int) (Page, error) {
	names, err := Names(path)
	if err != nil {
		return Page{}, err
	}
	if n < 0 || n >= len(names) {
		return Page{}, ErrNoPage
	}
	name := names[n]
	var (
		rc   io.ReadCloser
		size int64
	)
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cbz":
		rc, size, err = openZip(path, name)
	case ".cbr":
		rc, size, err = openRar(path, name)
	case ".cb7":
		rc, size, err = openSeven(path, name)
	default:
		rc, size, err = openTar(path, name)
	}
	if err != nil {
		return Page{}, err
	}
	if size > MaxPageSize {
		_ = rc.Close()
		return Page{}, fmt.Errorf("%w: %s is %d bytes", ErrPageTooLarge, name, size)
	}
	return Page{
		Name:        name,
		ContentType: contentType(name),
		Size:        size,
		Body:        &capped{r: io.LimitedReader{R: rc, N: MaxPageSize + 1}, c: rc, name: name},
	}, nil
}

// capped errors when more than MaxPageSize bytes come out.
type capped struct {
	r    io.LimitedReader
	c    io.Closer
	name string
}

func (c *capped) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.r.N <= 0 {
		return max(0, n-1), fmt.Errorf("%w: %s", ErrPageTooLarge, c.name)
	}
	return n, err
}

func (c *capped) Close() error { return c.c.Close() }

// multi closes a reader and then the archive under it.
type multi struct {
	io.Reader
	closers []io.Closer
}

func (m *multi) Close() error {
	var first error
	for _, c := range m.closers {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func zipNames(path string) ([]string, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("pages: open %s: %w", path, err)
	}
	defer func() { _ = r.Close() }()
	var out []string
	for _, f := range r.File {
		if !f.FileInfo().IsDir() && pagecount.IsPage(f.Name) {
			out = append(out, f.Name)
		}
	}
	return out, nil
}

func openZip(path, name string) (io.ReadCloser, int64, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, 0, fmt.Errorf("pages: open %s: %w", path, err)
	}
	for _, f := range r.File {
		if f.Name != name || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			_ = r.Close()
			return nil, 0, fmt.Errorf("pages: open %s in %s: %w", name, path, err)
		}
		return &multi{rc, []io.Closer{rc, r}}, int64(min(f.UncompressedSize64, 1<<62)), nil //nolint:gosec // clamped
	}
	_ = r.Close()
	return nil, 0, ErrNoPage
}

func sevenNames(path string) ([]string, error) {
	r, err := sevenzip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("pages: open %s: %w", path, err)
	}
	defer func() { _ = r.Close() }()
	var out []string
	for _, f := range r.File {
		if !f.FileInfo().IsDir() && pagecount.IsPage(f.Name) {
			out = append(out, f.Name)
		}
	}
	return out, nil
}

func openSeven(path, name string) (io.ReadCloser, int64, error) {
	r, err := sevenzip.OpenReader(path)
	if err != nil {
		return nil, 0, fmt.Errorf("pages: open %s: %w", path, err)
	}
	for _, f := range r.File {
		if f.Name != name || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			_ = r.Close()
			return nil, 0, fmt.Errorf("pages: open %s in %s: %w", name, path, err)
		}
		return &multi{rc, []io.Closer{rc, r}}, int64(min(f.UncompressedSize, 1<<62)), nil //nolint:gosec // clamped
	}
	_ = r.Close()
	return nil, 0, ErrNoPage
}

func tarNames(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("pages: open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	tr := tar.NewReader(bufio.NewReader(f))
	var out []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("pages: list %s: %w", path, err)
		}
		if h.Typeflag == tar.TypeReg && pagecount.IsPage(h.Name) {
			out = append(out, h.Name)
		}
	}
}

func openTar(path, name string) (io.ReadCloser, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, fmt.Errorf("pages: open %s: %w", path, err)
	}
	tr := tar.NewReader(bufio.NewReader(f))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			_ = f.Close()
			return nil, 0, ErrNoPage
		}
		if err != nil {
			_ = f.Close()
			return nil, 0, fmt.Errorf("pages: read %s: %w", path, err)
		}
		if h.Typeflag == tar.TypeReg && h.Name == name {
			return &multi{tr, []io.Closer{f}}, h.Size, nil
		}
	}
}

func rarNames(path string) ([]string, error) {
	r, err := rardecode.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("pages: open %s: %w", path, err)
	}
	defer func() { _ = r.Close() }()
	var out []string
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("pages: list %s: %w", path, err)
		}
		if !h.IsDir && pagecount.IsPage(h.Name) {
			out = append(out, h.Name)
		}
	}
}

// openRar streams through the archive to the entry, which is what a solid
// archive needs: each entry depends on the ones before it.
func openRar(path, name string) (io.ReadCloser, int64, error) {
	r, err := rardecode.OpenReader(path)
	if err != nil {
		return nil, 0, fmt.Errorf("pages: open %s: %w", path, err)
	}
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			_ = r.Close()
			return nil, 0, ErrNoPage
		}
		if err != nil {
			_ = r.Close()
			return nil, 0, fmt.Errorf("pages: read %s: %w", path, err)
		}
		if !h.IsDir && h.Name == name {
			size := h.UnPackedSize
			if h.UnKnownSize {
				size = -1
			}
			return &multi{r, []io.Closer{r}}, size, nil
		}
	}
}

// naturalLess orders names by their chunks of digits (by value) and of
// other characters (case-insensitive), then by the raw name.
func naturalLess(a, b string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	for la != "" && lb != "" {
		ca, ra := chunk(la)
		cb, rb := chunk(lb)
		la, lb = ra, rb
		if ca == cb {
			continue
		}
		if isDigit(ca[0]) && isDigit(cb[0]) {
			ta, tb := strings.TrimLeft(ca, "0"), strings.TrimLeft(cb, "0")
			if len(ta) != len(tb) {
				return len(ta) < len(tb)
			}
			if ta != tb {
				return ta < tb
			}
			continue // 01 and 1: equal in value
		}
		return ca < cb
	}
	if la != lb {
		return la == ""
	}
	return a < b
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// chunk splits off the leading run of digits or of non-digits.
func chunk(s string) (head, rest string) {
	d := isDigit(s[0])
	i := 1
	for i < len(s) && isDigit(s[i]) == d {
		i++
	}
	return s[:i], s[i:]
}
