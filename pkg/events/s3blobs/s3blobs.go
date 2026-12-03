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

// Package s3blobs is events.BlobStore over S3 (ADR-0029): the chart's
// SeaweedFS, or any S3 a deployment points CLUSTARR_S3_ENDPOINT at. One
// bucket per object store, named after it, path-style.
package s3blobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/mediactl/clustarr/pkg/events"
)

// The environment a process reads its S3 from (Config.FromEnv): the chart
// sets them on every process that binds an object store, the keys from the
// SeaweedFS chart's generated Secret.
const (
	// EnvEndpoint is the S3 endpoint's URL, its scheme http or https:
	// "http://clustarr-seaweedfs-s3.clustarr-system.svc:8333".
	EnvEndpoint = "CLUSTARR_S3_ENDPOINT"
	// EnvAccessKeyID and EnvSecretAccessKey are the credentials; both
	// empty is anonymous access.
	EnvAccessKeyID     = "CLUSTARR_S3_ACCESS_KEY_ID"
	EnvSecretAccessKey = "CLUSTARR_S3_SECRET_ACCESS_KEY"
	// EnvRegion is the region requests are signed for; DefaultRegion when
	// empty.
	EnvRegion = "CLUSTARR_S3_REGION"
	// EnvPublicURL is the base the artwork bucket is served under by the
	// store's public route, read by the manager alone (ADR-0029 as amended
	// 2026-12-02): "https://art.example.org" serves
	// https://art.example.org/clustarr-artwork/<key>. Unset puts no URL in
	// status, and readers ask the ui's /art.
	EnvPublicURL = "CLUSTARR_S3_PUBLIC_URL"
)

// DefaultRegion is the region a request is signed for when none is set:
// SeaweedFS accepts any, and it is AWS's default.
const DefaultRegion = "us-east-1"

// ImmutableCacheControl is every blob's Cache-Control.
const ImmutableCacheControl = "public, max-age=31536000, immutable"

// partSize is the part of a multipart upload, and the most a Put holds in
// memory: a blob shorter than it is one PUT of known length.
const partSize = 8 << 20

// Config is where the blobs are.
type Config struct {
	Endpoint        string
	AccessKeyID     string
	SecretAccessKey string
	Region          string
}

// FromEnv reads Config from the environment; ok is false when
// CLUSTARR_S3_ENDPOINT is unset, a process with no object storage.
func FromEnv() (cfg Config, ok bool) { return ConfigFrom(os.Getenv) }

// ConfigFrom is FromEnv over getenv, a process's injected environment.
func ConfigFrom(getenv func(string) string) (cfg Config, ok bool) {
	cfg = Config{
		Endpoint:        getenv(EnvEndpoint),
		AccessKeyID:     getenv(EnvAccessKeyID),
		SecretAccessKey: getenv(EnvSecretAccessKey),
		Region:          getenv(EnvRegion),
	}
	return cfg, cfg.Endpoint != ""
}

// Store is an events.BlobStore over one S3 endpoint.
type Store struct {
	client *minio.Client
}

var _ events.BlobStore = (*Store)(nil)

