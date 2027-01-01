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

package history

import (
	"cmp"
	"context"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// Target is the custom resource a domain event or a dead letter concerns, or
// as much of it as [Resolve] could establish without guessing.
//
// Namespace is populated whenever anything is known at all. Name, Kind and
// APIVersion are populated together or not at all: there is no partial
// object identity, only "we know exactly which object" or "we don't".
type Target struct {
	Namespace  string
	Name       string
	Kind       string
	APIVersion string
}

// KindKnown reports whether t names one specific object unambiguously.
func (t Target) KindKnown() bool { return t.Kind != "" && t.Name != "" }

// HasNamespace reports whether at least the namespace is known, which is
// what the DLQ projector's namespace-level Event fallback needs.
func (t Target) HasNamespace() bool { return t.Namespace != "" }

// Object builds the (possibly partial) unstructured representation of t,
// suitable both as the body of a server-side-apply PATCH (when KindKnown, it
// carries nothing but identity until a caller adds the one field it means to
// own) and as the "regarding" argument to an EventRecorder: reference.
// GetReference reads the GVK directly off TypeMeta without touching the
// manager's Scheme, so this works for a CRD the same way it works for a
// built-in type.
func (t Target) Object() *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(t.APIVersion)
	u.SetKind(t.Kind)
	u.SetNamespace(t.Namespace)
	u.SetName(t.Name)
	return u
}

// mediaKindNames maps commonv1.MediaKind to the exact catalog.clustarr.io
// Kind literal. All ten catalog media kinds are single lowercase words whose
// CRD Kind is just that word capitalised, but this is a table rather than an
// algorithm: an algorithm would silently "resolve" an eleventh kind nobody
// taught it, which is exactly the guessing this package exists to avoid.
var mediaKindNames = map[commonv1.MediaKind]string{
	commonv1.MediaKindMovie:     "Movie",
	commonv1.MediaKindSeries:    "Series",
	commonv1.MediaKindEpisode:   "Episode",
	commonv1.MediaKindArtist:    "Artist",
	commonv1.MediaKindAlbum:     "Album",
	commonv1.MediaKindAuthor:    "Author",
	commonv1.MediaKindBook:      "Book",
	commonv1.MediaKindAudiobook: "Audiobook",
	commonv1.MediaKindComic:     "Comic",
	commonv1.MediaKindIssue:     "Issue",
}

// mediaTarget resolves a commonv1.MediaRef-shaped reference: every catalog
// media kind lives in catalog.clustarr.io, so only the specific Kind varies.
// An unrecognised kind (never emitted by a real producer, since MediaKind is
// a CRD enum, but a DLQ envelope is untrusted bytes off the wire) leaves Kind
// empty, which KindKnown reports honestly rather than defaulting to
// something.
func mediaTarget(ns, name string, kind commonv1.MediaKind) Target {
	t := Target{Namespace: ns, Name: name}
	if k, ok := mediaKindNames[kind]; ok {
		t.Kind = k
		t.APIVersion = catalogv1alpha1.GroupVersion.String()
	}
	return t
}

// refTarget resolves a schema.Ref that already carries its own namespace --
// every non-media Ref in pkg/events/schema does -- against a known GVK.
func refTarget(ref schema.Ref, apiVersion, kind string) Target {
	return Target{Namespace: ref.Namespace, Name: ref.Name, APIVersion: apiVersion, Kind: kind}
}

// splitKey parses the Clustarr-Key convention, "<namespace>/<name>" (see
// events.HeaderKey), the same way app/catalog/worker/rssmatcher.Handle does.
// A key with no slash means the producer's Ref had an empty namespace (see
// schema.Ref.String), so the whole value is the name and the namespace is
// unknown -- not the other way around, which would attribute an object to a
// namespace that is actually its name.
func splitKey(key string) (ns, name string) {
	ns, name, ok := strings.Cut(key, "/")
	if !ok {
		return "", key
	}
	return ns, name
}

