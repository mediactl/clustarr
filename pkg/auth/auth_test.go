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

package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

func TestRoleAllows(t *testing.T) {
	for _, tc := range []struct {
		r, want Role
		ok      bool
	}{
		{RoleAdmin, RoleAdmin, true},
		{RoleAdmin, RoleReader, true},
		{RoleReader, RoleReader, true},
		{RoleReader, RoleAdmin, false},
		{"", RoleReader, false},
		{"", RoleAdmin, false},
		{"", "", false},
	} {
		require.Equal(t, tc.ok, tc.r.Allows(tc.want), "%q allows %q", tc.r, tc.want)
	}
}

func TestNewCodecShortKey(t *testing.T) {
	_, err := NewCodec(make([]byte, 31))
	require.ErrorIs(t, err, ErrShortKey)
	_, err = NewCodec(make([]byte, 32))
	require.NoError(t, err)
}

func TestSignVerify(t *testing.T) {
	c, _ := NewCodec(testKey)
	now := time.Unix(1_800_000_000, 0)
	tok := c.Sign("pin", []byte("hello"), now.Add(time.Hour))
	require.True(t, strings.HasPrefix(tok, "v1."))

	got, err := c.Verify("pin", tok, now)
	require.NoError(t, err)
	require.Equal(t, "hello", string(got))

	_, err = c.Verify("session", tok, now)
	require.ErrorIs(t, err, ErrInvalid, "purpose binding")

	_, err = c.Verify("pin", tok, now.Add(time.Hour))
	require.ErrorIs(t, err, ErrExpired)

	other, _ := NewCodec([]byte("ffffffffffffffffffffffffffffffff"))
	_, err = other.Verify("pin", tok, now)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestVerifyTamperedAndMalformed(t *testing.T) {
	c, _ := NewCodec(testKey)
	now := time.Unix(1_800_000_000, 0)
	tok := c.Sign("pin", []byte("hello"), now.Add(time.Hour))
	parts := strings.Split(tok, ".")

	forged := c.Sign("pin", []byte("HELLO"), now.Add(time.Hour))
	longer := c.Sign("pin", []byte("hello"), now.Add(48*time.Hour))
	for name, bad := range map[string]string{
		"payload swapped": parts[0] + "." + strings.Split(forged, ".")[1] + "." + parts[2] + "." + parts[3],
		"expiry swapped":  parts[0] + "." + parts[1] + "." + strings.Split(longer, ".")[2] + "." + parts[3],
		"empty":           "",
		"three parts":     strings.Join(parts[:3], "."),
		"five parts":      tok + ".x",
		"version":         "v2." + strings.Join(parts[1:], "."),
		"bad base64":      parts[0] + ".!!." + parts[2] + "." + parts[3],
		"bad mac":         parts[0] + "." + parts[1] + "." + parts[2] + ".AAAA",
	} {
		_, err := c.Verify("pin", bad, now)
		require.ErrorIs(t, err, ErrInvalid, name)
	}
}

func TestSession(t *testing.T) {
	c, _ := NewCodec(testKey)
	issued := time.Unix(1_800_000_000, 0).UTC()
	s := Session{AccountID: 42, Username: "ann", Role: RoleReader, Issued: issued, Checked: issued}
	tok := c.EncodeSession(s, SessionTTL)

	got, err := c.DecodeSession(tok, issued.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, s.AccountID, got.AccountID)
	require.Equal(t, s.Username, got.Username)
	require.Equal(t, s.Role, got.Role)
	require.True(t, s.Issued.Equal(got.Issued))

	_, err = c.DecodeSession(tok, issued.Add(SessionTTL))
	require.ErrorIs(t, err, ErrExpired)

	pin := c.Sign("pin", []byte(`{"a":1,"r":"admin"}`), issued.Add(time.Hour))
	_, err = c.DecodeSession(pin, issued)
	require.ErrorIs(t, err, ErrInvalid, "a pin token is no session")

	notJSON := c.Sign("session", []byte("nope"), issued.Add(time.Hour))
	_, err = c.DecodeSession(notJSON, issued)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestStale(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := Session{Checked: now.Add(-RecheckEvery)}
	require.True(t, s.Stale(now, RecheckEvery))
	require.False(t, s.Stale(now.Add(-time.Second), RecheckEvery))
}

func TestAppPassword(t *testing.T) {
	p := AppPassword(testKey, 42, 0)
	require.Regexp(t, `^[a-z2-7]{4}(-[a-z2-7]{4}){5}$`, p)
	require.Equal(t, p, AppPassword(testKey, 42, 0), "deterministic")
	require.NotEqual(t, p, AppPassword(testKey, 42, 1))
	require.NotEqual(t, p, AppPassword(testKey, 43, 0))
	require.NotEqual(t, p, AppPassword([]byte("ffffffffffffffffffffffffffffffff"), 42, 0))

	plain := strings.ReplaceAll(p, "-", "")
	for name, given := range map[string]string{
		"dashed": p, "plain": plain, "upper": strings.ToUpper(p),
		"spaced": strings.ReplaceAll(p, "-", " "),
	} {
		require.True(t, CheckAppPassword(testKey, 42, 0, given), name)
	}
	require.False(t, CheckAppPassword(testKey, 42, 1, p), "generation")
	require.False(t, CheckAppPassword(testKey, 43, 0, p), "account")
	require.False(t, CheckAppPassword(testKey, 42, 0, ""))
	require.False(t, CheckAppPassword(testKey, 42, 0, plain[:23]))
}
