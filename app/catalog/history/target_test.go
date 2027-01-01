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

package history_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/events/schema/schematest"
	"github.com/mediactl/clustarr/pkg/library"
)

// envelopeFor encodes p and wraps it in an Envelope with key as Clustarr-Key,
// mirroring what a real producer sends (see e.g. app/catalog/worker/grab/
// perform.go's publishGrabbed).
func envelopeFor(t *testing.T, key string, p schema.Payload) *events.Envelope {
	t.Helper()
	schemaName, data, err := schema.Encode(p)
	require.NoError(t, err)
	return &events.Envelope{Schema: schemaName, Key: key, Data: data}
}

func TestResolve_CatalogMediaKinds(t *testing.T) {
	catalogGV := "catalog.clustarr.io/v1alpha1"

	t.Run("ItemEvent prefers its own Ref over the key", func(t *testing.T) {
		env := envelopeFor(t, "wrong-ns/wrong-name", schema.ItemEvent{
			Ref:   schema.Ref{Namespace: "default", Name: "the-matrix"},
			Media: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "the-matrix"},
		})
		got := history.Resolve(env)
		require.True(t, got.KindKnown())
		require.Equal(t, history.Target{
			Namespace: "default", Name: "the-matrix", Kind: "Movie", APIVersion: catalogGV,
		}, got)
	})

	t.Run("ReleaseEvent has no Ref, so namespace comes from the key", func(t *testing.T) {
		env := envelopeFor(t, "default/the-wire", schema.ReleaseEvent{
			Media:  commonv1.MediaRef{Kind: commonv1.MediaKindSeries, Name: "the-wire"},
			Action: events.ActionGrabbed,
		})
		got := history.Resolve(env)
		require.Equal(t, history.Target{
			Namespace: "default", Name: "the-wire", Kind: "Series", APIVersion: catalogGV,
		}, got)
	})

	t.Run("MediaFileEvent resolves the parent catalog item", func(t *testing.T) {
		env := envelopeFor(t, "default/the-wire-s01e01", schema.MediaFileEvent{
			Media:  commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "the-wire-s01e01"},
			Action: "imported",
		})
		got := history.Resolve(env)
		require.Equal(t, "Episode", got.Kind)
		require.Equal(t, "default", got.Namespace)
	})

	t.Run("SearchTask resolves a non-video kind the same way", func(t *testing.T) {
		env := envelopeFor(t, "default/tolkien", schema.SearchTask{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindAuthor, Name: "tolkien"},
			Reason:   schema.SearchReasonMissing,
		})
		got := history.Resolve(env)
		require.Equal(t, history.Target{
			Namespace: "default", Name: "tolkien", Kind: "Author", APIVersion: catalogGV,
		}, got)
	})

	t.Run("MetadataTask", func(t *testing.T) {
		env := envelopeFor(t, "default/watchmen", schema.MetadataTask{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindComic, Name: "watchmen"},
		})
		got := history.Resolve(env)
		require.Equal(t, "Comic", got.Kind)
	})

	t.Run("ArtworkFetchTask", func(t *testing.T) {
		env := envelopeFor(t, "default/ok-computer", schema.ArtworkFetchTask{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindAlbum, Name: "ok-computer"},
		})
		require.Equal(t, history.Target{
			Namespace: "default", Name: "ok-computer", Kind: "Album", APIVersion: catalogGV,
		}, history.Resolve(env))
	})

	t.Run("RenderOverlayTask", func(t *testing.T) {
		env := envelopeFor(t, "default/heat", schema.RenderOverlayTask{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}, Reason: "original",
		})
		require.Equal(t, history.Target{
			Namespace: "default", Name: "heat", Kind: "Movie", APIVersion: catalogGV,
		}, history.Resolve(env))
	})

	t.Run("unrecognised MediaKind leaves Kind empty but keeps the namespace", func(t *testing.T) {
		env := envelopeFor(t, "default/mystery", schema.RenderOverlayTask{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKind("podcast"), Name: "mystery"}, Reason: "original",
		})
		got := history.Resolve(env)
		require.False(t, got.KindKnown())
		require.True(t, got.HasNamespace())
		require.Equal(t, "default", got.Namespace)
	})
}

