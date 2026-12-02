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

// Package plexitems tells a Plex deployment what Plex holds of an item
// that no metadata agent can set: the client of cluster-plex's
// PUT /api/v1/items (its 2026-12-02 pushed-item-extras design; ADR-0027).
//
// An item document is the metadata document clustarr's provider answers
// for the item, cut down to what finds its Plex rows -- ratingKey, type,
// the guids a row may carry -- and extended with what PMS takes from no
// provider: today the two ratings Plex sorts by, which PMS leaves NULL
// whatever a custom provider answers and sets back to NULL at every
// metadata refresh of the item. The receiver keeps what it is told and
// puts it back after each refresh, so a push is needed only when an item
// changes.
//
// The caller owns pacing. Every response is read through a cap.
package plexitems

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// Path is the route's path on the receiver's API.
const Path = "/api/v1/items"

// The item types the route takes.
const (
	TypeMovie = "movie"
	TypeShow  = "show"
)

// maxResponseBytes caps what is read of an answer: the answer is a few
// counts, and an error's text.
const maxResponseBytes = 64 << 10

// DefaultTimeout bounds one request when the caller's http.Client sets
// none: a whole library is one request the receiver stores and applies.
const DefaultTimeout = 2 * time.Minute

// The errors a push ends in, beside the caller's context's.
var (
	// ErrUnauthorized is a token the receiver does not accept (401).
	ErrUnauthorized = errors.New("plexitems: the receiver refused the token")
	// ErrRejected is a request the receiver stored nothing of (400, 413):
	// sending it again changes nothing. The error carries the receiver's
	// reason, which names the item.
	ErrRejected = errors.New("plexitems: the receiver rejected the request")
	// ErrUnavailable is a receiver that did not answer, or answered that
	// it could not store (5xx): the same request may succeed later.
	ErrUnavailable = errors.New("plexitems: the receiver is unavailable")
)

// Rating is a rating field of an item document, in tenths of a point out
// of ten: not told (the zero value, left out of the document, so the
// receiver keeps what it holds), told as none (null), or told.
type Rating struct {
	Told   bool
	Tenths int
}

// Rated is a rating told as tenths of a point, none when that is not
// positive.
func Rated(tenths int) Rating { return Rating{Told: true, Tenths: max(tenths, 0)} }

// IsZero reports a rating that was not told, which the document omits.
func (r Rating) IsZero() bool { return !r.Told }

// MarshalJSON writes a told rating as points to one decimal, none as null.
func (r Rating) MarshalJSON() ([]byte, error) {
	if r.Tenths <= 0 {
		return []byte("null"), nil
	}
	return []byte(strconv.Itoa(r.Tenths/10) + "." + strconv.Itoa(r.Tenths%10)), nil
}

// Item is one movie's or show's document.
type Item struct {
	// RatingKey is the provider's key for the item: its UID.
	RatingKey string `json:"ratingKey"`
	// Type is TypeMovie or TypeShow.
	Type string `json:"type"`
	// GUIDs are the guids a Plex row of the item may carry, the one the
	// provider answers first.
	GUIDs []string `json:"guids"`
	// Rating is the critics' rating and AudienceRating the audience's.
	Rating         Rating `json:"rating,omitzero"`
	AudienceRating Rating `json:"audienceRating,omitzero"`
}

// Result is the receiver's answer to a write.
type Result struct {
	Source string `json:"source"`
	// Previous is the source's revision before the write and Revision the
	// one after. A Previous other than the Revision the caller was last
	// answered means the receiver's store is not what the caller left: it
	// tells everything again.
	Previous int64 `json:"previous"`
	Revision int64 `json:"revision"`
	// Stored, Unchanged and Deleted count the items of the request;
	// Applied the rows of Plex the write changed.
	Stored    int   `json:"stored"`
	Unchanged int   `json:"unchanged"`
	Deleted   int   `json:"deleted"`
	Applied   int64 `json:"applied"`
	// ApplyError is why a stored write could not be applied at once; the
	// receiver applies it later on its own.
	ApplyError string `json:"applyError,omitempty"`
}

// Client pushes item documents to one receiver under one source.
type Client struct {
	// BaseURL is the receiver's API, without the path.
	BaseURL string
	// Source names this pusher's set at the receiver ([a-z0-9-], at most
	// 63): a replace forgets only its own items.
	Source string
	// Token answers the Plex token the receiver checks; it is asked before
	// every request, so a rotated token is picked up.
	Token func(ctx context.Context) (string, error)
	// HTTP is the client; nil is one with DefaultTimeout.
	HTTP *http.Client
}

type document struct {
	Items  []Item   `json:"items"`
	Delete []string `json:"delete,omitempty"`
}

// Put tells the receiver items and has it forget the ratingKeys in forget.
// With replace it also forgets every item of the source the request does
// not carry: the full re-sync.
func (c *Client) Put(ctx context.Context, items []Item, forget []string, replace bool) (Result, error) {
	ctx, span := tracing.Start(ctx, "plexitems.Put")
	defer span.End()
	var res Result
	if items == nil {
		items = []Item{}
	}
	body, err := json.Marshal(document{Items: items, Delete: forget})
	if err != nil {
		return res, err
	}
	token, err := c.Token(ctx)
	if err != nil {
		return res, fmt.Errorf("%w: the Plex token: %w", ErrUnavailable, err)
	}
	q := url.Values{"source": {c.Source}}
	if replace {
		q.Set("replace", "true")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, strings.TrimRight(c.BaseURL, "/")+Path+"?"+q.Encode(), bytes.NewReader(body))
	if err != nil {
		return res, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Plex-Token", token)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: DefaultTimeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return res, fmt.Errorf("%w: read the answer: %w", ErrUnavailable, err)
	}
	said := strings.TrimSpace(string(answer))
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return res, ErrUnauthorized
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge:
		return res, fmt.Errorf("%w: %s", ErrRejected, said)
	default:
		return res, fmt.Errorf("%w: %s: %s", ErrUnavailable, resp.Status, said)
	}
	if err := json.Unmarshal(answer, &res); err != nil {
		return res, fmt.Errorf("%w: the answer is not the route's: %w", ErrUnavailable, err)
	}
	return res, nil
}
