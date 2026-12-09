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

package download

import (
	"context"
	"log/slog"

	"k8s.io/apimachinery/pkg/types"

	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/app/indexer/limits"
	"github.com/mediactl/clustarr/pkg/download/direct/manifest"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// ManifestFor builds the encoded direct manifest
// (pkg/download/direct/manifest) for one release of idx, named by the GUID
// and link the search gave it. An error means the release is not one the
// indexer can name a file for, whoever asks again.
type ManifestFor func(idx *indexv1alpha1.Indexer, guid, rawURL string) ([]byte, error)

// directSource reports an Indexer whose releases are direct downloads: the
// engine fetches the file itself, from the sources a manifest names, and
// the indexer is asked for nothing at the grab.
func directSource(idx *indexv1alpha1.Indexer) bool {
	return idx.Spec.Libgen != nil
}

// manifest answers a grab from a direct-download Indexer. The grab is
// counted on the indexer's ring as any other, so spec.limits.grabLimit
// holds; nothing is kept in the payload store, a manifest being built from
// the request alone.
func (s *Service) manifest(
	ctx context.Context, idx *indexv1alpha1.Indexer, req schema.DownloadRequest, log *slog.Logger,
) (schema.DownloadResponse, string) {
	key := types.NamespacedName{Namespace: idx.Namespace, Name: idx.Name}
	if s.Manifests == nil {
		return fail(nil, "index: indexer %s serves direct downloads and the manifest path is not configured", key),
			resultNotConfigured
	}
	held, allowed := s.reserveGrab(ctx, idx, req.GUID, log)
	if !allowed {
		retryAt := held.RetryAt
		return schema.DownloadResponse{Error: limits.GrabLimitMessage(key.String(), retryAt), RetryAt: &retryAt},
			limits.ResultGrabLimited
	}
	grabbed := false
	defer func() { s.settleGrab(ctx, idx, req.GUID, held, grabbed, log) }()

	b, err := s.Manifests(idx, req.GUID, req.URL)
	if err != nil {
		// The same request builds the same refusal: the release is gone as
		// far as this indexer can serve it.
		resp := fail(nil, "index: %s: %v", key, err)
		resp.Gone = true
		return resp, resultInvalidPayload
	}
	grabbed = true
	log.DebugContext(ctx, "app/indexer/download: direct manifest", "bytes", len(b))
	return schema.DownloadResponse{Bytes: b, ContentType: manifest.ContentType}, resultOK
}