func TestResolve_SelfContainedRefs(t *testing.T) {
	t.Run("ImportListSynced", func(t *testing.T) {
		env := envelopeFor(t, "irrelevant", schema.ImportListSynced{
			ListRef: schema.Ref{Namespace: "default", Name: "trakt-watchlist"},
		})
		got := history.Resolve(env)
		require.Equal(t, history.Target{
			Namespace: "default", Name: "trakt-watchlist",
			Kind: "ImportList", APIVersion: "catalog.clustarr.io/v1alpha1",
		}, got)
	})

	t.Run("IndexerEvent", func(t *testing.T) {
		env := envelopeFor(t, "", schema.IndexerEvent{
			IndexerRef: schema.Ref{Namespace: "default", Name: "nzbgeek"},
			Action:     "disabled",
		})
		got := history.Resolve(env)
		require.Equal(t, history.Target{
			Namespace: "default", Name: "nzbgeek",
			Kind: "Indexer", APIVersion: "index.clustarr.io/v1alpha1",
		}, got)
	})

	t.Run("RssTask", func(t *testing.T) {
		env := envelopeFor(t, "", schema.RssTask{
			IndexerRef: schema.Ref{Namespace: "default", Name: "nzbgeek"},
		})
		got := history.Resolve(env)
		require.Equal(t, "Indexer", got.Kind)
	})

	t.Run("ScanTask resolves the LibraryScan, not the RootFolder", func(t *testing.T) {
		env := envelopeFor(t, "", schema.ScanTask{
			LibraryScanRef: schema.Ref{Namespace: "default", Name: "scan-1"},
			RootFolderRef:  schema.Ref{Namespace: "default", Name: "movies"},
			Path:           "/data/movies",
			Mode:           "full",
		})
		got := history.Resolve(env)
		require.Equal(t, history.Target{
			Namespace: "default", Name: "scan-1",
			Kind: "LibraryScan", APIVersion: "catalog.clustarr.io/v1alpha1",
		}, got)
	})
}

// TestResolve_ListTask: an import-list sync that dead-letters names its
// ImportList, so the ImportList is annotated and folds DeadLettered.
func TestResolve_ListTask(t *testing.T) {
	env := envelopeFor(t, "media/", schema.ListTask{ListRef: schema.Ref{Namespace: "media", Name: "trakt-popular"}})
	require.Equal(t, history.Target{
		Namespace: "media", Name: "trakt-popular",
		Kind: "ImportList", APIVersion: "catalog.clustarr.io/v1alpha1",
	}, history.Resolve(env))
}

// TestResolve_ImageSetTask: a dead-lettered image-set task (the metadata
// agent's catalog-imageset worker) names the Movie or Series it was for,
// through the item ref every ADR-0019 task carries; one whose decode fails
// degrades to its key's namespace like every other payload.
func TestResolve_ImageSetTask(t *testing.T) {
	env := envelopeFor(t, "media/the-expanse", schema.ImageSetTask{
		Item: schema.ItemRef{Kind: "Series", Ref: schema.Ref{Namespace: "media", Name: "the-expanse", UID: "u1"}},
		Seq:  2,
	})
	require.Equal(t, history.Target{
		Namespace: "media", Name: "the-expanse",
		Kind: "Series", APIVersion: "catalog.clustarr.io/v1alpha1",
	}, history.Resolve(env))

	broken := &events.Envelope{Schema: schema.ImageSetTask{}.Schema(), Key: "media/the-expanse", Data: []byte(`not json`)}
	got := history.Resolve(broken)
	require.False(t, got.KindKnown())
	require.Equal(t, "media", got.Namespace)
}

