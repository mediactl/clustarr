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

// Package manifest is the payload of a direct download (ADR-0031): what a
// .torrent is to the torrent engine and an .nzb to the usenet engine. It
// names one file -- its name, its size and its checksum -- and the sources
// that serve it, in the order to try them. The index agent writes it when
// the direct engine asks for a release's payload (rpc.index.download); the
// engine reads it and holds no site's logic of its own.
//
// It imports nothing of either side, so the index agent links no engine and
// the engine no indexer.
package manifest

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// ContentType is the media type of an encoded manifest, the
// DownloadResponse.ContentType the index agent answers with.
const ContentType = "application/vnd.clustarr.direct+json"

// MaxSources caps a manifest's sources: every mirror of a site and a few
// gateways, with room; more is a malformed manifest.
const MaxSources = 64

// MaxBytes caps an encoded manifest.
const MaxBytes = 256 << 10

// ErrInvalid is wrapped by every Validate and Decode error: the manifest can
// never be fetched, whoever asks again.
var ErrInvalid = errors.New("direct manifest: invalid")

// Manifest is one file and where to fetch it.
type Manifest struct {
	// Name is the file's name as it is published, extension included. It is
	// one path element: the importer reads the release's format from it.
	Name string `json:"name"`

	// SizeBytes is the file's size; 0 when the indexer does not know it. A
	// fetched body of another size is not the file.
	SizeBytes int64 `json:"sizeBytes,omitempty"`

	// MD5 is the file's MD5 in hex; "" when the indexer does not know it. A
	// fetched body of another digest is not the file. It is an identity
	// check against a mirror answering with a page or another edition, not
	// a defence against a hostile one.
	MD5 string `json:"md5,omitempty"`

	// Sources are tried in order until one serves the file whole.
	Sources []Source `json:"sources"`
}

// Source is one address the file may be fetched from.
type Source struct {
	// URL is fetched with GET. With Link unset it is the file itself; with
	// Link set it is a page that names the file's address.
	URL string `json:"url"`

	// Link, when set, is a regular expression (RE2) run over the page at
	// URL: its first submatch, or the whole match when it has none, is the
	// file's address, resolved against the page's. A mirror that hands out
	// a short-lived key per download is asked this way, at the moment of
	// the download.
	Link string `json:"link,omitempty"`

	// Referer, when set, is sent as the Referer of the file's request. With
	// Link set and Referer unset the page's own address is sent.
	Referer string `json:"referer,omitempty"`
}

// Encode validates m and returns its JSON.
func Encode(m Manifest) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if len(b) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes encoded, over %d", ErrInvalid, len(b), MaxBytes)
	}
	return b, nil
}

// Decode reads and validates an encoded manifest.
func Decode(b []byte) (Manifest, error) {
	var m Manifest
	if len(b) > MaxBytes {
		return m, fmt.Errorf("%w: %d bytes, over %d", ErrInvalid, len(b), MaxBytes)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Validate reports whether m can be fetched and published as it stands.
func (m Manifest) Validate() error {
	if err := validName(m.Name); err != nil {
		return err
	}
	if m.SizeBytes < 0 {
		return fmt.Errorf("%w: negative size", ErrInvalid)
	}
	if m.MD5 != "" {
		if b, err := hex.DecodeString(m.MD5); err != nil || len(b) != 16 {
			return fmt.Errorf("%w: md5 is not 32 hex digits", ErrInvalid)
		}
	}
	if len(m.Sources) == 0 {
		return fmt.Errorf("%w: no source", ErrInvalid)
	}
	if len(m.Sources) > MaxSources {
		return fmt.Errorf("%w: %d sources, over %d", ErrInvalid, len(m.Sources), MaxSources)
	}
	for i, s := range m.Sources {
		if err := validURL(s.URL); err != nil {
			return fmt.Errorf("%w: source %d: %w", ErrInvalid, i, err)
		}
		if s.Referer != "" {
			if err := validURL(s.Referer); err != nil {
				return fmt.Errorf("%w: source %d referer: %w", ErrInvalid, i, err)
			}
		}
		if s.Link != "" {
			if _, err := regexp.Compile(s.Link); err != nil {
				return fmt.Errorf("%w: source %d link: %w", ErrInvalid, i, err)
			}
		}
	}
	return nil
}

// validName holds Name to one plain path element.
func validName(name string) error {
	switch {
	case name == "", name == ".", name == "..":
		return fmt.Errorf("%w: no file name", ErrInvalid)
	case len(name) > 255:
		return fmt.Errorf("%w: file name over 255 bytes", ErrInvalid)
	case strings.ContainsAny(name, "/\\\x00"), filepath.Base(name) != name:
		return fmt.Errorf("%w: file name is not one path element", ErrInvalid)
	}
	return nil
}

// validURL holds a source to an absolute http or https address. The error
// names no more of it than its scheme: a mirror's address may carry a key.
func validURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("address does not parse")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("address scheme %q is not http or https", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("address has no host")
	}
	return nil
}
