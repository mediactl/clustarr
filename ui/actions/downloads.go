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

package actions

import (
	"context"
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// What a person asks of a download (ADR-0019 §6.10) is asked of the data
// service (clustarr.v1.DownloadService, ADR-0028), which writes the
// annotation the grab lifecycle reads on the item that owns the download
// and keeps the standing lists consistent itself: an action here names the
// download and says what is wanted, and holds no client of the cluster.

// download names a download: the item it belongs to, by the kind its
// route names, and its id there.
func download(kind, owner, entryID string) *pb.DownloadRef {
	return &pb.DownloadRef{OwnerKind: MediaKind(kind), Owner: owner, Download: entryID}
}

// downloads is the download service, or ErrNoWriter with none configured.
func (a *Actions) downloads() (pb.DownloadServiceClient, error) {
	if a == nil || a.data.Downloads == nil {
		return nil, ErrNoWriter
	}
	return a.data.Downloads, nil
}

// PauseDownload pauses a download's transfer, or lets it run again.
func (a *Actions) PauseDownload(ctx context.Context, kind, owner, entryID string, paused bool) error {
	ctx, span := tracing.Start(ctx, "ui.actions.PauseDownload")
	defer span.End()
	c, err := a.downloads()
	if err == nil {
		_, err = c.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: download(kind, owner, entryID), Paused: paused})
		err = dataErr(err)
	}
	tracing.RecordError(span, err)
	return err
}

// SetDownloadPriority sets a download's place in its engine's queue:
// "high", "normal" or "low".
func (a *Actions) SetDownloadPriority(ctx context.Context, kind, owner, entryID, priority string) error {
	ctx, span := tracing.Start(ctx, "ui.actions.SetDownloadPriority")
	defer span.End()
	c, err := a.downloads()
	if err == nil {
		p, ok := pb.DownloadPriority_value["DOWNLOAD_PRIORITY_"+strings.ToUpper(priority)]
		if !ok || p == 0 {
			err = fmt.Errorf("%w: priority wants high, normal or low, got %q", ErrInvalid, priority)
		} else {
			_, err = c.SetDownloadPriority(ctx, &pb.SetDownloadPriorityRequest{Download: download(kind, owner, entryID), Priority: pb.DownloadPriority(p)})
			err = dataErr(err)
		}
	}
	tracing.RecordError(span, err)
	return err
}

// RemoveDownload removes a download, with its data and onto the blocklist
// when asked.
func (a *Actions) RemoveDownload(ctx context.Context, kind, owner, entryID string, data, blocklist bool) error {
	ctx, span := tracing.Start(ctx, "ui.actions.RemoveDownload")
	defer span.End()
	c, err := a.downloads()
	if err == nil {
		_, err = c.RemoveDownload(ctx, &pb.RemoveDownloadRequest{Download: download(kind, owner, entryID), DeleteData: data, Blocklist: blocklist})
		err = dataErr(err)
	}
	tracing.RecordError(span, err)
	return err
}

// ResumeDownload lets a download held for its health go on.
func (a *Actions) ResumeDownload(ctx context.Context, kind, owner, entryID string) error {
	ctx, span := tracing.Start(ctx, "ui.actions.ResumeDownload")
	defer span.End()
	c, err := a.downloads()
	if err == nil {
		_, err = c.ResumeDownload(ctx, &pb.ResumeDownloadRequest{Download: download(kind, owner, entryID)})
		err = dataErr(err)
	}
	tracing.RecordError(span, err)
	return err
}

// RetryImport has a completed download imported again: as the item
// targetKind and target name when they do, and past the checks that
// refused it when override.
func (a *Actions) RetryImport(ctx context.Context, kind, owner, entryID, targetKind, target string, override bool) error {
	ctx, span := tracing.Start(ctx, "ui.actions.RetryImport")
	defer span.End()
	c, err := a.downloads()
	if err == nil {
		req := &pb.ImportDownloadRequest{Download: download(kind, owner, entryID), Target: target, Override: override}
		if targetKind != "" || target != "" {
			if req.TargetKind = MediaKind(targetKind); req.TargetKind == pb.MediaKind_MEDIA_KIND_UNSPECIFIED {
				err = fmt.Errorf("%w: an import target wants a kind of item and a name", ErrInvalid)
			}
		}
		if err == nil {
			_, err = c.ImportDownload(ctx, req)
			err = dataErr(err)
		}
	}
	tracing.RecordError(span, err)
	return err
}

// UnblockRelease takes a release off the blocklist of the item kind and
// owner name, or of every item when global: release is its info hash, or
// "<indexer>/<guid>".
func (a *Actions) UnblockRelease(ctx context.Context, kind, owner, release string, global bool) error {
	ctx, span := tracing.Start(ctx, "ui.actions.UnblockRelease")
	defer span.End()
	c, err := a.downloads()
	if err == nil {
		req := &pb.UnblockReleaseRequest{OwnerKind: MediaKind(kind), Owner: owner, Global: global}
		if indexer, guid, ok := strings.Cut(release, "/"); ok {
			req.Indexer, req.Guid = indexer, guid
		} else {
			req.InfoHash = release
		}
		_, err = c.UnblockRelease(ctx, req)
		err = dataErr(err)
	}
	tracing.RecordError(span, err)
	return err
}