func TestResolve_NamespaceOnlyAndUnresolvable(t *testing.T) {
	t.Run("WantedScan is a namespace sweep, never a single object", func(t *testing.T) {
		env := envelopeFor(t, "should-be-ignored/too", schema.WantedScan{Namespace: "default"})
		got := history.Resolve(env)
		require.False(t, got.KindKnown())
		require.True(t, got.HasNamespace())
		require.Equal(t, "default", got.Namespace)
		require.Empty(t, got.Name)
	})

	t.Run("Release falls back to the indexer-in-key convention", func(t *testing.T) {
		env := envelopeFor(t, "default/nzbgeek", schema.Release{
			Info:      commonv1.ReleaseInfo{IndexerRef: "nzbgeek"},
			FetchedAt: time.Now(),
		})
		got := history.Resolve(env)
		require.Equal(t, history.Target{
			Namespace: "default", Name: "nzbgeek",
			Kind: "Indexer", APIVersion: "index.clustarr.io/v1alpha1",
		}, got)
	})

	t.Run("a cluster-global payload: no schema entry, no key", func(t *testing.T) {
		env := &events.Envelope{Schema: "some.GlobalTask.v1", Data: []byte(`{"source":"built-in"}`)}
		got := history.Resolve(env)
		require.Equal(t, history.Target{}, got)
		require.False(t, got.KindKnown())
		require.False(t, got.HasNamespace())
	})

	t.Run("an unknown schema degrades to namespace-only from the key", func(t *testing.T) {
		env := &events.Envelope{Schema: "some.FutureEvent.v1", Key: "default/whatever", Data: []byte(`{}`)}
		got := history.Resolve(env)
		require.False(t, got.KindKnown())
		require.Equal(t, "default", got.Namespace)
	})

	t.Run("malformed bytes on a known schema degrade to namespace-only rather than error", func(t *testing.T) {
		env := &events.Envelope{
			Schema: schema.ItemEvent{}.Schema(),
			Key:    "default/broken",
			Data:   []byte(`not json`),
		}
		got := history.Resolve(env)
		require.False(t, got.KindKnown())
		require.Equal(t, "default", got.Namespace)
	})

	t.Run("nil envelope resolves to the zero Target", func(t *testing.T) {
		require.Equal(t, history.Target{}, history.Resolve(nil))
	})
}

