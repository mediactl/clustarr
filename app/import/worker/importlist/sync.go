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

package importlist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	pkgimportlist "github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

// snapshot fetches every kind il.Spec.Kinds names and returns the listed
// set (ADR-0019 §7.6). A kind whose fetch failed is left out of Kinds, with
// its error joined into Error, so the controller never reads a failed fetch
// as "everything fell off the list"; a kind the provider cannot yield is
// left out silently, since the controller refuses it from the spec itself
// (R-10). A Trakt token Trakt refuses sets NeedsToken.
//
// The agent does no diffing, dedupe, exclusion or library lookup: those are
// the controller's (P72-P81). It only resolves the id each movie and series
// is keyed on (P77's resolution, through the metadata gateway), since that
// is provider I/O.
func (w *Worker) snapshot(ctx context.Context, il *catalogv1alpha1.ImportList) schema.ListSnapshot {
	ctx, span := tracing.Start(ctx, "importlist.Worker.snapshot")
	defer span.End()

	snap := schema.ListSnapshot{
		List: schema.ItemRef{Kind: "ImportList", Ref: schema.Ref{
			Namespace: il.Namespace, Name: il.Name, UID: string(il.UID),
		}},
	}
	tokens := ReadOnlyTokens{Reader: importliststate.NewTokenReader(w.reader(), il)}
	opts := ProviderOptions{
		HTTPClient: w.HTTPClient, TraktBaseURL: w.TraktBaseURL, PlexBaseURL: w.PlexBaseURL, PlexTVBaseURL: w.PlexTVBaseURL,
		PlexTokens:        &w.plexTokens,
		LetterboxdLimiter: w.LetterboxdLimiter,
	}
	if w.Bus != nil {
		opts.LetterboxdStore = kvFilms{kv: w.Bus.KV(events.BucketImportList), key: importliststate.LetterboxdFilmsKey(string(il.UID))}
		opts.LLM = w.llmOptions()
		opts.Wants = wants.Store{KV: w.Bus.KV(events.BucketRecommendWants)}.All
	}
	var errs []error
	for _, k := range il.Spec.Kinds {
		kind := commonv1.MediaKind(k)
		if !importliststate.CanYield(il.Spec, kind) {
			continue
		}
		ks, needsToken, err := w.snapshotKind(ctx, il, kind, tokens, opts)
		if needsToken {
			snap.NeedsToken = true
		}
		if err != nil {
			tracing.RecordError(span, err)
			errs = append(errs, fmt.Errorf("%s: %w", k, err))
			continue
		}
		snap.Kinds = append(snap.Kinds, ks)
	}
	if len(errs) > 0 {
		snap.Error = errors.Join(errs...).Error()
	}
	// Seconds, in UTC: status.lastSyncAt, which the controller compares a
	// snapshot's SyncedAt against, round-trips at that precision.
	snap.SyncedAt = w.now().UTC().Truncate(time.Second)
	return snap
}

// snapshotKind fetches one kind and resolves its items' ids. needsToken is
// true when Trakt refused the list's token.
func (w *Worker) snapshotKind(
	ctx context.Context, il *catalogv1alpha1.ImportList, kind commonv1.MediaKind,
	tokens pkgimportlist.TokenStore, opts ProviderOptions,
) (ks schema.ListKindSnapshot, needsToken bool, err error) {
	log := logging.FromContext(ctx).With("kind", kind)
	provider, err := BuildProvider(ctx, w.reader(), il, kind, tokens, opts)
	if err != nil {
		return schema.ListKindSnapshot{}, false, fmt.Errorf("build provider: %w", err)
	}
	fetched, err := provider.Fetch(ctx)
	if err != nil {
		if il.Spec.Trakt != nil && tokenRefused(err) {
			return schema.ListKindSnapshot{}, true, fmt.Errorf("trakt refused the list's token: %w", err)
		}
		return schema.ListKindSnapshot{}, false, fmt.Errorf("fetch: %w", err)
	}

	ks = schema.ListKindSnapshot{Kind: string(kind), Fetched: int32(len(fetched)), Items: make([]schema.ListedItem, 0, len(fetched))}
	type resolution struct {
		id  int64
		err error
	}
	resolved := map[string]resolution{}
	// A list whose libraries sort its series asks the gateway whether each
	// is anime, the classification's own rule on the document the catalog
	// will read; once per series a sync, and not at all while the list
	// only records what it lists.
	sorts := kind == commonv1.MediaKindSeries && importliststate.SortsSeries(il.Spec) &&
		(il.Spec.AutomaticAdd == nil || *il.Spec.AutomaticAdd)
	sorted := map[int64]*bool{}
	for _, item := range fetched {
		li := schema.ListedItem{
			IDs: map[string]string(importliststate.ToMetadataExternalIDs(item.ExternalIDs)), Title: item.Title, Year: item.Year,
			RequestedBy: item.RequestedBy,
		}
		if len(li.IDs) == 0 {
			li.IDs = nil
		}
		if kind == commonv1.MediaKindMovie || kind == commonv1.MediaKindSeries {
			r, ok := resolved[item.Key()]
			if !ok {
				r.id, r.err = w.resolveRequiredID(ctx, kind, item.ExternalIDs)
				resolved[item.Key()] = r
				if r.err != nil {
					log.Warn("importlist: could not resolve the id this kind requires",
						"title", item.Title, "err", r.err)
				}
			}
			if r.err != nil {
				li.Unresolved = true
			} else {
				li.ResolvedID = r.id
			}
		}
		if sorts && li.ResolvedID > 0 {
			anime, ok := sorted[li.ResolvedID]
			if !ok {
				a, err := w.seriesIsAnime(ctx, li.ResolvedID)
				if err != nil {
					log.WarnContext(ctx, "importlist: could not sort a series into the list's libraries; it waits for the next sync",
						"title", item.Title, "err", err)
				} else {
					anime = &a
				}
				sorted[li.ResolvedID] = anime
			}
			li.Anime = anime
		}
		ks.Items = append(ks.Items, li)
	}
	return ks, false, nil
}

