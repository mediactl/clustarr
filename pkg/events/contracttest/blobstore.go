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

package contracttest

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/mediactl/clustarr/pkg/events"
)

// RunBlobStoreContract proves an events.BlobStore (ADR-0029):
// objects.MemoryBlobs, and s3blobs over an in-memory S3 and, given
// CLUSTARR_S3_TEST_ENDPOINT, a real one (SeaweedFS). newBlobs returns an
// empty store; every test uses a bucket of its own.
func RunBlobStoreContract(t *testing.T, newBlobs func(t *testing.T) events.BlobStore) {
	t.Run("RoundTripsKnownAndUnknownLengths", func(t *testing.T) { testBlobRoundTrip(t, newBlobs(t)) })
	t.Run("MissingIsObjectNotFound", func(t *testing.T) { testBlobMissing(t, newBlobs(t)) })
	t.Run("DeleteOfAMissingBlobIsNoError", func(t *testing.T) { testBlobDeleteMissing(t, newBlobs(t)) })
	t.Run("ListsEveryBlobByKey", func(t *testing.T) { testBlobList(t, newBlobs(t)) })
	t.Run("EnsureBucketIsIdempotent", func(t *testing.T) { testBlobEnsureTwice(t, newBlobs(t)) })
}

func testBlobRoundTrip(t *testing.T, blobs events.BlobStore) {
	ctx := t.Context()
	const b = "clustarr-contract-round"
	if err := blobs.EnsureBucket(ctx, b); err != nil {
		t.Fatalf("EnsureBucket: %v", err)
	}
	small := []byte("a poster")
	large := bytes.Repeat([]byte("0123456789abcdef"), (9<<20)/16) // past one 8 MiB part
	for _, tc := range []struct {
		key  string
		data []byte
		size int64
		r    io.Reader
	}{
		{"movie/u1/poster/original@a", small, int64(len(small)), bytes.NewReader(small)},
		{"movie/u1/poster/original@b", small, -1, io.MultiReader(bytes.NewReader(small))},
		{"nzb/uid/large@c", large, -1, io.MultiReader(bytes.NewReader(large))},
		{"empty@d", nil, 0, bytes.NewReader(nil)},
	} {
		if err := blobs.PutBlob(ctx, b, tc.key, tc.r, tc.size, "image/png"); err != nil {
			t.Fatalf("PutBlob %s: %v", tc.key, err)
		}
		rc, err := blobs.GetBlob(ctx, b, tc.key)
		if err != nil {
			t.Fatalf("GetBlob %s: %v", tc.key, err)
		}
		got, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", tc.key, err)
		}
		if !bytes.Equal(got, tc.data) {
			t.Errorf("%s: read %d bytes, wrote %d", tc.key, len(got), len(tc.data))
		}
	}
}

func testBlobMissing(t *testing.T, blobs events.BlobStore) {
	ctx := t.Context()
	const b = "clustarr-contract-missing"
	if err := blobs.EnsureBucket(ctx, b); err != nil {
		t.Fatalf("EnsureBucket: %v", err)
	}
	if _, err := blobs.GetBlob(ctx, b, "never/written@x"); !errors.Is(err, events.ErrObjectNotFound) {
		t.Errorf("GetBlob of a missing blob = %v, want ErrObjectNotFound", err)
	}
	if err := blobs.PutBlob(ctx, b, "gone@x", strings.NewReader("x"), 1, ""); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if err := blobs.DeleteBlob(ctx, b, "gone@x"); err != nil {
		t.Fatalf("DeleteBlob: %v", err)
	}
	if _, err := blobs.GetBlob(ctx, b, "gone@x"); !errors.Is(err, events.ErrObjectNotFound) {
		t.Errorf("GetBlob of a deleted blob = %v, want ErrObjectNotFound", err)
	}
}

func testBlobDeleteMissing(t *testing.T, blobs events.BlobStore) {
	ctx := t.Context()
	const b = "clustarr-contract-delete"
	if err := blobs.EnsureBucket(ctx, b); err != nil {
		t.Fatalf("EnsureBucket: %v", err)
	}
	if err := blobs.DeleteBlob(ctx, b, "never/written@x"); err != nil {
		t.Errorf("DeleteBlob of a missing blob = %v, want nil", err)
	}
}

func testBlobList(t *testing.T, blobs events.BlobStore) {
	ctx := t.Context()
	const b = "clustarr-contract-list"
	if err := blobs.EnsureBucket(ctx, b); err != nil {
		t.Fatalf("EnsureBucket: %v", err)
	}
	keys := []string{"a@1", "movie/u1/poster/original@2", "movie/u1/poster/overlay@3", "z.start@4"}
	for _, k := range keys {
		if err := blobs.PutBlob(ctx, b, k, strings.NewReader(k), int64(len(k)), ""); err != nil {
			t.Fatalf("PutBlob %s: %v", k, err)
		}
	}
	var got []string
	err := blobs.ListBlobs(ctx, b, func(bi events.BlobInfo) error {
		got = append(got, bi.Key)
		if bi.Size != int64(len(bi.Key)) {
			t.Errorf("%s: size %d, want %d", bi.Key, bi.Size, len(bi.Key))
		}
		if bi.ModTime.IsZero() {
			t.Errorf("%s: no ModTime", bi.Key)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ListBlobs: %v", err)
	}
	if strings.Join(got, ",") != strings.Join(keys, ",") {
		t.Errorf("ListBlobs = %v, want %v (every blob, by key, at any depth)", got, keys)
	}
	stop := errors.New("stop")
	n := 0
	if err := blobs.ListBlobs(ctx, b, func(events.BlobInfo) error { n++; return stop }); !errors.Is(err, stop) || n != 1 {
		t.Errorf("ListBlobs stopped by fn = %v after %d, want fn's error after 1", err, n)
	}
}

func testBlobEnsureTwice(t *testing.T, blobs events.BlobStore) {
	ctx := t.Context()
	for range 2 {
		if err := blobs.EnsureBucket(ctx, "clustarr-contract-twice"); err != nil {
			t.Fatalf("EnsureBucket: %v", err)
		}
	}
}
