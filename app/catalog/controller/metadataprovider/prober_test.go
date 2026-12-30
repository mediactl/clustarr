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

package metadataprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/metadata"
)

func TestTMDBProberSucceeds(t *testing.T) {
	// tmdbProber.Probe calls Movie(ctx, "603", "") -- see prober.go's
	// probeTMDBMovieID comment for why a fixed-id lookup, not a search --
	// so the fake server answers a movie-details shape, not a
	// search-results shape.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 603, "title": "The Matrix"})
	}))
	defer srv.Close()

	p, err := NewProber(
		catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderTMDB, BaseURL: &srv.URL},
		map[string][]byte{"apiKey": []byte("test-key")},
		srv.Client(),
	)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	if _, err := p.Probe(context.Background()); err != nil {
		t.Errorf("Probe: %v", err)
	}
}

func TestTMDBProberMissingAPIKeyFailsFast(t *testing.T) {
	if _, err := NewProber(
		catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderTMDB},
		nil, http.DefaultClient,
	); err == nil {
		t.Error("no apiKey secret data accepted for tmdb")
	}
}

func TestOpenLibraryProberSucceedsWithNoCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"docs": []any{}, "numFound": 0})
	}))
	defer srv.Close()

	p, err := NewProber(
		catalogv1alpha1.MetadataProviderSpec{
			Type:             catalogv1alpha1.MetadataProviderOpenLibrary,
			BaseURL:          &srv.URL,
			ContactUserAgent: "clustarr-test/0.0 (test@example.invalid)",
		},
		nil, srv.Client(),
	)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	if _, err := p.Probe(context.Background()); err != nil {
		t.Errorf("Probe: %v", err)
	}
}

// TestUnimplementedProviderTypeIsExplicit used coverart, one of the eight
// types that had no client until task X6b. Every enum value has one now, so
// the case is pinned with a type the enum does not admit: the path still
// exists for a type added to the enum ahead of its client.
func TestUnimplementedProviderTypeIsExplicit(t *testing.T) {
	_, err := NewProber(catalogv1alpha1.MetadataProviderSpec{Type: "gcd"}, nil, http.DefaultClient)
	if !errors.Is(err, ErrProviderNotImplemented) {
		t.Errorf("err = %v, want ErrProviderNotImplemented", err)
	}
}

// TestEveryEnumTypeHasAProber is the X6b guard at NewProber's own level: no
// value the CRD admits is ErrProviderNotImplemented any more.
func TestEveryEnumTypeHasAProber(t *testing.T) {
	secret := map[string][]byte{"apiKey": []byte("k"), "bearer": []byte("t")}
	for _, typ := range []catalogv1alpha1.MetadataProviderType{
		catalogv1alpha1.MetadataProviderTMDB, catalogv1alpha1.MetadataProviderTVDB,
		catalogv1alpha1.MetadataProviderMusicBrainz, catalogv1alpha1.MetadataProviderCoverArt,
		catalogv1alpha1.MetadataProviderFanart, catalogv1alpha1.MetadataProviderOpenLibrary,
		catalogv1alpha1.MetadataProviderHardcover, catalogv1alpha1.MetadataProviderAudnexus,
		catalogv1alpha1.MetadataProviderComicVine, catalogv1alpha1.MetadataProviderMetron,
		catalogv1alpha1.MetadataProviderMangaDex, catalogv1alpha1.MetadataProviderAniList,
		catalogv1alpha1.MetadataProviderKitsu, catalogv1alpha1.MetadataProviderAnimeLists,
	} {
		spec := catalogv1alpha1.MetadataProviderSpec{Type: typ, ContactUserAgent: "clustarr-test (test@example.com)"}
		if _, err := NewProber(spec, secret, http.DefaultClient); err != nil {
			t.Errorf("NewProber(%s): %v", typ, err)
		}
	}
}

func TestTMDBProberMapsAuthFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 7, "status_message": "Invalid API key"})
	}))
	defer srv.Close()

	p, err := NewProber(
		catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderTMDB, BaseURL: &srv.URL},
		map[string][]byte{"apiKey": []byte("bad-key")},
		srv.Client(),
	)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	// pkg/metadata does not expose an IsAuthError helper (verified with `go
	// doc ./pkg/metadata`), so this asserts against the sentinel directly,
	// the way tmdb.Client.mapError itself returns it (bare, not wrapped).
	if _, err := p.Probe(context.Background()); !errors.Is(err, metadata.ErrAuth) {
		t.Errorf("Probe err = %v, want an error wrapping metadata.ErrAuth", err)
	}
}

func TestTVDBProberSucceeds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"token": "fake-jwt"}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		}
	}))
	defer srv.Close()

	p, err := NewProber(
		catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderTVDB, BaseURL: &srv.URL},
		map[string][]byte{"apiKey": []byte("k"), "pin": []byte("0000")},
		srv.Client(),
	)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	if _, err := p.Probe(context.Background()); err != nil {
		t.Errorf("Probe: %v", err)
	}
}