func namespaceOf(key string) string {
	ns, _ := splitKey(key)
	return ns
}

// resolver decodes one known payload schema and resolves the object it
// concerns. key is the envelope's Clustarr-Key; it is the ONLY source of
// namespace for the catalog media-kind payloads, whose commonv1.MediaRef
// deliberately carries no namespace of its own (it "lives in the same
// namespace as the object holding the reference" -- see media_types.go).
type resolver func(key string, data []byte) Target

// resolvers maps a Clustarr-Schema value to how to resolve the object it
// concerns. Every entry here is a payload this package has actually read the
// struct definition for in pkg/events/schema; a schema not listed here falls
// through to the "cannot resolve" path in both Sink and DLQProjector rather
// than being guessed at.
//
// catalog.WantedScan names no single object -- it is a namespace sweep,
// Namespace and no Name -- so resolveWantedScan resolves it to its namespace
// alone rather than pretending it names one object.
// import.RecycleSweepTask is the one cluster-global task: it names
// neither, and resolveRecycleSweepTask says so by returning the zero Target.
// A v1 transcode or subtitle payload (the per-file objects ADR-0016 folded
// into MediaFile status) has no resolver: Resolve's fallback gives it its
// envelope key's namespace, and the cold cutover purges those dead letters.
var resolvers = map[string]resolver{
	schema.ItemEvent{}.Schema():         resolveItemEvent,
	schema.ReleaseEvent{}.Schema():      resolveReleaseEvent,
	schema.MediaFileEvent{}.Schema():    resolveMediaFileEvent,
	schema.ImportListSynced{}.Schema():  resolveImportListSynced,
	schema.SearchTask{}.Schema():        resolveSearchTask,
	schema.MetadataTask{}.Schema():      resolveMetadataTask,
	schema.WantedScan{}.Schema():        resolveWantedScan,
	schema.Release{}.Schema():           resolveRelease,
	schema.IndexerEvent{}.Schema():      resolveIndexerEvent,
	schema.RssTask{}.Schema():           resolveRssTask,
	schema.DownloadEvent{}.Schema():     resolveDownloadEvent,
	schema.JobEvent{}.Schema():          resolveJobEvent,
	transcodeTaskV2{}.Schema():          resolveTranscodeTaskV2,
	schema.SubtitleEvent{}.Schema():     resolveSubtitleEvent,
	schema.FetchTask{}.Schema():         resolveFetchTask,
	schema.ScanTask{}.Schema():          resolveScanTask,
	schema.ListTask{}.Schema():          resolveListTask,
	schema.RecycleSweepTask{}.Schema():  resolveRecycleSweepTask,
	schema.RecycleFilesTask{}.Schema():  resolveRecycleFilesTask,
	schema.ArtworkFetchTask{}.Schema():  resolveArtworkFetchTask,
	schema.RenderOverlayTask{}.Schema(): resolveRenderOverlayTask,
	schema.SegmentsPlanTask{}.Schema():  resolveSegmentsPlanTask,
	schema.AnalyzeTask{}.Schema():       resolveAnalyzeTask,
	schema.MarkersTask{}.Schema():       resolveMarkersTask,
	schema.ProbeTask{}.Schema():         resolveProbeTask,
	schema.ImageSetTask{}.Schema():      resolveImageSetTask,
	schema.NFOWriteTask{}.Schema():      resolveNFOWriteTask,
	// ADR-0019's tasks and intake (dispatch.go): each resolves to its
	// owner, or to the LibraryScan of a scan observation.
	schema.EngineCommand{}.Schema():     resolveEngineCommand,
	schema.ImportInspectTask{}.Schema(): resolveImportInspect,
	schema.ImportExecuteTask{}.Schema(): resolveImportExecute,
	schema.Candidate{}.Schema():         resolveCandidate,
	schema.ScanObservation{}.Schema():   resolveScanObservation,
	// The library store's changes, relayed to CLUSTARR_LIBRARY
	// (pkg/library/librelay): each names the row it changed.
	schema.LibraryChange{}.Schema(): resolveLibraryChange,
	schema.LibraryEvent{}.Schema():  resolveLibraryEvent,
	// The trailers agent's tasks (app/trailers/agent): a look names its
	// item; a removal is of a gone item's trailer and names nothing.
	schema.TrailerLookTask{}.Schema():   resolveTrailerLookTask,
	schema.TrailerForgetTask{}.Schema(): resolveTrailerForgetTask,
	// A recommendation build, a person's turn with the model and the
	// settling of their rows are one person's, a ratings dataset's fetch and
	// a library's model are the server's: none names an object.
	schema.RecommendTask{}.Schema():        resolveRecommendTask,
	schema.RecommendTurnTask{}.Schema():    resolveRecommendTask,
	schema.RecommendSettleTask{}.Schema():  resolveRecommendTask,
	schema.RecommendRatingsTask{}.Schema(): resolveRecommendTask,
	schema.RecommendTrainTask{}.Schema():   resolveRecommendTask,
}

