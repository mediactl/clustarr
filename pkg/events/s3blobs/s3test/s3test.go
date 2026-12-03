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

// Package s3test runs an in-memory S3 (gofakes3) for a test's lifetime:
// pkg/events/s3blobs's own tests, and a test that starts a process which
// requires CLUSTARR_S3_ENDPOINT. The real thing, SeaweedFS, is proven on
// kind (test/e2e); gofakes3 speaks the same protocol.
package s3test

import (
	"net/http/httptest"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/mediactl/clustarr/pkg/events/s3blobs"
)

// Server starts an in-memory S3 that lives as long as t, and returns the
// Config that reaches it.
func Server(t testing.TB) s3blobs.Config {
	t.Helper()
	srv := httptest.NewServer(gofakes3.New(s3mem.New()).Server())
	t.Cleanup(srv.Close)
	return s3blobs.Config{Endpoint: srv.URL, AccessKeyID: "clustarr-test", SecretAccessKey: "clustarr-test-secret"}
}

// Setenv starts Server and sets the CLUSTARR_S3_* environment to reach it,
// for the test's lifetime (t.Setenv: the test cannot be parallel).
func Setenv(t *testing.T) s3blobs.Config {
	t.Helper()
	cfg := Server(t)
	t.Setenv(s3blobs.EnvEndpoint, cfg.Endpoint)
	t.Setenv(s3blobs.EnvAccessKeyID, cfg.AccessKeyID)
	t.Setenv(s3blobs.EnvSecretAccessKey, cfg.SecretAccessKey)
	return cfg
}