func TestMusicBrainzProberSucceeds(t *testing.T) {
	// musicbrainzProber.Probe calls Artist(ctx, probeMBArtistID) -- see
	// prober.go's comment for why a fixed-id lookup, not a search -- so the
	// fake server answers a single-artist shape, not a search-results shape.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "a74b1b7f-71a5-4011-9441-d0b5e4122711", "name": "Radiohead",
		})
	}))
	defer srv.Close()

	p, err := NewProber(
		catalogv1alpha1.MetadataProviderSpec{
			Type: catalogv1alpha1.MetadataProviderMusicBrainz, BaseURL: &srv.URL,
			ContactUserAgent: "clustarr-test/0.0 (test@example.invalid)",
		},
		nil, srv.Client(),
	)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	if _, err := p.Probe(context.Background()); err != nil {
		t.Errorf("Probe: %v", err)
	}
}

func TestComicVineProberSucceeds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 1, "results": []any{}})
	}))
	defer srv.Close()

	p, err := NewProber(
		catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderComicVine, BaseURL: &srv.URL},
		map[string][]byte{"apiKey": []byte("k")},
		srv.Client(),
	)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	if _, err := p.Probe(context.Background()); err != nil {
		t.Errorf("Probe: %v", err)
	}
}

func TestAudnexusProberSucceeds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"chapters": []any{}, "runtimeLengthMs": 0})
	}))
	defer srv.Close()

	p, err := NewProber(
		catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderAudnexus, BaseURL: &srv.URL},
		nil, srv.Client(),
	)
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	// B08G9PRS1K (Project Hail Mary, an Audible catalog entry, chosen only
	// for being a stable, syntactically valid ASIN) -- the fake server above
	// answers any path, so the specific value only has to be well-formed.
	if _, err := p.Probe(context.Background()); err != nil {
		t.Errorf("Probe: %v", err)
	}
}

// TestIsAuthErrorMatchesWrappedErrAuth and TestIsRateLimitedMatchesRateLimitedError
// guard the two isAuthError/isRateLimited helpers controller.go uses to map
// a Probe error onto conditions. They live here, in the unexported test
// package, because those helpers are unexported.
func TestIsAuthErrorMatchesWrappedErrAuth(t *testing.T) {
	wrapped := fmt.Errorf("tmdb: %w", metadata.ErrAuth)
	if !isAuthError(wrapped) {
		t.Error("isAuthError did not match a wrapped metadata.ErrAuth")
	}
}

func TestIsRateLimitedMatchesRateLimitedError(t *testing.T) {
	wrapped := fmt.Errorf("tmdb: %w", &metadata.RateLimitedError{Provider: "tmdb", RetryAfter: time.Minute})
	if !isRateLimited(wrapped) {
		t.Error("isRateLimited did not match a wrapped *metadata.RateLimitedError")
	}
}

// A plex provider is probed by a match for The Matrix with its token in
// X-Plex-Token, and refused without secretRef key token.
func TestThePlexProbePingsWithTheToken(t *testing.T) {
	var gotToken, gotGUID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken, gotGUID = r.Header.Get("X-Plex-Token"), r.URL.Query().Get("guid")
		_, _ = w.Write([]byte(`{"MediaContainer":{"size":0,"totalSize":0}}`))
	}))
	defer srv.Close()
	spec := catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderPlex, BaseURL: &srv.URL}
	p, err := NewProber(spec, map[string][]byte{catalogv1alpha1.MetadataSecretKeyToken: []byte("tok")}, srv.Client())
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	if _, err := p.Probe(context.Background()); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if gotToken != "tok" || gotGUID != "tmdb://603" {
		t.Errorf("probe sent token %q guid %q, want tok and tmdb://603", gotToken, gotGUID)
	}
	if _, err := NewProber(spec, map[string][]byte{}, srv.Client()); err == nil {
		t.Error("a plex provider without secretRef key token was accepted")
	}
}

// A mediux provider is probed by MediUX's /config route and takes no
// secret: its API has been anonymous since it moved to api.mediux.io
// (2026-12-30), and a provider that still names the retired API's token
// Secret is probed without it.
func TestTheMediuxProbeTakesNoSecret(t *testing.T) {
	var paths []string
	var authorization string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths, authorization = append(paths, r.URL.Path), r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":{"images":{}}}`))
	}))
	defer srv.Close()
	spec := catalogv1alpha1.MetadataProviderSpec{Type: catalogv1alpha1.MetadataProviderMediux, BaseURL: &srv.URL}
	for name, secret := range map[string]map[string][]byte{
		"no secret":               nil,
		"the retired API's token": {catalogv1alpha1.MetadataSecretKeyToken: []byte("tok")},
	} {
		paths, authorization = nil, ""
		p, err := NewProber(spec, secret, srv.Client())
		if err != nil {
			t.Fatalf("%s: NewProber: %v", name, err)
		}
		if _, err := p.Probe(context.Background()); err != nil {
			t.Fatalf("%s: Probe: %v", name, err)
		}
		if len(paths) != 1 || paths[0] != "/config" || authorization != "" {
			t.Errorf("%s: probe asked %v with authorization %q, want /config alone and none", name, paths, authorization)
		}
	}
}