// neverDeadLettered are the payloads no durable consumer ever receives, and
// so none can reach a DLQ for Resolve to name: request/reply RPC over core
// NATS (no stream, no MaxDeliver), 1 Hz progress telemetry and agent
// presence written to the clustarr-progress KV bucket, an import list's
// snapshot chunks in clustarr-importlist, and every record -- a worker's
// answer written into its Durable KV bucket by compare-and-swap
// (pkg/records, ADR-0019; never published on a stream). Each entry says
// which.
var neverDeadLettered = map[string]string{
	schema.MetadataRequest{}.Schema():         "RPC request, clustarr.rpc.catalog.metadata.*",
	schema.MetadataResponse{}.Schema():        "RPC reply, clustarr.rpc.catalog.metadata.*",
	schema.PlexExtrasRequest{}.Schema():       "RPC request, clustarr.rpc.catalog.metadata.extras",
	schema.PlexExtrasResponse{}.Schema():      "RPC reply, clustarr.rpc.catalog.metadata.extras",
	schema.TrailersRequest{}.Schema():         "RPC request, clustarr.rpc.catalog.metadata.trailers",
	schema.TrailersResponse{}.Schema():        "RPC reply, clustarr.rpc.catalog.metadata.trailers",
	schema.SearchRequest{}.Schema():           "RPC request, clustarr.rpc.index.search",
	schema.SearchResponse{}.Schema():          "RPC reply, clustarr.rpc.index.search",
	schema.DownloadRequest{}.Schema():         "RPC request, clustarr.rpc.index.download",
	schema.DownloadResponse{}.Schema():        "RPC reply, clustarr.rpc.index.download",
	schema.QueryRequest{}.Schema():            "RPC request, clustarr.rpc.index.query",
	schema.QueryResponse{}.Schema():           "RPC reply, clustarr.rpc.index.query",
	schema.BlocklistRequest{}.Schema():        "RPC request, clustarr.rpc.index.blocklist",
	schema.BlocklistResponse{}.Schema():       "RPC reply, clustarr.rpc.index.blocklist",
	schema.RecommendSearchRequest{}.Schema():  "RPC request, clustarr.rpc.recommend.search",
	schema.RecommendSearchResponse{}.Schema(): "RPC reply, clustarr.rpc.recommend.search",
	schema.DownloadProgress{}.Schema():        "KV telemetry, clustarr-progress download.<uid>",
	schema.TranscodeProgress{}.Schema():       "KV telemetry, clustarr-progress transcode.<uid>",
	schema.ModelHold{}.Schema():               "KV hold, clustarr-progress (pkg/inference/hold: a caller's need of a served Model, never a message)",
	schema.AgentPresence{}.Schema():           "KV presence, clustarr-progress agent.<domain>.<pod> (pkg/presence)",
	schema.ListSnapshot{}.Schema():            "KV snapshot chunks, clustarr-importlist (the ImportList controller reads them)",
	schema.ProbeRecord{}.Schema():             "KV record, clustarr-probes (a probe task's answer, never a message)",
	schema.TransferRecord{}.Schema():          "KV record, clustarr-transfers (the engine's transfer state, never a message)",
	schema.EngineRecord{}.Schema():            "KV record, clustarr-engines (an engine pod's state, never a message)",
	schema.ImportRecord{}.Schema():            "KV record, clustarr-imports (an inspect or execute task's answer, never a message)",
	schema.SearchRecord{}.Schema():            "KV record, clustarr-searches (a search task's answer, never a message)",
	schema.ItemMetadataRecord{}.Schema():      "KV record, clustarr-item-metadata (a metadata task's answer, never a message)",
	schema.IndexerHealthRecord{}.Schema():     "KV record, clustarr-indexer-health (the index agent's health outcomes, never a message)",
	schema.ImageSetRecord{}.Schema():          "KV record, clustarr-image-sets (an image-set task's answer, never a message)",
	schema.NFORecord{}.Schema():               "KV record, clustarr-nfo (an import-nfo task's answer, never a message)",
}

// TestEveryPayloadHasAResolver ranges over the bus's whole payload list
// (schematest.Payloads, the list pkg/events/schema's own guards use) and
// requires a resolver for every payload a durable consumer can dead-letter.
// ArtworkFetchTask and RenderOverlayTask shipped in that list with no
// resolver, so the DLQ projector could name no object for either one's dead
// letters; a payload added later fails here the day it lands.
func TestEveryPayloadHasAResolver(t *testing.T) {
	listed := map[string]bool{}
	for _, p := range schematest.Payloads() {
		name := p.Schema()
		listed[name] = true
		if why, exempt := neverDeadLettered[name]; exempt {
			require.Falsef(t, history.HasResolver(name),
				"%s has a resolver but is exempted as %q; drop the exemption", name, why)
			continue
		}
		require.Truef(t, history.HasResolver(name),
			"%s has no resolver in app/catalog/history/target.go: a dead letter of it names no object", name)
	}
	for name := range neverDeadLettered {
		require.Truef(t, listed[name], "exemption %s names no payload in schematest.Payloads", name)
	}
}

