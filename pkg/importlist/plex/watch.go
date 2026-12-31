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

package plex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/redact"
)

const (
	// rosterEvery is how long a Watch goes on with the Home's members as it
	// last read them: a member made or removed is seen within it.
	rosterEvery = time.Hour
	// maxHeadBytes caps the answer to a look, which is one title's key and
	// the list's length: about 200 bytes.
	maxHeadBytes = 64 << 10
)

// errTokenRefused is a token Discover no longer takes.
var errTokenRefused = errors.New("importlist/plex: Discover refused the token")

// Watch tells whether the watchlists a Plex list reads have changed, without
// reading them. Plex announces a change to a watchlist nowhere a server or a
// third party can listen (2026-12-31: not on the media server's event
// stream, not in its database), so it is asked, as cheaply as it allows: the
// newest title's key and the list's length, with the validator of the last
// answer, which an unchanged watchlist answers 304 with no body.
//
// It keeps, in memory alone, a token for each managed member it looks as,
// and asks plex.tv for one again only when Discover refuses it. It is not
// safe for concurrent use.
type Watch struct {
	cfg      importlist.PlexConfig
	token    string
	clientID string
	tv       *sharing.TV
	opts     options
	now      func() time.Time

	readAt   time.Time
	accounts []*account
}

// account is one watchlist a Watch looks at. A member is nil for the list's
// own account.
type account struct {
	member *sharing.HomeMember
	token  string
	etag   string
	head   string
}

// NewWatch returns a Watch of the watchlists a list of cfg reads on token:
// the token's own, or with cfg.Managed those of the Home's members a Home of
// the same cfg reads. clientID is the own list's, HomeClientID when empty.
func NewWatch(cfg importlist.PlexConfig, token, clientID string, opts ...Option) *Watch {
	o := options{baseURL: defaultBaseURL, client: http.DefaultClient}
	for _, apply := range opts {
		apply(&o)
	}
	if cfg.Managed || clientID == "" {
		clientID = HomeClientID
	}
	return &Watch{
		cfg: cfg, token: token, clientID: clientID, opts: o, now: time.Now,
		tv: &sharing.TV{
			BaseURL:  o.tvBaseURL,
			Token:    func(context.Context) (string, error) { return token, nil },
			ClientID: HomeClientID,
			HTTP:     o.client,
		},
	}
}

// Look asks after every watchlist and returns a digest of what they answered
// and whose they are: the same digest means none has changed. A watchlist
// that could not be asked after is an error and no digest.
func (w *Watch) Look(ctx context.Context) (string, error) {
	ctx, span := tracing.Start(ctx, "importlist.plex.watch.look")
	defer span.End()
	digest, err := w.look(ctx)
	if err != nil {
		tracing.RecordError(span, err)
	}
	return digest, err
}

func (w *Watch) look(ctx context.Context) (string, error) {
	if err := w.readAccounts(ctx); err != nil {
		return "", err
	}
	sum := sha256.New()
	for _, a := range w.accounts {
		if err := w.lookAt(ctx, a); err != nil {
			return "", err
		}
		who := ""
		if a.member != nil {
			who = a.member.UUID + " " + a.member.Title
		}
		_, _ = fmt.Fprintf(sum, "%q %s\n", who, a.head)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// readAccounts settles whose watchlists are looked at, keeping the token and
// the last answer of every member the Home still has.
func (w *Watch) readAccounts(ctx context.Context) error {
	if !w.cfg.Managed {
		if w.accounts == nil {
			w.accounts = []*account{{token: w.token}}
		}
		return nil
	}
	if !w.readAt.IsZero() && w.now().Sub(w.readAt) < rosterEvery {
		return nil
	}
	home, err := w.tv.Home(ctx)
	if err != nil {
		return fmt.Errorf("importlist/plex: read the Plex Home: %w", err)
	}
	members, err := Members(home, w.cfg.Members, w.cfg.PINs)
	if err != nil {
		return err
	}
	held := map[string]*account{}
	for _, a := range w.accounts {
		held[a.member.UUID] = a
	}
	accounts := make([]*account, 0, len(members))
	for _, m := range members {
		a := held[m.UUID]
		if a == nil {
			a = &account{}
		}
		a.member = &m
		accounts = append(accounts, a)
	}
	w.accounts, w.readAt = accounts, w.now()
	return nil
}

// lookAt refreshes a's head. A member's kept token that Discover refuses is
// asked for again, once.
func (w *Watch) lookAt(ctx context.Context, a *account) error {
	if a.member == nil {
		return w.head(ctx, a)
	}
	if a.token != "" {
		err := w.head(ctx, a)
		if !errors.Is(err, errTokenRefused) {
			return w.named(a, err)
		}
		a.token = ""
	}
	token, err := switchTo(ctx, w.tv, *a.member, w.cfg.PINs)
	if err != nil {
		return err
	}
	a.token = token
	return w.named(a, w.head(ctx, a))
}

func (w *Watch) named(a *account, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("importlist/plex: the watchlist of the Plex Home's member %q: %w", a.member.Title, err)
}

// head asks for a's newest title and its watchlist's length, both kinds
// together. The token goes in a header: nothing here has it in an address.
func (w *Watch) head(ctx context.Context, a *account) error {
	q := url.Values{
		"X-Plex-Container-Start": {"0"},
		"X-Plex-Container-Size":  {"1"},
		"sort":                   {"watchlistedAt:desc"},
		"includeFields":          {"ratingKey"},
		"excludeElements":        {"Image"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimSuffix(w.opts.baseURL, "/")+"/library/sections/watchlist/all?"+q.Encode(), nil)
	if err != nil {
		return redact.Err(err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Token", a.token)
	req.Header.Set("X-Plex-Client-Identifier", w.clientID)
	if a.etag != "" {
		req.Header.Set("If-None-Match", a.etag)
	}
	resp, err := w.opts.client.Do(req)
	if err != nil {
		return redact.Err(err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNotModified:
		if a.etag == "" {
			return errors.New("importlist/plex: Discover answered 304 to a request with no validator")
		}
		return nil
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w (status %d)", errTokenRefused, resp.StatusCode)
	default:
		return fmt.Errorf("importlist/plex: unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHeadBytes+1))
	if err != nil {
		return fmt.Errorf("importlist/plex: read the watchlist's head: %w", redact.Err(err))
	}
	if len(body) > maxHeadBytes {
		return errors.New("importlist/plex: the watchlist's head is larger than the cap")
	}
	sum := sha256.Sum256(body)
	a.head, a.etag = hex.EncodeToString(sum[:]), resp.Header.Get("ETag")
	return nil
}
