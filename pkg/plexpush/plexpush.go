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

// Package plexpush posts the library to a Plex deployment: the client of
// cluster-plex's /api/v1/library routes and the documents they take (its
// 2026-12-02 pushed-library design; ADR-0027). clustarr owns the files
// and decides the guids, so it says what Plex should hold; cluster-plex
// reads nothing of clustarr's.
//
// A file's document is everything Plex's rows for it are written from:
// where it is, its tracks, its markers, the subtitle files beside it, and
// the chain of items it is on (the movie, or the show, the season and the
// episode), each with the guid the provider answers for it. The receiver
// keeps no copy: each row it writes is stamped with the file's id and the
// document's version, and a sync compares those stamps with what clustarr
// holds.
//
// The caller owns pacing. Every response is read through a cap.
package plexpush

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// Prefix is the routes' path on the receiver's API.
const Prefix = "/api/v1/library/"

// The item types the documents spell.
const (
	TypeMovie   = "movie"
	TypeShow    = "show"
	TypeSeason  = "season"
	TypeEpisode = "episode"
)

// The identifiers of clustarr's two video metadata providers: the scheme of
// the guid PMS stores for an item it matched through one, until the item's
// Plex id is known. ui/plex serves the providers under them.
const (
	MoviesIdentifier = "tv.plex.agents.custom.clustarr.movies"
	TVIdentifier     = "tv.plex.agents.custom.clustarr.tv"
)

// maxResponseBytes caps what is read of an answer: a sync of a large
// library answers every id it needs.
const maxResponseBytes = 16 << 20

// DefaultTimeout bounds one request when the caller's http.Client sets
// none: a sync is answered after the receiver removed what no file names.
const DefaultTimeout = 5 * time.Minute

// The errors a post ends in, beside the caller's context's.
var (
	// ErrUnauthorized is a token the receiver does not accept (401).
	ErrUnauthorized = errors.New("plexpush: the receiver refused the token")
	// ErrRejected is a document the receiver applied nothing of and never
	// will as it is (400, 413, 422): an invalid document, or a file no
	// library of Plex's covers. The error carries the receiver's reason.
	ErrRejected = errors.New("plexpush: the receiver rejected the request")
	// ErrNotTaken is a receiver that takes no pushed library as it is
	// configured, or a sync it refused as removing too much (409).
	ErrNotTaken = errors.New("plexpush: the receiver did not take the request")
	// ErrUnavailable is a receiver that did not answer, or could not do the
	// work now (5xx): the same request may succeed later.
	ErrUnavailable = errors.New("plexpush: the receiver is unavailable")
	// ErrNotDryRun is an answer to a dry-run request that does not say it
	// was one: a receiver that does not know the flag may have applied the
	// request. The caller stops.
	ErrNotDryRun = errors.New("plexpush: the receiver's answer to a dry run does not say it was one")
	// ErrToken is a Plex token that could not be had; it is also
	// ErrUnavailable.
	ErrToken = errors.New("plexpush: the Plex token could not be read")
	// ErrDryRunDelete is a delete asked of a dry-run client: a delete has
	// no dry run, so none is sent.
	ErrDryRunDelete = errors.New("plexpush: a dry-run client sends no delete")
)

// StatusError is the error of a request the receiver answered with a status
// other than 200. It wraps the sentinel the status maps to, so errors.Is
// still tells the kind; errors.As tells the status.
type StatusError struct {
	// Status is the HTTP status code.
	Status int
	err    error
}

func (e *StatusError) Error() string { return e.err.Error() }
func (e *StatusError) Unwrap() error { return e.err }

// File is one media file's document.
type File struct {
	// Version is the digest of the rest of the document ([File.Stamp]).
	Version string `json:"version"`
	// Path is the file's path as clustarr holds it; the receiver maps it.
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
	// ProbeHash names the probe: the receiver replaces a row's streams only
	// when it moves.
	ProbeHash string              `json:"probeHash,omitempty"`
	MediaInfo *commonv1.MediaInfo `json:"mediaInfo,omitempty"`
	Markers   *Markers            `json:"markers,omitempty"`
	Sidecars  []catalogv1.Sidecar `json:"sidecars,omitempty"`
	// Items are the items the file is on: the one it is filed under first,
	// then each other episode a file holding several is on.
	Items []FileItem `json:"items"`
}

// Markers are a file's skip segments, cut down from the MediaFile's
// status.markers to what Plex's rows are written from: the rest of it
// (when it was fetched, what was asked) moves without the markers moving,
// and would give the document a new version for nothing.
type Markers struct {
	Result   catalogv1.MarkersResult   `json:"result,omitempty"`
	Segments []catalogv1.MarkerSegment `json:"segments,omitempty"`
	Analysis *MarkersAnalysis          `json:"analysis,omitempty"`
}

// MarkersAnalysis is the result of clustarr's own detection.
type MarkersAnalysis struct {
	Result string `json:"result,omitempty"`
}