// Resolve establishes the CR a domain event or dead-lettered envelope
// concerns, or as much of that as the envelope actually supports -- see
// Target's doc comment. It never returns an error: a payload this package
// does not recognise, or cannot decode, is not a bug in the caller, it is
// exactly the "cannot resolve unambiguously" case both Sink and DLQProjector
// are required to fall back from rather than guess through.
func Resolve(env *events.Envelope) Target {
	if env == nil {
		return Target{}
	}
	r, ok := resolvers[env.Schema]
	if !ok {
		return Target{Namespace: namespaceOf(env.Key)}
	}
	return r(env.Key, env.Data)
}

func resolveItemEvent(key string, data []byte) Target {
	var p schema.ItemEvent
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	ns, name := p.Ref.Namespace, p.Ref.Name
	if name == "" {
		ns, name = splitKey(key)
	}
	return mediaTarget(ns, name, p.Media.Kind)
}

func resolveReleaseEvent(key string, data []byte) Target {
	var p schema.ReleaseEvent
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaTarget(namespaceOf(key), p.Media.Name, p.Media.Kind)
}

func resolveMediaFileEvent(key string, data []byte) Target {
	var p schema.MediaFileEvent
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaTarget(namespaceOf(key), p.Media.Name, p.Media.Kind)
}

func resolveImportListSynced(key string, data []byte) Target {
	var p schema.ImportListSynced
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return refTarget(p.ListRef, catalogv1alpha1.GroupVersion.String(), "ImportList")
}

// resolveSearchTask resolves a v2 SearchTask to its Item (ADR-0019 A4.3),
// the item whose searchDispatch it answers; a task naming no item (an
// interactive one for an item the cache had not seen) to its MediaRef.
func resolveSearchTask(key string, data []byte) Target {
	var p schema.SearchTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	if p.Item.Name != "" {
		if t := itemTarget(p.Item); t.KindKnown() {
			return t
		}
	}
	return mediaTarget(namespaceOf(key), p.MediaRef.Name, p.MediaRef.Kind)
}

// resolveArtworkFetchTask and resolveRenderOverlayTask resolve M7's two
// artwork work payloads (catalog-artwork-fetch, catalog-artwork-render)
// the way every other MediaRef task resolves: the item's own name and kind,
// namespaced by the envelope key.
func resolveArtworkFetchTask(key string, data []byte) Target {
	var p schema.ArtworkFetchTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaTarget(namespaceOf(key), p.MediaRef.Name, p.MediaRef.Kind)
}

func resolveRenderOverlayTask(key string, data []byte) Target {
	var p schema.RenderOverlayTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaTarget(namespaceOf(key), p.MediaRef.Name, p.MediaRef.Kind)
}