// resolveRequiredID returns the external id kind's spec identifies items
// by: TMDB for movie, TVDB for series. If ids already carries it, no RPC is
// made. Otherwise it asks the metadata gateway's resolve verb to fill the
// gap from whatever ids ARE present, the same rpc.catalog.metadata.resolve
// call app/import/worker/rescan.resolveIMDb makes.
func (w *Worker) resolveRequiredID(
	ctx context.Context, kind commonv1.MediaKind, ids pkgimportlist.ExternalIDs,
) (int64, error) {
	key := metadataKeyFor(kind)
	if direct := directID(ids, kind); direct != "" {
		id, err := strconv.ParseInt(direct, 10, 64)
		if err != nil || id <= 0 {
			return 0, fmt.Errorf("the list's %s id %q is not a number", key, direct)
		}
		return id, nil
	}
	if w.Bus == nil {
		return 0, fmt.Errorf("no bus to resolve a %s id with", key)
	}
	timeout := w.MetadataTimeout
	if timeout <= 0 {
		timeout = defaultMetadataTimeout
	}
	rpcCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req := schema.MetadataRequest{Kind: kind, IDs: ToMetadataExternalIDs(ids)}
	var resp schema.MetadataResponse
	if err := w.Bus.Request(rpcCtx, events.RPCMetadataResolve, req, &resp); err != nil {
		// An idempotent resolve: every class fails this sync, which the
		// list's own schedule and the consumer's backoff run again; the
		// error names the class (ADR-0020 §4).
		return 0, fmt.Errorf("resolve %s id: %w", key, events.DescribeRequestError(events.RPCMetadataResolve, err))
	}
	if resp.Error != "" {
		return 0, fmt.Errorf("resolve %s id: %s", key, resp.Error)
	}
	raw := resp.IDs[key]
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("gateway returned no usable %s id (got %q)", key, raw)
	}
	return id, nil
}

// seriesIsAnime asks the metadata gateway's lookup verb for the series
// tvdbID names and reports whether its genres name it anime
// (metadata.SeriesIsAnime), the rule the catalog's classification applies
// to the same document once the series exists.
func (w *Worker) seriesIsAnime(ctx context.Context, tvdbID int64) (bool, error) {
	if w.Bus == nil {
		return false, errors.New("no bus to look the series up with")
	}
	timeout := w.MetadataTimeout
	if timeout <= 0 {
		timeout = defaultMetadataTimeout
	}
	rpcCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req := schema.MetadataRequest{Kind: commonv1.MediaKindSeries, IDs: map[string]string{"tvdb": strconv.FormatInt(tvdbID, 10)}}
	var resp schema.MetadataResponse
	if err := w.Bus.Request(rpcCtx, events.RPCMetadataLookup, req, &resp); err != nil {
		return false, fmt.Errorf("look up series %d: %w", tvdbID, events.DescribeRequestError(events.RPCMetadataLookup, err))
	}
	if resp.Error != "" {
		return false, fmt.Errorf("look up series %d: %s", tvdbID, resp.Error)
	}
	var doc struct {
		Genres []string `json:"genres"`
	}
	if err := json.Unmarshal(resp.Result, &doc); err != nil {
		return false, fmt.Errorf("decode series %d: %w", tvdbID, err)
	}
	return metadata.SeriesIsAnime(doc.Genres), nil
}

func metadataKeyFor(kind commonv1.MediaKind) string {
	if kind == commonv1.MediaKindSeries {
		return "tvdb"
	}
	return "tmdb"
}

func directID(ids pkgimportlist.ExternalIDs, kind commonv1.MediaKind) string {
	if kind == commonv1.MediaKindSeries {
		return ids.TVDB
	}
	return ids.TMDB
}
