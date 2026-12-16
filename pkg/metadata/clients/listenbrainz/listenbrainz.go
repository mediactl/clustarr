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

// Package listenbrainz is the keyless similar-artists source (owner,
// 2026-12-16, docs/superpowers/specs/2026-12-16-recommendations-design.md
// §13): ListenBrainz Labs' session-based similarity, by an artist's
// MusicBrainz id. MusicBrainz itself has no "similar artists"; this answers
// the artists listeners of one also played, best first, each with its own
// MBID, so the recommendation engine can name an artist the library lacks.
package listenbrainz

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/httpjson"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// DefaultBaseURL is ListenBrainz Labs' API host.
const DefaultBaseURL = "https://labs.api.listenbrainz.org"

// Algorithm is the similarity the client asks for: the session-based model
// over 7,500 days (verified 2026-12-16: 100 artists, best first, for
// Radiohead).
const Algorithm = "session_based_days_7500_session_300_contribution_5_threshold_10_limit_100_filter_True_skip_30"

// MaxResults is the most refs SimilarArtists returns (the gateway keeps
// extended.MaxSimilar of them in any case).
const MaxResults = 20

// DefaultRate and DefaultBurst are the polite default: ListenBrainz
// publishes no limit for Labs, and one artist refresh costs one request.
const (
	DefaultRate  rate.Limit = 1
	DefaultBurst int        = 1
)

// Config configures a Client. No key: the Labs API is public.
type Config struct {
	HTTPClient *http.Client
	BaseURL    string
	// Limiter is the caller's; nil means no limiting here.
	Limiter   *rate.Limiter
	UserAgent string
}

// Client reads similar artists.
type Client struct {
	h    *httpjson.Client
	base string
}

// New builds a Client.
func New(cfg Config) *Client {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return &Client{
		h:    &httpjson.Client{Provider: "listenbrainz", HTTP: cfg.HTTPClient, Limiter: cfg.Limiter, UserAgent: cfg.UserAgent},
		base: base,
	}
}

// Name implements metadata.Provider.
func (c *Client) Name() string { return "listenbrainz" }

// Capabilities implements metadata.Provider: no lookup and no search; the
// client answers only SimilarArtists.
func (c *Client) Capabilities() metadata.Capabilities { return metadata.Capabilities{} }

var _ metadata.SimilarArtistsProvider = (*Client)(nil)

type similarEntry struct {
	MBID string `json:"artist_mbid"`
	Name string `json:"name"`
}

// SimilarArtists implements metadata.SimilarArtistsProvider: the artists
// ListenBrainz lists as similar to the artist with MusicBrainz id mbid, best
// first, at most MaxResults. An entry with no mbid or name, or the artist
// itself, is skipped; an artist ListenBrainz knows nothing of answers an
// empty list.
func (c *Client) SimilarArtists(ctx context.Context, mbid string) ([]metadata.SimilarRef, error) {
	ctx, span := tracing.Start(ctx, "listenbrainz.SimilarArtists")
	defer span.End()
	mbid = strings.ToLower(strings.TrimSpace(mbid))
	if mbid == "" {
		return nil, metadata.ErrNotFound
	}
	q := url.Values{"artist_mbids": {mbid}, "algorithm": {Algorithm}}
	var raw []similarEntry
	if err := c.h.GetJSON(ctx, c.base+"/similar-artists/json?"+q.Encode(), nil, &raw); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	out := make([]metadata.SimilarRef, 0, min(len(raw), MaxResults))
	for _, e := range raw {
		id := strings.ToLower(strings.TrimSpace(e.MBID))
		name := strings.TrimSpace(e.Name)
		if id == "" || name == "" || id == mbid {
			continue
		}
		out = append(out, metadata.SimilarRef{Title: name, IDs: metadata.ExternalIDs{metadata.KeyMBArtist: id}})
		if len(out) == MaxResults {
			break
		}
	}
	return out, nil
}
