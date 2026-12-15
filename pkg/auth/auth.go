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

// Package auth is who someone is and what they may do in the web UI and the
// OPDS feeds (docs/superpowers/specs/2026-12-15-plex-sign-in-and-opds-design.md,
// section 2): roles, signed tokens for the session and PIN cookies, and the
// app passwords OPDS readers send over HTTP Basic. It keeps nothing: a token
// carries its own payload and an app password is derived from a key.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Cookie names, lifetimes and the recheck period.
const (
	SessionCookie = "clustarr_session"
	PINCookie     = "clustarr_pin"
	SessionTTL    = 30 * 24 * time.Hour
	RecheckEvery  = 15 * time.Minute
)

// Role is what an account may do.
type Role string

// The roles.
const (
	RoleAdmin  Role = "admin"
	RoleReader Role = "reader"
)

// Allows reports whether r may do what want asks: an admin may do both, a
// reader only reads, the empty role nothing.
func (r Role) Allows(want Role) bool {
	switch r {
	case RoleAdmin:
		return want == RoleAdmin || want == RoleReader
	case RoleReader:
		return want == RoleReader
	}
	return false
}

// Errors of Verify and DecodeSession.
var (
	ErrShortKey = errors.New("auth: key is shorter than 32 bytes")
	ErrInvalid  = errors.New("auth: invalid token")
	ErrExpired  = errors.New("auth: token expired")
)

const (
	tokenVersion = "v1"
	minKey       = 32
	purposeSess  = "session"
)

var b64 = base64.RawURLEncoding

// Codec signs and verifies tokens with one key.
type Codec struct{ key []byte }

// NewCodec returns a Codec for key, which must be at least 32 bytes.
func NewCodec(key []byte) (*Codec, error) {
	if len(key) < minKey {
		return nil, ErrShortKey
	}
	return &Codec{key: append([]byte(nil), key...)}, nil
}

func (c *Codec) mac(purpose string, payload []byte, expires string) []byte {
	m := hmac.New(sha256.New, c.key)
	m.Write([]byte(purpose))
	m.Write([]byte{0})
	m.Write(payload)
	m.Write([]byte{0})
	m.Write([]byte(expires))
	return m.Sum(nil)
}

// Sign returns a token for payload that Verify accepts for the same purpose
// until expires.
func (c *Codec) Sign(purpose string, payload []byte, expires time.Time) string {
	exp := strconv.FormatInt(expires.Unix(), 10)
	return tokenVersion + "." + b64.EncodeToString(payload) + "." +
		b64.EncodeToString([]byte(exp)) + "." + b64.EncodeToString(c.mac(purpose, payload, exp))
}

// Verify returns the payload of a token signed for purpose. A token that is
// malformed, tampered with or signed for another purpose is ErrInvalid; one
// past its expiry is ErrExpired.
func (c *Codec) Verify(purpose, token string, now time.Time) ([]byte, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 4 || parts[0] != tokenVersion {
		return nil, ErrInvalid
	}
	payload, err := b64.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalid
	}
	expRaw, err := b64.DecodeString(parts[2])
	if err != nil {
		return nil, ErrInvalid
	}
	given, err := b64.DecodeString(parts[3])
	if err != nil {
		return nil, ErrInvalid
	}
	exp := string(expRaw)
	secs, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || strconv.FormatInt(secs, 10) != exp {
		return nil, ErrInvalid
	}
	if !hmac.Equal(given, c.mac(purpose, payload, exp)) {
		return nil, ErrInvalid
	}
	if !now.Before(time.Unix(secs, 0)) {
		return nil, ErrExpired
	}
	return payload, nil
}

// Session is what the session cookie holds.
type Session struct {
	AccountID int64     `json:"a"`
	Username  string    `json:"u"`
	Role      Role      `json:"r"`
	Issued    time.Time `json:"i"`
	Checked   time.Time `json:"c"`
}

// Stale reports whether the role was last checked every or longer ago.
func (s Session) Stale(now time.Time, every time.Duration) bool {
	return now.Sub(s.Checked) >= every
}

// EncodeSession signs s to expire ttl after it was issued.
func (c *Codec) EncodeSession(s Session, ttl time.Duration) string {
	b, _ := json.Marshal(s) // a Session always marshals
	return c.Sign(purposeSess, b, s.Issued.Add(ttl))
}

// DecodeSession reads a session token.
func (c *Codec) DecodeSession(token string, now time.Time) (Session, error) {
	b, err := c.Verify(purposeSess, token, now)
	if err != nil {
		return Session{}, err
	}
	var s Session
	if err := json.Unmarshal(b, &s); err != nil {
		return Session{}, ErrInvalid
	}
	return s, nil
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// appPassword is the undashed, lowercase form.
func appPassword(key []byte, accountID, generation int64) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("opds"))
	m.Write([]byte{0})
	m.Write([]byte(strconv.FormatInt(accountID, 10)))
	m.Write([]byte{0})
	m.Write([]byte(strconv.FormatInt(generation, 10)))
	return strings.ToLower(b32.EncodeToString(m.Sum(nil)[:15]))
}

// AppPassword is the app password of an account at a generation, as six
// groups of four characters.
func AppPassword(key []byte, accountID, generation int64) string {
	p := appPassword(key, accountID, generation)
	groups := make([]string, 0, 6)
	for i := 0; i < len(p); i += 4 {
		groups = append(groups, p[i:i+4])
	}
	return strings.Join(groups, "-")
}

// CheckAppPassword reports whether given is the account's app password at
// that generation, ignoring dashes, spaces and case.
func CheckAppPassword(key []byte, accountID, generation int64, given string) bool {
	norm := strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(given))
	return hmac.Equal([]byte(norm), []byte(appPassword(key, accountID, generation)))
}