// TestResolve_LibraryChange: a change relayed from the library store's feed
// resolves to the row it names, as the relay publishes it (its key is the
// row's); a relist marker names no row; a kind the table does not know is
// not guessed at. Falsify by resolving a change to its key's namespace
// alone.
func TestResolve_LibraryChange(t *testing.T) {
	change := schema.LibraryChange{
		Kind: "MediaFile", Ref: schema.Ref{Namespace: "media", Name: "heat-2160p"}, Version: 41, Op: schema.LibraryModified,
	}
	require.Equal(t, history.Target{Namespace: "media", Name: "heat-2160p", Kind: "MediaFile", APIVersion: "catalog.clustarr.io/v1alpha1"},
		history.Resolve(envelopeFor(t, change.Ref.Key(), change)))

	relist := schema.LibraryChange{Kind: "Episode", Version: 90, Op: schema.LibraryRelist}
	got := history.Resolve(envelopeFor(t, relist.Ref.Key(), relist))
	require.False(t, got.KindKnown())
	require.False(t, got.HasNamespace())

	unknown := schema.LibraryChange{Kind: "RootFolder", Ref: schema.Ref{Namespace: "films", Name: "heat"}, Op: schema.LibraryAdded}
	require.Equal(t, history.Target{Namespace: "films"}, history.Resolve(envelopeFor(t, unknown.Ref.Key(), unknown)))
}

// TestResolve_TrailerTasks: a trailer look resolves to its item; the
// removal of a gone item's trailer names nothing. Falsify by resolving a
// look to its key's namespace alone.
func TestResolve_TrailerTasks(t *testing.T) {
	look := schema.TrailerLookTask{
		Item: schema.ItemRef{Kind: "Movie", Ref: schema.Ref{Namespace: "films", Name: "heat", UID: "u1"}},
		Root: "/data/movies",
	}
	require.Equal(t, history.Target{Namespace: "films", Name: "heat", Kind: "Movie", APIVersion: "catalog.clustarr.io/v1alpha1"},
		history.Resolve(envelopeFor(t, "films/heat", look)))
	require.Equal(t, history.Target{},
		history.Resolve(envelopeFor(t, "movie/u1", schema.TrailerForgetTask{Key: "movie/u1", Roots: []string{"/data/movies"}})))
}

// TestResolve_LibraryEvent: an event relayed from the library store's
// outbox resolves to the row whose column moved; a kind the table does not
// know is not guessed at. Falsify by resolving it to the key's namespace
// alone.
func TestResolve_LibraryEvent(t *testing.T) {
	event := schema.LibraryEvent{
		Kind: "MediaFile", Ref: schema.Ref{Namespace: "media", Name: "heat-2160p"}, Event: "transcode-phase",
		Old: "Running", New: "Failed", Version: 41,
	}
	require.Equal(t, history.Target{Namespace: "media", Name: "heat-2160p", Kind: "MediaFile", APIVersion: "catalog.clustarr.io/v1alpha1"},
		history.Resolve(envelopeFor(t, event.Ref.Key(), event)))

	unknown := schema.LibraryEvent{Kind: "RootFolder", Ref: schema.Ref{Namespace: "films", Name: "heat"}, Event: "x"}
	require.Equal(t, history.Target{Namespace: "films"}, history.Resolve(envelopeFor(t, unknown.Ref.Key(), unknown)))
}

// TestLibraryKindNamesAreTheStores: the resolver's table of library kinds
// is the library store's, each in the group the store keeps it under.
// Falsify by dropping a kind from the table.
func TestLibraryKindNamesAreTheStores(t *testing.T) {
	schemas, err := library.Embedded()
	require.NoError(t, err)
	store := map[string]bool{}
	for _, sch := range schemas.Sorted() {
		store[sch.GVK.Kind] = true
		require.Equal(t, "catalog.clustarr.io/v1alpha1", sch.GVK.GroupVersion().String(), sch.GVK.Kind)
	}
	require.Equal(t, store, history.LibraryKindNames())
}

// TestTargetObjectCarriesOnlyIdentity: the DLQ projector merge-patches onto
// Object() and the sink regards it in an Event, both from another package
// now, so the body must name the object and claim nothing else.
func TestTargetObjectCarriesOnlyIdentity(t *testing.T) {
	tg := history.Target{Namespace: "films", Name: "heat", Kind: "Movie", APIVersion: "catalog.clustarr.io/v1alpha1"}
	u := tg.Object()
	require.Equal(t, map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1",
		"kind":       "Movie",
		"metadata":   map[string]any{"namespace": "films", "name": "heat"},
	}, u.Object)
}
