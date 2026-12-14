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
	"time"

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

// sseKeepaliveEvery is how long a stream may go without a frame before it
// writes a comment line, so a proxy or the phone's radio does not drop an
// idle connection (R4-carried-content-B2-copies (h)). A variable so a test
// can shorten it.
var sseKeepaliveEvery = 25 * time.Second

// keepalive is a stream's idle timer: it fires after sseKeepaliveEvery
// without a frame, and every frame (or comment) written restarts it.
type keepalive struct{ t *time.Timer }

func newKeepalive() keepalive { return keepalive{t: time.NewTimer(sseKeepaliveEvery)} }

// C fires when the stream has been idle for the interval.
func (k keepalive) C() <-chan time.Time { return k.t.C }

// Sent restarts the idle timer: a frame was written.
func (k keepalive) Sent() { k.t.Reset(sseKeepaliveEvery) }

// Stop releases the timer.
func (k keepalive) Stop() { k.t.Stop() }

// Write sends the ": keepalive" comment, which carries no data frame, and
// reports whether the write succeeded.
func (k keepalive) Write(w http.ResponseWriter, f http.Flusher) bool {
	k.Sent()
	if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
		return false
	}
	f.Flush()
	return true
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
	if s.opts.Artwork == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	// Watched before the headers go out, so a change made once the client
	// holds the response is on the channel: until 2026-11-10 the stream
	// subscribed after its first flush, and a Put landing between the two
	// was never relayed. The watch is the stream's own, for its asked keys.
	ctx := r.Context()
	art := s.watchArt(ctx, func(key string) bool { return asked[key] })
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ka := newKeepalive()
	defer ka.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ka.C():
			if !ka.Write(w, flusher) {
				return
			}
		case e := <-art:
			if !writeArtEvent(w, e) {
				return
			}
			flusher.Flush()
			ka.Sent()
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
