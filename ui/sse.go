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

package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// downloadViews joins a page's rows with their transfer telemetry
// (Options.TransferProgress); a row whose read fails or finds nothing
// renders without it.
func (s *Server) downloadViews(ctx context.Context, rows []views.DownloadRow) []views.DownloadView {
	out := make([]views.DownloadView, len(rows))
	for i := range rows {
		out[i].Row = rows[i]
		if s.opts.TransferProgress == nil || rows[i].Entry.GetUid() == "" {
			continue
		}
		switch rows[i].Entry.GetPhase() {
		case pb.DownloadPhase_DOWNLOAD_PHASE_QUEUED, pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING, pb.DownloadPhase_DOWNLOAD_PHASE_PAUSED,
			pb.DownloadPhase_DOWNLOAD_PHASE_SEEDING, pb.DownloadPhase_DOWNLOAD_PHASE_COMPLETED:
		default:
			continue
		}
		pr, ok, err := s.opts.TransferProgress(ctx, rows[i].Entry.GetUid())
		if err != nil {
			logging.FromContext(ctx).Debug("read transfer progress", "entry", rows[i].Entry.GetId(), "err", err)
			continue
		}
		if ok {
			out[i].Progress = &pr
		}
	}
	return out
}

// maxArtEventKeys bounds GET /events/art's key parameters.
const maxArtEventKeys = 16

// handleArtEvents streams the SSE art event for the image keys it is asked
// about -- GET /events/art?key=<kind>/<uid>/<type>, up to maxArtEventKeys,
// each validated as /art validates its path -- for a page with no stream of
// its own (the item page). With no artwork store it answers 204, which tells
// an EventSource not to reconnect.
func (s *Server) handleArtEvents(w http.ResponseWriter, r *http.Request) {
	keys := r.URL.Query()["key"]
	if len(keys) == 0 || len(keys) > maxArtEventKeys {
		http.Error(w, fmt.Sprintf("between 1 and %d key parameters are required", maxArtEventKeys), http.StatusBadRequest)
		return
	}
	asked := make(map[string]bool, len(keys))
	for _, k := range keys {
		if !parseArtKey(k) {
			http.Error(w, "a key is <kind>/<uid>/<type>", http.StatusBadRequest)
			return
		}
		asked[k] = true
	}
	if s.artEvents == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	// Subscribed before the headers go out, so a change made once the
	// client holds the response is on the channel: until 2026-11-10 the
	// stream subscribed after its first flush, and a Put landing between
	// the two was never relayed (TestArtEventsStreamOnlyTheAskedKeys read
	// nothing until its deadline beside a concurrent compile).
	art, unsubscribe := s.artEvents.subscribe()
	defer unsubscribe()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-art:
			if !asked[e.Key] {
				continue
			}
			if !writeArtEvent(w, e) {
				return
			}
			flusher.Flush()
		}
	}
}

// writeArtEvent writes one "art" SSE event, its data one JSON line, and
// reports whether the write succeeded.
func writeArtEvent(w http.ResponseWriter, e artEvent) bool {
	b, err := json.Marshal(e)
	if err != nil {
		return false
	}
	var buf bytes.Buffer
	buf.WriteString("event: art\ndata: ")
	buf.Write(b)
	buf.WriteString("\n\n")
	_, err = w.Write(buf.Bytes())
	return err == nil
}