// FileItem is one item a file is on.
type FileItem struct {
	// Key is "" for the first item and the Episode's name for each other.
	Key              string `json:"key,omitempty"`
	OriginalLanguage string `json:"originalLanguage,omitempty"`
	// Chain is the item's rows top down.
	Chain []Node `json:"chain"`
}

// Node is one row of a chain.
type Node struct {
	Type string `json:"type"`
	// ID is clustarr's own id for the item: a Movie's, Series' or Episode's
	// UID, a season's "<series uid>-s<NN>".
	ID string `json:"id"`
	// GUID is the guid the provider answers for the item; PriorGUID the
	// other form a Plex row of it may still carry.
	GUID      string `json:"guid"`
	PriorGUID string `json:"priorGuid,omitempty"`
	Edition   string `json:"edition,omitempty"`
	Title     string `json:"title"`
	Year      int32  `json:"year,omitempty"`
	Index     int32  `json:"index,omitempty"`
	// AddedAt is when clustarr first held the item.
	AddedAt time.Time `json:"addedAt,omitzero"`
	Labels  []string  `json:"labels,omitempty"`
}

// Stamp sets f's Version to the digest of the rest of it and returns f. Two
// documents with one version are the same document, so the receiver leaves
// a row stamped with it alone.
func (f File) Stamp() File {
	f.Version = ""
	b, _ := json.Marshal(f)
	sum := sha256.Sum256(b)
	f.Version = hex.EncodeToString(sum[:12])
	return f
}

// Keys are the keys of the items f is on beside the first.
func (f File) Keys() []string {
	var out []string
	for _, it := range f.Items {
		if it.Key != "" {
			out = append(out, it.Key)
		}
	}
	return out
}

// Rating is a rating in tenths of a point out of ten, written as points to
// one decimal; none is null.
type Rating int

// MarshalJSON writes the rating as the receiver reads it.
func (r Rating) MarshalJSON() ([]byte, error) {
	if r <= 0 {
		return []byte("null"), nil
	}
	return []byte(strconv.Itoa(int(r)/10) + "." + strconv.Itoa(int(r)%10)), nil
}

// Item is what Plex holds of an item apart from its files.
type Item struct {
	Type string `json:"type"`
	// GUIDs are the guids a Plex row of the item may carry, the one the
	// provider answers first.
	GUIDs []string `json:"guids"`
	// Rating and AudienceRating are a movie's or a show's two sortable
	// ratings; nil leaves Plex's as they are. A document that tells one
	// tells both.
	Rating         *Rating `json:"rating,omitempty"`
	AudienceRating *Rating `json:"audienceRating,omitempty"`
	// Refresh says what the provider answers for the item changed.
	Refresh bool `json:"refresh,omitempty"`
}

// SyncFile is one file of the library as a sync lists it.
type SyncFile struct {
	ID string `json:"id"`
	// Version is the version of the document clustarr would post; "" for a
	// file it cannot describe yet, whose rows the receiver keeps.
	Version string   `json:"version"`
	Keys    []string `json:"keys,omitempty"`
}

// FileResult is the receiver's answer to a posted file.
type FileResult struct {
	Section string `json:"section"`
	Applied int    `json:"applied"`
	Removed int    `json:"removed"`
	// SyncWanted is the receiver asking for a sync; every answer carries it.
	SyncWanted bool `json:"syncWanted"`
	// DryRun is true in the answer to a dry run, whose Plan is what the
	// receiver would do: an object whose fields are the receiver's to
	// define, so it is kept as it came.
	DryRun bool            `json:"dryRun,omitempty"`
	Plan   json.RawMessage `json:"plan,omitempty"`
}

// ItemsResult is the receiver's answer to posted items.
type ItemsResult struct {
	RatingRows int64 `json:"ratingRows"`
	Refreshes  int   `json:"refreshes"`
	SyncWanted bool  `json:"syncWanted"`
	// DryRun is true in the answer to a dry run, which changed nothing.
	DryRun bool `json:"dryRun,omitempty"`
	// Changes are a dry run's rows (at most 50). Only the ratings are read:
	// the receiver's rows carry titles, which are never decoded.
	Changes []ItemChange `json:"changes,omitempty"`
}

// ItemChange is a dry run's row for one item: how its ratings would move.
// A rating is a JSON number or null; "" is absent.
type ItemChange struct {
	Rating         RatingMove `json:"rating"`
	AudienceRating RatingMove `json:"audienceRating"`
}

// RatingMove is a rating's from and to, each a JSON number or null.
type RatingMove struct {
	From json.RawMessage `json:"from"`
	To   json.RawMessage `json:"to"`
}

// Erased is a rating that is a value now and null after.
func (m RatingMove) Erased() bool { return isValue(m.From) && !isValue(m.To) }

// Set is a rating that is null now and a value after.
func (m RatingMove) Set() bool { return !isValue(m.From) && isValue(m.To) }

func isValue(r json.RawMessage) bool { return len(r) > 0 && string(r) != "null" }