// New is a Store for cfg. It dials nothing: the first request does.
func New(cfg Config) (*Store, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("s3blobs: %s %q: %w", EnvEndpoint, cfg.Endpoint, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("s3blobs: %s %q: want http(s)://host[:port]", EnvEndpoint, cfg.Endpoint)
	}
	if (cfg.AccessKeyID == "") != (cfg.SecretAccessKey == "") {
		return nil, fmt.Errorf("s3blobs: %s and %s are set together or not at all", EnvAccessKeyID, EnvSecretAccessKey)
	}
	region := cfg.Region
	if region == "" {
		region = DefaultRegion
	}
	client, err := minio.New(u.Host, &minio.Options{
		// No keys is anonymous access (credentials.Static).
		Creds:        credentials.NewStaticV4(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
		Secure:       u.Scheme == "https",
		Region:       region,
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, fmt.Errorf("s3blobs: client for %s: %w", cfg.Endpoint, err)
	}
	return &Store{client: client}, nil
}

// FromEnvironment is New(ConfigFrom(getenv)); ok is false, with no error,
// when no endpoint is set.
func FromEnvironment(getenv func(string) string) (store *Store, ok bool, err error) {
	cfg, ok := ConfigFrom(getenv)
	if !ok {
		return nil, false, nil
	}
	s, err := New(cfg)
	return s, err == nil, err
}

// code is err's S3 error code, "" for an error that is not an S3 answer.
func code(err error) string {
	return minio.ToErrorResponse(err).Code
}

func mapError(op, bucket, key string, err error) error {
	switch code(err) {
	case "NoSuchKey":
		return fmt.Errorf("s3blobs: %s %s/%s: %w", op, bucket, key, events.ErrObjectNotFound)
	case "NoSuchBucket":
		return fmt.Errorf("s3blobs: %s %s: %w", op, bucket, events.ErrBucketNotFound)
	}
	if key == "" {
		return fmt.Errorf("s3blobs: %s %s: %w", op, bucket, err)
	}
	return fmt.Errorf("s3blobs: %s %s/%s: %w", op, bucket, key, err)
}

// EnsureBucket creates bucket when it does not exist.
func (s *Store) EnsureBucket(ctx context.Context, bucket string) error {
	ok, err := s.client.BucketExists(ctx, bucket)
	if err != nil {
		return mapError("look up bucket", bucket, "", err)
	}
	if ok {
		return nil
	}
	err = s.client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{})
	if err != nil && code(err) != "BucketAlreadyOwnedByYou" && code(err) != "BucketAlreadyExists" {
		return mapError("create bucket", bucket, "", err)
	}
	return nil
}

// PutBlob writes key. A blob of unknown length shorter than partSize is
// read into memory and sent as one PUT; a longer one is a multipart upload
// of partSize parts.
func (s *Store) PutBlob(ctx context.Context, bucket, key string, r io.Reader, size int64, contentType string) error {
	// UNSIGNED-PAYLOAD: a body that is not part of the signature goes as
	// plain bytes, where a signed one over http is aws-chunked; the reader
	// checks the digest of what it reads (pkg/events/objects).
	opts := minio.PutObjectOptions{
		ContentType: contentType, PartSize: partSize, DisableContentSha256: true,
		// A blob is written once under a key no other bytes ever take (a
		// random one, or an artwork rendition's size and digest): whatever
		// keeps it may keep it for good. The artwork bucket's public route
		// serves it with this.
		CacheControl: ImmutableCacheControl,
	}
	if size < 0 {
		var head bytes.Buffer
		n, err := io.Copy(&head, io.LimitReader(r, partSize))
		if err != nil {
			return fmt.Errorf("s3blobs: put %s/%s: read the blob: %w", bucket, key, err)
		}
		if n < partSize {
			r, size = &head, n
		} else {
			r = io.MultiReader(&head, r)
		}
	}
	if _, err := s.client.PutObject(ctx, bucket, key, r, size, opts); err != nil {
		return mapError("put", bucket, key, err)
	}
	return nil
}

// GetBlob opens key. The first request is made here, so a missing blob is
// ErrObjectNotFound now and not at the first read.
func (s *Store) GetBlob(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	obj, err := s.client.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, mapError("get", bucket, key, err)
	}
	if _, err := obj.Stat(); err != nil {
		_ = obj.Close()
		return nil, mapError("get", bucket, key, err)
	}
	return &object{obj: obj, bucket: bucket, key: key}, nil
}

// object names a failed read by its S3 code.
type object struct {
	obj         *minio.Object
	bucket, key string
}

func (o *object) Read(p []byte) (int, error) {
	n, err := o.obj.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, mapError("read", o.bucket, o.key, err)
	}
	return n, err //nolint:wrapcheck // io.EOF passes through bare
}

func (o *object) Close() error { return o.obj.Close() } //nolint:wrapcheck // a close

// DeleteBlob removes key; S3 answers a missing key with success.
func (s *Store) DeleteBlob(ctx context.Context, bucket, key string) error {
	if err := s.client.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{}); err != nil && code(err) != "NoSuchKey" {
		return mapError("delete", bucket, key, err)
	}
	return nil
}

// ListBlobs calls fn with every blob of bucket, in key order.
func (s *Store) ListBlobs(ctx context.Context, bucket string, fn func(events.BlobInfo) error) error {
	lctx, cancel := context.WithCancel(ctx)
	defer cancel() // stops the listing's goroutine when fn stops early
	for o := range s.client.ListObjects(lctx, bucket, minio.ListObjectsOptions{Recursive: true}) {
		if o.Err != nil {
			return mapError("list", bucket, "", o.Err)
		}
		if err := fn(events.BlobInfo{Key: o.Key, Size: o.Size, ModTime: o.LastModified}); err != nil {
			return err
		}
	}
	return ctx.Err() //nolint:wrapcheck // the caller's own context
}
