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

package tunerconfig

import (
	"bytes"
	"context"
	"errors"
	"fmt"
)

// The keys of an account's Secret (the IPTVProvider API's
// CredentialsKeyUsername and CredentialsKeyPassword).
const (
	KeyUsername = "username"
	KeyPassword = "password"
)

// ErrSecretNotFound is a SecretGetter's answer for a Secret that does not
// exist.
var ErrSecretNotFound = errors.New("tunerconfig: the Secret does not exist")

// SecretGetter reads one Secret's data by name. A Secret that does not
// exist is ErrSecretNotFound.
type SecretGetter func(ctx context.Context, namespace, name string) (map[string][]byte, error)

// ReadCredentials reads the Secrets refs names. An account's Secret that is
// missing, unreadable or lacks a key is an error naming it and never a
// value, and no credential is answered: the plan cannot be served. A
// token's Secret is another system's (cluster-plex's), so its absence is
// only that token's error, as the manager's own read has it.
func ReadCredentials(ctx context.Context, get SecretGetter, refs SecretRefs) (Credentials, error) {
	var out Credentials
	if a := refs.Account; a != nil {
		data, err := get(ctx, refs.Namespace, a.Name)
		switch {
		case errors.Is(err, ErrSecretNotFound):
			return Credentials{}, fmt.Errorf("Secret %s/%s does not exist", refs.Namespace, a.Name)
		case err != nil:
			return Credentials{}, fmt.Errorf("Secret %s/%s cannot be read: %w", refs.Namespace, a.Name, err)
		}
		for key, dst := range map[string]*string{KeyUsername: &out.Username, KeyPassword: &out.Password} {
			// kubectl --from-file and a YAML "|" block both end the value in
			// a newline, which no credential carries.
			v := bytes.TrimSpace(data[key])
			if len(v) == 0 {
				return Credentials{}, fmt.Errorf("Secret %s/%s has no key %q", refs.Namespace, a.Name, key)
			}
			*dst = string(v)
		}
	}
	if r := refs.PlexGuide; r != nil {
		out.PlexToken, out.PlexTokenError = readToken(ctx, get, refs.Namespace, *r)
	}
	if r := refs.GuideSources; r != nil {
		out.GuideToken, out.GuideTokenError = readToken(ctx, get, refs.Namespace, *r)
	}
	return out, nil
}

// readToken reads a Plex account token from a Secret key, trimmed; without
// one, message says why, naming the Secret and key and never a value.
func readToken(ctx context.Context, get SecretGetter, namespace string, ref KeyRef) (token, message string) {
	data, err := get(ctx, namespace, ref.Name)
	switch {
	case errors.Is(err, ErrSecretNotFound):
		return "", fmt.Sprintf("the Plex token Secret %s/%s does not exist", namespace, ref.Name)
	case err != nil:
		return "", fmt.Sprintf("the Plex token Secret %s/%s cannot be read: %v", namespace, ref.Name, err)
	}
	if v := bytes.TrimSpace(data[ref.Key]); len(v) > 0 {
		return string(v), ""
	}
	return "", fmt.Sprintf("the Plex token Secret %s/%s has no key %q", namespace, ref.Name, ref.Key)
}
