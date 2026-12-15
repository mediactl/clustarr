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

// Package plex is the plex.tv side of signing someone in by PIN (the
// documented Plex PIN / OAuth flow): create a strong PIN, send the person to
// app.plex.tv to approve it, read the token the PIN then holds, and ask
// plex.tv whose token it is. The token is used for that one call and is never
// logged, stored or put in an error.
package plex

import (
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

// Defaults of a Client's empty fields.
const (
	DefaultBaseURL = "https://plex.tv"
	DefaultAppURL  = "https://app.plex.tv"
)

// maxBody caps every answer.
const maxBody = 1 << 20

var defaultHTTP = &http.Client{Timeout: 30 * time.Second}

// Errors of the calls.
var (
	ErrStatus       = errors.New("plex.tv: unexpected status")
	ErrUnauthorized = errors.New("plex.tv: unauthorized")
	ErrPending      = errors.New("plex.tv: pin not yet approved")
	ErrPINNotFound  = errors.New("plex.tv: pin not found")
)

// Client talks to plex.tv.
type Client struct {
	// BaseURL is plex.tv; empty is DefaultBaseURL.
	BaseURL string
	// AppURL is the page a person approves on; empty is DefaultAppURL.
	AppURL string
	// HTTP is nil for http.DefaultClient.
	HTTP *http.Client
	// ClientID is this install's X-Plex-Client-Identifier.
	ClientID string
	// Product is the X-Plex-Product, and the device name the person sees.
	Product string
}

// PIN is a sign-in PIN plex.tv issued.
type PIN struct {
	ID   int64
	Code string
}

// Account is a plex.tv account.
type Account struct {
	ID                           int64
	UUID, Username, Email, Title string
}

// CreatePIN asks plex.tv for a strong PIN.
func (c *Client) CreatePIN(ctx context.Context) (PIN, error) {
	b, err := c.do(ctx, "createPIN", http.MethodPost, "/api/v2/pins?strong=true", "")
	if err != nil {
		return PIN{}, err
	}
	var out struct {
		ID   int64  `json:"id"`
		Code string `json:"code"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return PIN{}, fmt.Errorf("plex.tv: decode pin: %w", err)
	}
	if out.ID == 0 || out.Code == "" {
		return PIN{}, errors.New("plex.tv: pin answer has no id or code")
	}
	return PIN{ID: out.ID, Code: out.Code}, nil
}

// AuthURL is the page a person approves pin on; plex.tv sends them on to
// forwardURL afterwards.
func (c *Client) AuthURL(pin PIN, forwardURL string) string {
	app := c.AppURL
	if app == "" {
		app = DefaultAppURL
	}
	q := url.Values{}
	q.Set("clientID", c.ClientID)
	q.Set("code", pin.Code)
	q.Set("forwardUrl", forwardURL)
	q.Set("context[device][product]", c.Product)
	return strings.TrimRight(app, "/") + "/auth#?" + q.Encode()
}

// CheckPIN returns the token an approved PIN holds: ErrPending until then,
// ErrPINNotFound once plex.tv has dropped it.
func (c *Client) CheckPIN(ctx context.Context, id int64) (string, error) {
	b, err := c.do(ctx, "checkPIN", http.MethodGet, "/api/v2/pins/"+strconv.FormatInt(id, 10), "")
	if err != nil {
		var se *statusError
		if errors.As(err, &se) && se.status == http.StatusNotFound {
			return "", fmt.Errorf("%w: %w", ErrPINNotFound, err)
		}
		return "", err
	}
	var out struct {
		AuthToken *string `json:"authToken"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", fmt.Errorf("plex.tv: decode pin: %w", err)
	}
	if out.AuthToken == nil || *out.AuthToken == "" {
		return "", ErrPending
	}
	return *out.AuthToken, nil
}

// User returns the account token belongs to; ErrUnauthorized when plex.tv
// refuses the token.
func (c *Client) User(ctx context.Context, token string) (Account, error) {
	b, err := c.do(ctx, "user", http.MethodGet, "/api/v2/user", token)
	if err != nil {
		var se *statusError
		if errors.As(err, &se) && se.status == http.StatusUnauthorized {
			return Account{}, fmt.Errorf("%w: %w", ErrUnauthorized, err)
		}
		return Account{}, err
	}
	var out struct {
		ID       int64  `json:"id"`
		UUID     string `json:"uuid"`
		Username string `json:"username"`
		Email    string `json:"email"`
		Title    string `json:"title"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return Account{}, fmt.Errorf("plex.tv: decode user: %w", err)
	}
	if out.ID == 0 {
		return Account{}, errors.New("plex.tv: user answer has no id")
	}
	return Account{ID: out.ID, UUID: out.UUID, Username: out.Username, Email: out.Email, Title: out.Title}, nil
}

// statusError is a non-2xx answer. It names the status and the call, never
// a token or the body.
type statusError struct {
	op     string
	status int
}

func (e *statusError) Error() string { return fmt.Sprintf("%s: %v: %d", e.op, ErrStatus, e.status) }
func (e *statusError) Unwrap() error { return ErrStatus }

func (c *Client) do(ctx context.Context, op, method, path, token string) (_ []byte, err error) {
	ctx, span := tracing.Start(ctx, "plexauth."+op)
	defer func() {
		if err != nil {
			tracing.RecordError(span, err)
		}
		span.End()
	}()
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return nil, fmt.Errorf("plex.tv %s: %w", op, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Product", c.Product)
	req.Header.Set("X-Plex-Client-Identifier", c.ClientID)
	req.Header.Set("X-Plex-Version", "1")
	if token != "" {
		req.Header.Set("X-Plex-Token", token)
	}
	hc := c.HTTP
	if hc == nil {
		hc = defaultHTTP
	}
	resp, err := hc.Do(req)
	if err != nil {
		// A *url.Error carries the URL, which holds no token (it travels in
		// a header).
		return nil, fmt.Errorf("plex.tv %s: %w", op, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("plex.tv %s: read: %w", op, err)
	}
	if len(b) > maxBody {
		return nil, fmt.Errorf("plex.tv %s: response too large", op)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &statusError{op: "plex.tv " + op, status: resp.StatusCode}
	}
	return b, nil
}
