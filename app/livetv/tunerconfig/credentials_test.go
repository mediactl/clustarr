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

package tunerconfig_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
)

// secrets is a namespace's Secrets by name; a nil one cannot be read.
type secrets map[string]map[string][]byte

func (s secrets) get(_ context.Context, namespace, name string) (map[string][]byte, error) {
	data, ok := s[namespace+"/"+name]
	switch {
	case !ok:
		return nil, tunerconfig.ErrSecretNotFound
	case data == nil:
		return nil, errors.New("the apiserver is away")
	}
	return data, nil
}

// TestCredentialsAreReadFromTheSecretsAPlanNames: the account's two keys,
// trimmed, and each token; an account's Secret that cannot be used is an
// error naming it and answering no credential, a token's only that token's
// error. No message carries a value.
func TestCredentialsAreReadFromTheSecretsAPlanNames(t *testing.T) {
	all := secrets{
		"media/account":  {"username": []byte("viewer\n"), "password": []byte(" hunter2 ")},
		"media/plex":     {"token": []byte("plex-token\n")},
		"media/half":     {"username": []byte("viewer")},
		"media/unread":   nil,
		"media/no-token": {"other": []byte("x")},
	}
	both := tunerconfig.SecretRefs{
		Namespace: "media", Account: &tunerconfig.KeyRef{Name: "account"},
		PlexGuide: &tunerconfig.KeyRef{Name: "plex", Key: "token"}, GuideSources: &tunerconfig.KeyRef{Name: "plex", Key: "token"},
	}
	cr, err := tunerconfig.ReadCredentials(t.Context(), all.get, both)
	require.NoError(t, err)
	assert.Equal(t, tunerconfig.Credentials{Username: "viewer", Password: "hunter2", PlexToken: "plex-token", GuideToken: "plex-token"}, cr)

	cr, err = tunerconfig.ReadCredentials(t.Context(), all.get, tunerconfig.SecretRefs{Namespace: "media"})
	require.NoError(t, err, "an M3U provider naming no Secret needs none")
	assert.Zero(t, cr)

	for name, tc := range map[string]struct{ secret, says string }{
		"missing":    {"gone", "Secret media/gone does not exist"},
		"unreadable": {"unread", "Secret media/unread cannot be read"},
		"half":       {"half", `Secret media/half has no key "password"`},
	} {
		refs := both
		refs.Account = &tunerconfig.KeyRef{Name: tc.secret}
		cr, err := tunerconfig.ReadCredentials(t.Context(), all.get, refs)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.says, name)
		assert.Zero(t, cr, "%s: a refused account answers no credential", name)
		assert.NotContains(t, err.Error(), "viewer", name)
	}

	for name, tc := range map[string]struct {
		ref  tunerconfig.KeyRef
		says string
	}{
		"missing":    {tunerconfig.KeyRef{Name: "gone", Key: "token"}, "the Plex token Secret media/gone does not exist"},
		"unreadable": {tunerconfig.KeyRef{Name: "unread", Key: "token"}, "the Plex token Secret media/unread cannot be read"},
		"no key":     {tunerconfig.KeyRef{Name: "no-token", Key: "token"}, `the Plex token Secret media/no-token has no key "token"`},
	} {
		refs := both
		refs.PlexGuide = &tc.ref
		cr, err := tunerconfig.ReadCredentials(t.Context(), all.get, refs)
		require.NoError(t, err, "%s: a token's Secret is not the account's", name)
		assert.Empty(t, cr.PlexToken, name)
		assert.Contains(t, cr.PlexTokenError, tc.says, name)
		assert.Equal(t, "hunter2", cr.Password, "%s: the account is still read", name)
		assert.Equal(t, "plex-token", cr.GuideToken, name)
	}
}
