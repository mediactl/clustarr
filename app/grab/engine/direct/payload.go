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

package direct

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"time"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/grab/engine"
	"github.com/mediactl/clustarr/pkg/download/direct/manifest"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// DefaultResolveTimeout bounds one payload resolution: the index agent
// answers a manifest from the release's own row, with no request of the
// site's, or one.
const DefaultResolveTimeout = 60 * time.Second

// ErrUnsupportedSource is a grab the direct engine has no payload for: a
// magnet, a .torrent or .nzb address, or an indexer whose answer is not a
// manifest. Only an indexer that serves direct releases can name one.
var ErrUnsupportedSource = errors.New("directengine: download source has no direct payload")

// Resolver turns a grab's source into the manifest [download.Client.Add]
// takes: it asks the release's indexer (events.RPCIndexDownload), which
// answers with the file and its sources.
type Resolver struct {
	// RPC is the bus's request/reply half. A nil RPC fails every
	// resolution at once.
	RPC events.Requester
}

// Resolve returns the encoded manifest for src, a grab in namespace ns.
func (r *Resolver) Resolve(ctx context.Context, ns string, src commonv1.DownloadSource) ([]byte, error) {
	if src.IndexerDownload == nil {
		// Asked again the source would be the same: the release's fault.
		return nil, fmt.Errorf("%w: %w: only an indexer's own release is a direct download", engine.ErrPayloadUnavailable, ErrUnsupportedSource)
	}
	id := *src.IndexerDownload
	if r.RPC == nil {
		return nil, fmt.Errorf("directengine: no RPC requester configured to resolve indexer download %q/%q", id.IndexerRef, id.GUID)
	}
	req := schema.DownloadRequest{
		IndexerRef: schema.Ref{Namespace: ns, Name: id.IndexerRef},
		GUID:       id.GUID,
		URL:        id.URL,
	}
	var resp schema.DownloadResponse
	if err := r.RPC.Request(ctx, events.RPCIndexDownload, req, &resp); err != nil {
		return nil, fmt.Errorf("directengine: %s/%s: %w", id.IndexerRef, id.GUID,
			events.DescribeRequestError(events.RPCIndexDownload, err))
	}
	switch {
	case resp.Error != "" && (resp.Gone || resp.TooLarge):
		return nil, fmt.Errorf("%w: directengine: index: %s", engine.ErrPayloadUnavailable, resp.Error)
	case resp.Error != "" && resp.RetryAt != nil:
		return nil, engine.IndexerDeferred(resp, fmt.Errorf("directengine: index: %s", resp.Error))
	case resp.Error != "":
		// The indexer could not answer this time; asked again it may.
		return nil, fmt.Errorf("directengine: index: %s", resp.Error)
	case len(resp.Bytes) > 0 && isManifest(resp.ContentType):
		b, err := resp.Payload(manifest.MaxBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: directengine: index payload for %s/%s: %w", engine.ErrPayloadUnavailable, id.IndexerRef, id.GUID, err)
		}
		return b, nil
	case len(resp.Bytes) > 0 || resp.MagnetURL != "" || resp.RedirectURL != "":
		// The indexer serves torrents or NZBs: the release was sent to the
		// wrong kind of client, and would be at every asking.
		return nil, fmt.Errorf("%w: %w: indexer %s answered with a payload that is no direct manifest",
			engine.ErrPayloadUnavailable, ErrUnsupportedSource, id.IndexerRef)
	}
	return nil, fmt.Errorf("directengine: index returned an empty response for %s/%s", id.IndexerRef, id.GUID)
}

// isManifest reports the manifest's media type, parameters aside.
func isManifest(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	return err == nil && mt == manifest.ContentType
}
