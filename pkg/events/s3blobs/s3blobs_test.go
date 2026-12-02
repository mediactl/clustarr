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

package s3blobs_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/contracttest"
	"github.com/mediactl/clustarr/pkg/events/objects"
	"github.com/mediactl/clustarr/pkg/events/s3blobs"
	"github.com/mediactl/clustarr/pkg/events/s3blobs/s3test"
)

func TestBlobStoreContractInMemory(t *testing.T) {
	contracttest.RunBlobStoreContract(t, func(*testing.T) events.BlobStore { return objects.NewMemoryBlobs(nil) })
}

func TestBlobStoreContractOverS3(t *testing.T) {
	contracttest.RunBlobStoreContract(t, func(t *testing.T) events.BlobStore {
		s, err := s3blobs.New(s3test.Server(t))
		require.NoError(t, err)
		return s
	})
}

// TestBlobStoreContractOverARealS3 runs the contract against the S3
// CLUSTARR_S3_TEST_ENDPOINT names, with CLUSTARR_S3_TEST_ACCESS_KEY_ID and
// CLUSTARR_S3_TEST_SECRET_ACCESS_KEY: SeaweedFS, as
// `docker run -p 8333:8333 chrislusf/seaweedfs:4.55 server -s3` serves it.
// The kind suite proves it in the chart's own SeaweedFS.
func TestBlobStoreContractOverARealS3(t *testing.T) {
	endpoint := os.Getenv("CLUSTARR_S3_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("CLUSTARR_S3_TEST_ENDPOINT is unset: no real S3 to run against")
	}
	contracttest.RunBlobStoreContract(t, func(t *testing.T) events.BlobStore {
		s, err := s3blobs.New(s3blobs.Config{
			Endpoint:        endpoint,
			AccessKeyID:     os.Getenv("CLUSTARR_S3_TEST_ACCESS_KEY_ID"),
			SecretAccessKey: os.Getenv("CLUSTARR_S3_TEST_SECRET_ACCESS_KEY"),
		})
		require.NoError(t, err)
		return s
	})
}

func TestConfigRefusesAMalformedEndpoint(t *testing.T) {
	for _, e := range []string{"clustarr-seaweedfs-s3:8333", "ftp://host", "http://", "http://host/path"} {
		_, err := s3blobs.New(s3blobs.Config{Endpoint: e})
		require.Error(t, err, e)
	}
	_, err := s3blobs.New(s3blobs.Config{Endpoint: "http://host:8333", AccessKeyID: "only-one"})
	require.ErrorContains(t, err, "together")
	_, err = s3blobs.New(s3blobs.Config{Endpoint: "https://host:8333"})
	require.NoError(t, err)
	_, ok := s3blobs.ConfigFrom(func(string) string { return "" })
	require.False(t, ok, "no endpoint is no object storage")
}