// SyncResult is the receiver's answer to a sync.
type SyncResult struct {
	// Needed are the ids of the files to post.
	Needed  []string `json:"needed"`
	Deleted int      `json:"deleted"`
	Current int      `json:"current"`
	// SyncWanted is false after a sync that worked.
	SyncWanted bool `json:"syncWanted"`
	// DryRun is true in the answer to a dry run, which removed nothing:
	// Deleted is the count it would remove, and WouldDelete the first ids
	// of them (up to 50).
	DryRun      bool     `json:"dryRun,omitempty"`
	WouldDelete []string `json:"wouldDelete,omitempty"`
}

// Client posts to one receiver.
type Client struct {
	// BaseURL is the receiver's API, without the path.
	BaseURL string
	// Token answers the Plex token the receiver checks; it is asked before
	// every request, so a rotated token is picked up.
	Token func(ctx context.Context) (string, error)
	// HTTP is the client; nil is one with DefaultTimeout.
	HTTP *http.Client
	// DryRun makes every request a dry run (?dryRun=true): the receiver
	// answers what it would do and does none of it. An answer that does not
	// say it was one is ErrNotDryRun, and DeleteFile is refused.
	DryRun bool
}

// PutFile posts a file's document under its id.
func (c *Client) PutFile(ctx context.Context, id string, f File) (FileResult, error) {
	var out FileResult
	if err := c.do(ctx, "plexpush.PutFile", http.MethodPut, "files/"+url.PathEscape(id)+c.query(false), f, &out); err != nil {
		return out, err
	}
	if c.DryRun && !(out.DryRun && hasPlan(out.Plan)) {
		return out, ErrNotDryRun
	}
	return out, nil
}

// DeleteFile says the file is gone.
func (c *Client) DeleteFile(ctx context.Context, id string) (removed int, syncWanted bool, err error) {
	if c.DryRun {
		return 0, false, ErrDryRunDelete
	}
	var out struct {
		Removed    int  `json:"removed"`
		SyncWanted bool `json:"syncWanted"`
	}
	err = c.do(ctx, "plexpush.DeleteFile", http.MethodDelete, "files/"+url.PathEscape(id), nil, &out)
	return out.Removed, out.SyncWanted, err
}

// PutItems posts items' ratings and refreshes.
func (c *Client) PutItems(ctx context.Context, items []Item) (ItemsResult, error) {
	var out ItemsResult
	if items == nil {
		items = []Item{}
	}
	if err := c.do(ctx, "plexpush.PutItems", http.MethodPut, "items"+c.query(false), map[string]any{"items": items}, &out); err != nil {
		return out, err
	}
	if c.DryRun && !out.DryRun {
		return out, ErrNotDryRun
	}
	return out, nil
}

// Sync posts the whole library by id and version, and answers what the
// receiver needs posted. force lets it remove more than half of its rows,
// which it otherwise refuses with ErrNotTaken.
func (c *Client) Sync(ctx context.Context, files []SyncFile, force bool) (SyncResult, error) {
	var out SyncResult
	if files == nil {
		files = []SyncFile{}
	}
	if err := c.do(ctx, "plexpush.Sync", http.MethodPost, "sync"+c.query(force), map[string]any{"files": files}, &out); err != nil {
		return out, err
	}
	if c.DryRun && !out.DryRun {
		return out, ErrNotDryRun
	}
	return out, nil
}

// query is the route's query string: force, and dryRun on a dry-run client.
func (c *Client) query(force bool) string {
	var q []string
	if force {
		q = append(q, "force=true")
	}
	if c.DryRun {
		q = append(q, "dryRun=true")
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + strings.Join(q, "&")
}

// hasPlan reports a dry run's plan that is a JSON object.
func hasPlan(plan json.RawMessage) bool {
	return len(plan) > 0 && plan[0] == '{'
}

func (c *Client) do(ctx context.Context, span, method, p string, in, out any) error {
	return c.doAt(ctx, span, method, Prefix+p, in, out)
}

// doAt is do on a path of the receiver's API, from its root.
func (c *Client) doAt(ctx context.Context, span, method, p string, in, out any) error {
	ctx, sp := tracing.Start(ctx, span)
	defer sp.End()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	token, err := c.Token(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w: %w", ErrUnavailable, ErrToken, err)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+p, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Plex-Token", token)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: DefaultTimeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("%w: read the answer: %w", ErrUnavailable, err)
	}
	said := strings.TrimSpace(string(answer))
	if len(said) > 512 {
		said = said[:512]
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return &StatusError{resp.StatusCode, ErrUnauthorized}
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return &StatusError{resp.StatusCode, fmt.Errorf("%w: %s", ErrRejected, said)}
	case http.StatusConflict:
		return &StatusError{resp.StatusCode, fmt.Errorf("%w: %s", ErrNotTaken, said)}
	default:
		return &StatusError{resp.StatusCode, fmt.Errorf("%w: %s: %s", ErrUnavailable, resp.Status, said)}
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("%w: the answer is not the route's: %w", ErrUnavailable, err)
	}
	return nil
}