// The segment detection payloads (spec 2026-10-01) resolve to the object
// they concern: a plan to its Series (a season) or its MediaFile (a movie);
// an analysis task to its first due MediaFile, the one a dead letter
// leaves unanalyzed; a result to its MediaFile.
func mediaFileTarget(ns, name string) Target {
	return Target{Namespace: ns, Name: name, Kind: "MediaFile", APIVersion: catalogv1alpha1.GroupVersion.String()}
}

func resolveSegmentsPlanTask(key string, data []byte) Target {
	var p schema.SegmentsPlanTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	if p.Movie != "" {
		return mediaFileTarget(p.Namespace, p.Movie)
	}
	return Target{Namespace: p.Namespace, Name: p.Series, Kind: "Series", APIVersion: catalogv1alpha1.GroupVersion.String()}
}

func resolveAnalyzeTask(key string, data []byte) Target {
	var p schema.AnalyzeTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	for _, f := range p.Files {
		if f.Due {
			return mediaFileTarget(p.Namespace, f.MediaFile)
		}
	}
	return Target{Namespace: p.Namespace}
}

// resolveMarkersTask is the marker worker's TheIntroDB ask for one MediaFile
// (loop spec §4.12): a dead letter of it annotates the file, and the
// remediation loop folds the annotation.
func resolveMarkersTask(key string, data []byte) Target {
	var p schema.MarkersTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil || p.File.Name == "" {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaFileTarget(p.File.Namespace, p.File.Name)
}

// resolveProbeTask is the import domain's probe of one MediaFile.
func resolveProbeTask(key string, data []byte) Target {
	var p schema.ProbeTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaFileTarget(p.MediaFile.Namespace, p.MediaFile.Name)
}

// resolveImageSetTask names the Movie or Series whose MediUX image set the
// metadata agent's catalog-imageset worker was asked for (the 2026-10-22
// image-sets automation design): the task carries the item, UID included,
// as every ADR-0019 task does.
func resolveImageSetTask(key string, data []byte) Target {
	var p schema.ImageSetTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil || p.Item.Name == "" {
		return Target{Namespace: namespaceOf(key)}
	}
	return itemTarget(p.Item)
}

// resolveNFOWriteTask names the Artist, Album, Author or Audiobook whose
// NFO files the import agent was to write (2026-11-10 design §8.2).
func resolveNFOWriteTask(key string, data []byte) Target {
	var p schema.NFOWriteTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaTarget(p.Item.Namespace, p.Item.Name, commonv1.MediaKind(p.Item.Kind))
}

func resolveMetadataTask(key string, data []byte) Target {
	var p schema.MetadataTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaTarget(namespaceOf(key), p.MediaRef.Name, p.MediaRef.Kind)
}

// resolveWantedScan deliberately never sets Name/Kind: a wanted-scan sweep
// names a namespace, not one object, so KindKnown must report false for it.
func resolveWantedScan(key string, data []byte) Target {
	var p schema.WantedScan
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return Target{Namespace: p.Namespace}
}

// EntryOwners finds the owner holding a grab entry by its id or uid (the
// manager's remediation.item.download index, dlindex.OwnerOf), in namespace
// (every namespace when empty).
type EntryOwners func(ctx context.Context, namespace, idOrUID string) (schema.ItemRef, bool)

// ResolveWith is Resolve with the entry index (ADR-0019 §6.11, §8.5): a
// DownloadEvent naming no media resolves to the owner holding the grab entry
// it names (its downloadRef is the entry's id and uid), so its dead letter
// lands on the owner where every resolver points. owners nil is Resolve.
func ResolveWith(ctx context.Context, env *events.Envelope, owners EntryOwners) Target {
	t := Resolve(env)
	if owners == nil || env == nil || t.KindKnown() || env.Schema != (schema.DownloadEvent{}).Schema() {
		return t
	}
	var p schema.DownloadEvent
	if err := schema.Decode(p.Schema(), env.Data, &p); err != nil {
		return t
	}
	ref := p.DownloadRef
	for _, id := range []string{ref.UID, ref.Name} {
		if id == "" {
			continue
		}
		if o, ok := owners(ctx, ref.Namespace, id); ok {
			return itemTarget(o)
		}
	}
	return t
}

// resolveRelease is index's parsed-release payload. It carries no Ref of
// its own; the producer convention (see app/catalog/worker/rssmatcher.Handle)
// is Clustarr-Key = "<namespace>/<indexerName>", so the key alone resolves
// it. Info.IndexerRef is consulted only to prefer a name the payload itself
// vouches for when it disagrees with the key -- it should never disagree in
// practice, since both come from the same publish call.
func resolveRelease(key string, data []byte) Target {
	ns, name := splitKey(key)
	var p schema.Release
	if err := schema.Decode(p.Schema(), data, &p); err == nil && p.Info.IndexerRef != "" {
		name = p.Info.IndexerRef
	}
	if name == "" {
		return Target{Namespace: ns}
	}
	return Target{Namespace: ns, Name: name, APIVersion: indexv1alpha1.GroupVersion.String(), Kind: "Indexer"}
}

func resolveIndexerEvent(key string, data []byte) Target {
	var p schema.IndexerEvent
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return refTarget(p.IndexerRef, indexv1alpha1.GroupVersion.String(), "Indexer")
}

func resolveRssTask(key string, data []byte) Target {
	var p schema.RssTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return refTarget(p.IndexerRef, indexv1alpha1.GroupVersion.String(), "Indexer")
}

// resolveDownloadEvent resolves a grab's event to its owner (ADR-0019
// §6.11): Media names the owner item. An event naming no media resolves to
// its namespace alone, which ResolveWith maps to the owner holding the
// entry its downloadRef names.
func resolveDownloadEvent(key string, data []byte) Target {
	var p schema.DownloadEvent
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	ns := p.DownloadRef.Namespace
	if ns == "" {
		ns = namespaceOf(key)
	}
	if p.Media.Name != "" && p.Media.Kind != "" {
		return mediaTarget(ns, p.Media.Name, p.Media.Kind)
	}
	return Target{Namespace: ns}
}

// resolveJobEvent resolves a v2 transcode event to its MediaFile (loop
// spec §5.16).
func resolveJobEvent(key string, data []byte) Target {
	var p schema.JobEvent
	if err := schema.Decode(p.Schema(), data, &p); err != nil || p.File.Name == "" {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaFileTarget(p.File.Namespace, p.File.Name)
}

// resolveTranscodeTaskV2 names the MediaFile a dead-lettered v2 transcode
// task was dispatched for, so the DLQ projector annotates the file and the
// transcode planner fails the dispatch, DeadLettered (loop spec §5.9).
func resolveTranscodeTaskV2(key string, data []byte) Target {
	var p transcodeTaskV2
	if err := schema.Decode(p.Schema(), data, &p); err != nil || p.File.Name == "" {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaFileTarget(p.File.Namespace, p.File.Name)
}

// resolveSubtitleEvent resolves a v2 subtitle event to its MediaFile (loop
// spec §6.10).
func resolveSubtitleEvent(key string, data []byte) Target {
	var p schema.SubtitleEvent
	if err := schema.Decode(p.Schema(), data, &p); err != nil || p.MediaFile.Name == "" {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaFileTarget(cmp.Or(p.MediaFile.Namespace, namespaceOf(key)), p.MediaFile.Name)
}

// resolveFetchTask resolves a v2 fetch task to its MediaFile (loop spec
// §6.10): the task names the file the loop planned.
func resolveFetchTask(key string, data []byte) Target {
	var p schema.FetchTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil || p.MediaFile.Name == "" {
		return Target{Namespace: namespaceOf(key)}
	}
	return mediaFileTarget(cmp.Or(p.MediaFile.Namespace, namespaceOf(key)), p.MediaFile.Name)
}

func resolveScanTask(key string, data []byte) Target {
	var p schema.ScanTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return refTarget(p.LibraryScanRef, catalogv1alpha1.GroupVersion.String(), "LibraryScan")
}

// resolveListTask is import's import-list sync task. Since the pruned
// catalog.ImportListTask went (X1 item 14), this is the only task that names
// an ImportList, so without it a sync that dead-lettered reached nothing but
// a namespace Event, and the ImportList never showed DeadLettered.
func resolveListTask(key string, data []byte) Target {
	var p schema.ListTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return refTarget(p.ListRef, catalogv1alpha1.GroupVersion.String(), "ImportList")
}

// resolveRecycleSweepTask is import's recycle-bin sweep (spec 2026-10-06
// §3.5.3). One task sweeps every bin, so it names no object and no
// namespace, and the DLQ projector logs its dead letter instead of
// annotating anything.
func resolveRecycleSweepTask(string, []byte) Target { return Target{} }

// resolveRecycleFilesTask is import's recycle of named files (ADR-0019
// §7.6): the files lie under one RootFolder, which it names.
func resolveRecycleFilesTask(key string, data []byte) Target {
	var p schema.RecycleFilesTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	return refTarget(p.RootFolder, catalogv1alpha1.GroupVersion.String(), "RootFolder")
}

// libraryKindNames are the library kinds (ADR-0024) a relayed change may
// name, each in catalog.clustarr.io. A table, as mediaKindNames is, and held
// to the library store's own schemas by TestLibraryKindNamesAreTheStores: a
// kind the store gains is not resolved until it is named here.
var libraryKindNames = map[string]bool{
	"MediaFile": true, "Episode": true, "Album": true, "Book": true, "Audiobook": true, "Issue": true,
	"Movie": true, "Series": true, "Artist": true, "Author": true, "Comic": true,
}

// resolveLibraryChange resolves a relayed library change to the row it
// changed. A relist marker names its kind and no row, and a kind the table
// does not know is not guessed at: either resolves to the key's namespace,
// which a relist marker leaves empty.
func resolveLibraryChange(key string, data []byte) Target {
	var p schema.LibraryChange
	if err := schema.Decode(p.Schema(), data, &p); err != nil || p.Ref.Name == "" || !libraryKindNames[p.Kind] {
		return Target{Namespace: namespaceOf(key)}
	}
	return refTarget(p.Ref, catalogv1alpha1.GroupVersion.String(), p.Kind)
}

// resolveLibraryEvent resolves a relayed library event to the row whose
// column moved, as resolveLibraryChange does a change.
func resolveLibraryEvent(key string, data []byte) Target {
	var p schema.LibraryEvent
	if err := schema.Decode(p.Schema(), data, &p); err != nil || p.Ref.Name == "" || !libraryKindNames[p.Kind] {
		return Target{Namespace: namespaceOf(key)}
	}
	return refTarget(p.Ref, catalogv1alpha1.GroupVersion.String(), p.Kind)
}

// resolveTrailerLookTask resolves a trailer look to its Movie or Series.
func resolveTrailerLookTask(key string, data []byte) Target {
	var p schema.TrailerLookTask
	if err := schema.Decode(p.Schema(), data, &p); err != nil {
		return Target{Namespace: namespaceOf(key)}
	}
	if t := itemTarget(p.Item); t.KindKnown() {
		return t
	}
	return Target{Namespace: cmp.Or(p.Item.Namespace, namespaceOf(key))}
}

// resolveTrailerForgetTask is the removal of a gone item's trailer: the
// item no longer exists, so it names no object, and the record's key is not
// a namespace.
func resolveTrailerForgetTask(string, []byte) Target { return Target{} }

func resolveRecommendTask(string, []byte) Target { return Target{} }
