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

package schema

import (
	"encoding/json"
	"time"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/trailers"
)

// SearchReason says why a search was enqueued. It drives both the priority
// lane and how aggressively the worker treats indexer rate limits.
type SearchReason string

// Search reasons.
const (
	SearchReasonAdd         SearchReason = "add"
	SearchReasonMissing     SearchReason = "missing"
	SearchReasonCutoffUnmet SearchReason = "cutoffUnmet"
	SearchReasonInteractive SearchReason = "interactive"
	SearchReasonRedownload  SearchReason = "redownload"
	// SearchReasonSeason is a season task of a person's series or season
	// search, planned by the Series (Wave S).
	SearchReasonSeason SearchReason = "season"
)

// MediaFileReason says why a media file event was emitted.
type MediaFileReason string

// Media file reasons.
const (
	MediaFileReasonManual          MediaFileReason = "manual"
	MediaFileReasonMissingFromDisk MediaFileReason = "missingFromDisk"
	MediaFileReasonUpgrade         MediaFileReason = "upgrade"
)

// ItemEvent reports that a catalog item was added, updated or deleted.
// Subject: clustarr.evt.catalog.<kind>.<added|updated|deleted>.<uid>.
type ItemEvent struct {
	// Media identifies the catalog item the event is about.
	Media commonv1.MediaRef `json:"media"`

	// Ref is the catalog object itself.
	Ref Ref `json:"ref"`

	// Action is one of added, updated or deleted.
	Action string `json:"action"`

	// Title is the item title at the time of the event.
	Title string `json:"title,omitempty"`

	// Year is the item year, when it has one.
	Year int32 `json:"year,omitempty"`

	// IDs maps external metadata providers to this item's ID.
	IDs map[string]string `json:"ids,omitempty"`

	// Monitored is whether the item was monitored at the time of the event.
	Monitored bool `json:"monitored"`

	// AddSource records the import list that added the item, if any.
	AddSource *commonv1.AddSource `json:"addSource,omitempty"`

	// At is when the change happened.
	At time.Time `json:"at"`
}

// Schema implements Payload.
func (ItemEvent) Schema() string { return "catalog.ItemEvent.v1" }

// ReleaseEvent reports that a release was grabbed or rejected for a catalog
// item. Subject: clustarr.evt.catalog.release.<grabbed|rejected>.<uid>.
type ReleaseEvent struct {
	// Media identifies the catalog item the release was evaluated against.
	Media commonv1.MediaRef `json:"media"`

	// Action is either grabbed or rejected.
	Action string `json:"action"`

	// GUID is the indexer-scoped release identifier.
	GUID string `json:"guid"`

	// Indexer is the display name of the indexer the release came from.
	Indexer string `json:"indexer,omitempty"`

	// IndexerRef is the Indexer object the release came from.
	IndexerRef *Ref `json:"indexerRef,omitempty"`

	// ReleaseGroup is the parsed release group.
	ReleaseGroup string `json:"releaseGroup,omitempty"`

	// DownloadRef is the Download created by a grab. It is nil for a
	// rejection.
	DownloadRef *Ref `json:"downloadRef,omitempty"`

	// Rejections lists why the release was turned down.
	Rejections []commonv1.Rejection `json:"rejections,omitempty"`

	// Quality is the quality parsed from the release title.
	Quality commonv1.Quality `json:"quality,omitempty"`

	// FormatScore is the total custom-format score of the release.
	FormatScore int32 `json:"formatScore,omitempty"`

	// At is when the decision was taken.
	At time.Time `json:"at"`
}

// Schema implements Payload.
func (ReleaseEvent) Schema() string { return "catalog.ReleaseEvent.v1" }

// MediaFileEvent reports an import, replacement or deletion of a file on
// disk. Subject:
// clustarr.evt.catalog.mediafile.<imported|replaced|deleted>.<uid>.
type MediaFileEvent struct {
	// Media identifies the catalog item the file belongs to.
	Media commonv1.MediaRef `json:"media"`

	// Action is one of imported, replaced or deleted.
	Action string `json:"action"`

	// DroppedPath is where the importer found the file.
	DroppedPath string `json:"droppedPath,omitempty"`

	// ImportedPath is where the file now lives in the library.
	ImportedPath string `json:"importedPath,omitempty"`

	// Reason explains a replacement or deletion.
	Reason MediaFileReason `json:"reason,omitempty"`

	// SizeBytes is the file size.
	SizeBytes int64 `json:"sizeBytes,omitempty"`

	// Quality is the quality of the imported file.
	Quality commonv1.Quality `json:"quality,omitempty"`

	// DownloadRef is the Download the file came from, when it came from one.
	DownloadRef *Ref `json:"downloadRef,omitempty"`

	// At is when the file operation completed.
	At time.Time `json:"at"`
}

// Schema implements Payload.
func (MediaFileEvent) Schema() string { return "catalog.MediaFileEvent.v1" }

// ImportListSynced reports the outcome of one import list sync.
// Subject: clustarr.evt.catalog.importlist.synced.<uid>.
type ImportListSynced struct {
	// ListRef is the ImportList that was synced.
	ListRef Ref `json:"listRef"`

	// Fetched is how many items the remote list returned.
	Fetched int32 `json:"fetched"`

	// Added is how many catalog items were created.
	Added int32 `json:"added"`

	// Removed is how many catalog items were removed or unmonitored.
	Removed int32 `json:"removed"`

	// Skipped is how many items were already present.
	Skipped int32 `json:"skipped"`

	// Error is the failure message when the sync did not complete.
	Error string `json:"error,omitempty"`

	// At is when the sync finished.
	At time.Time `json:"at"`
}

// Schema implements Payload.
func (ImportListSynced) Schema() string { return "catalog.ImportListSynced.v1" }

// SearchTask asks a search worker to look for releases for a catalog item.
// Subject: clustarr.work.catalog.search.<priority>.<mediaKey>.
//
// Version 2 (ADR-0019 §7.3, §7.4) adds what the manager's search planner
// decides and the search agent needs to answer in clustarr-searches without
// reading a Kubernetes object: the item and its container, the dispatch's
// Seq (Msg-Id events.MsgIDForSearch), the profile, protocols, indexer
// priorities, the release index scope and the donor want.
type SearchTask struct {
	// MediaRef identifies what to search for.
	MediaRef commonv1.MediaRef `json:"mediaRef"`

	// Keys narrows a pack search to specific episodes or issues.
	Keys []string `json:"keys,omitempty"`

	// Reason says why the search was enqueued.
	Reason SearchReason `json:"reason"`

	// SearchRef is the Search object to write results to, for an interactive
	// search.
	SearchRef *Ref `json:"searchRef,omitempty"`

	// UserInvoked marks a search a human asked for. It bypasses some rate
	// limiting and is never coalesced away.
	UserInvoked bool `json:"userInvoked,omitempty"`

	// IndexOnly searches index's local release index
	// (clustarr.rpc.index.query) instead of the indexers: no indexer is
	// queried. The wanted sweep sets it for an item it has searched before
	// (2026-10-06): every release an indexer's RSS feed delivered is already
	// in the index, so a repeat sweep costs no indexer query.
	IndexOnly bool `json:"indexOnly,omitempty"`
	// Purpose is SearchPurposeAudioDonor for a search for an audio donor
	// (anime dual-audio spec §6.1), judged on its languages rather than its
	// quality; empty is the item's video.
	Purpose string `json:"purpose,omitempty"`

	// Item is the searched item, UID included; the record is keyed by it
	// (or by SearchRef's UID for an interactive search).
	Item ItemRef `json:"item,omitzero"`
	// Container is the Series or Comic of an Episode or Issue.
	Container *ItemRef `json:"container,omitempty"`
	// Seq is the item's searchDispatch.seq the record answers.
	Seq int64 `json:"seq,omitempty"`
	// QualityProfile is the profile the agent evaluates against.
	QualityProfile string              `json:"qualityProfile,omitempty"`
	Protocols      []commonv1.Protocol `json:"protocols,omitempty"`
	// IndexerPriorities maps an Indexer name to its priority.
	IndexerPriorities map[string]int32 `json:"indexerPriorities,omitempty"`
	// Scope is the release index's block scope for the item (BlockScopeOf).
	Scope string     `json:"scope,omitempty"`
	Donor *DonorWant `json:"donor,omitempty"`
	// Season makes a task on a Series a season search (Wave S): the
	// series' season, searched as one query per indexer. The record is
	// keyed agentrecords.SeasonSearchKey(series uid, season) for a season
	// task the Series planned, the Search's UID for an interactive one.
	Season *int32 `json:"season,omitempty"`
}

// DonorWant is what an audio donor search looks for (anime dual-audio spec
// §6.1): the languages wanted, the anchor language, releases already
// rejected for the item and donors in flight.
type DonorWant struct {
	Languages []string `json:"languages,omitempty"`
	Anchor    string   `json:"anchor,omitempty"`
	Rejected  []string `json:"rejected,omitempty"`
	InFlight  []string `json:"inFlight,omitempty"`
}

// SearchPurposeAudioDonor is SearchTask.Purpose for an audio donor search;
// it is commonv1.DownloadPurposeAudioDonor's value.
const SearchPurposeAudioDonor = "audioDonor"

// Schema implements Payload.
func (SearchTask) Schema() string { return "catalog.SearchTask.v2" }

// MetadataTask asks the metadata gateway to refresh a catalog item.
// Subject: clustarr.work.catalog.metadata.<high|normal>.<mediaKey>.
//
// Version 2 (ADR-0019 §7.1) carries the item and the inputs the gateway's
// clustarr-item-metadata record answers for (Msg-Id metadata/<item
// uid>/<inputsHash>).
type MetadataTask struct {
	// MediaRef identifies the item to refresh.
	MediaRef commonv1.MediaRef `json:"mediaRef"`

	// RefreshEpoch increments whenever an operator forces a refresh, so a
	// forced refresh is not deduplicated against the scheduled one.
	RefreshEpoch int64 `json:"refreshEpoch,omitempty"`

	// Item is the item, UID included: the record's key.
	Item ItemRef `json:"item,omitzero"`
	// Inputs are what the refresh is asked for.
	Inputs MetadataInputs `json:"inputs,omitzero"`
}

// Schema implements Payload.
func (MetadataTask) Schema() string { return "catalog.MetadataTask.v2" }

// MarkersTask asks the metadata domain's marker worker for one MediaFile's
// TheIntroDB segments (loop spec 2026-10-06 §4.12). The remediation loop
// builds Query from its cache, so the worker reads no Kubernetes object, and
// the worker answers into the file's clustarr-markers record. Subject:
// clustarr.work.markers.markers.normal.<mediaKey>; Msg-Id
// events.MsgIDForMarkers(File.UID, Seq). A v1 task (published before the
// switch, {"mediaFile": <name>}) is acked unanswered.
type MarkersTask struct {
	File      Ref           `json:"file"`
	Seq       int64         `json:"seq"`
	Inputs    MarkersInputs `json:"inputs"`
	SeriesKey string        `json:"seriesKey,omitempty"`
}

// Schema implements Payload.
func (MarkersTask) Schema() string { return "catalog.MarkersTask.v2" }

// MarkersInputs fence a markers record: the probe its answer is for.
type MarkersInputs struct {
	ProbeHash  string       `json:"probeHash"`
	DurationMs int64        `json:"durationMs"`
	Query      MarkersQuery `json:"query"`
}

// MarkersQuery names the file to TheIntroDB: a movie by its TMDB id, an
// episode by its series' TVDB id, season and episode.
type MarkersQuery struct {
	IDs     map[string]string `json:"ids"`
	Season  int32             `json:"season,omitempty"`
	Episode int32             `json:"episode,omitempty"`
}

// MarkersAnswer is the worker's answer: Result Found, NotFound or Error.
type MarkersAnswer struct {
	Result    string        `json:"result"`
	Segments  []SegmentJSON `json:"segments,omitempty"` // at most 20
	Message   string        `json:"message,omitempty"`  // at most 512 bytes
	FetchedAt time.Time     `json:"fetchedAt"`
}

// MarkersRecordSchema is RecordHeader.Schema on a clustarr-markers record.
const MarkersRecordSchema = "records.markers.v1"

// MarkersRecord is one file's record in clustarr-markers, keyed
// events.RecordKey(file UID): the loop's request (Inputs, SeriesKey) and
// the worker's Answer.
type MarkersRecord struct {
	RecordHeader
	Inputs    MarkersInputs  `json:"inputs"`
	SeriesKey string         `json:"seriesKey,omitempty"`
	Answer    *MarkersAnswer `json:"answer,omitempty"`
}

// WantedScan asks the search workers to sweep a namespace for missing and
// cutoff-unmet items. Subject:
// clustarr.work.catalog.wantedscan.low.<namespace>.
type WantedScan struct {
	// Namespace is the namespace to sweep.
	Namespace string `json:"namespace"`

	// Kinds limits the sweep to these media kinds. Empty means all kinds.
	Kinds []commonv1.MediaKind `json:"kinds,omitempty"`

	// CutoffUnmet includes items that have a file below the profile cutoff.
	CutoffUnmet bool `json:"cutoffUnmet,omitempty"`

	// Epoch identifies the sweep, so a cron re-fire inside the deduplication
	// window does not enqueue a second sweep.
	Epoch int64 `json:"epoch,omitempty"`
}

// Schema implements Payload.
func (WantedScan) Schema() string { return "catalog.WantedScan.v1" }

// KindOf is a media kind named by any string type -- the ui's word for
// one, which holds no API type (ADR-0028) -- as a request carries it.
func KindOf[K ~string](k K) commonv1.MediaKind { return commonv1.MediaKind(k) }

// MetadataRequest is the request half of the metadata gateway RPC.
// Subject: clustarr.rpc.catalog.metadata.<lookup|search|resolve>.
type MetadataRequest struct {
	// Kind is the media kind being asked about.
	Kind commonv1.MediaKind `json:"kind"`

	// IDs are the external IDs known to the caller, for lookup and resolve.
	IDs map[string]string `json:"ids,omitempty"`

	// Text is the free-text query, for search.
	Text string `json:"text,omitempty"`

	// Year narrows a search.
	Year int32 `json:"year,omitempty"`

	// Region is the release region used for certifications and dates.
	Region string `json:"region,omitempty"`

	// Language is the preferred metadata language.
	Language string `json:"language,omitempty"`

	// Numbering, on an issue lookup (Kind issue), names the numbering the
	// issues are listed under where the source has two -- "chapters" or
	// "volumes" for a MangaDex manga, pkg/metadata.IssueNumbering's values
	// -- and is empty for the provider's own default. The Comic reconciler
	// asks for chapters for a manga whose specialVersion is not
	// volumeAsIssue (2026-11-10 design D10); a provider that numbers one
	// way (ComicVine, Metron) ignores it.
	Numbering string `json:"numbering,omitempty"`

	// Source, on a search, names the MetadataProvider type whose provider
	// alone is asked -- "comicvine" or "mangadex" for a comic, the two
	// sources a Comic is keyed by, since ComicVine's volume id and
	// MangaDex's manga UUID are not the same comic's (2026-11-10 design
	// §5.6, §9.4; task C4a). Empty asks the configured providers in
	// priority order, the first to answer winning, as before. A source no
	// configured provider is of answers an error naming it. Optional, so
	// the wire shape stays v1.
	Source string `json:"source,omitempty"`

	// ArtistMBID, on a release group's lookup (Kind album, IDs carrying
	// mb-release-group), is the MusicBrainz id of the Artist the Album is
	// of. A gateway with no listing of the group lists the artist's
	// releases at once, which fills every listing of the artist, and
	// answers Busy until it has (app/catalog/metadata's Listings, owner
	// 2026-12-03). Empty asks for the group alone. Optional, so the wire
	// shape stays v1.
	ArtistMBID string `json:"artistMbid,omitempty"`
}

// Schema implements Payload.
func (MetadataRequest) Schema() string { return "catalog.MetadataRequest.v1" }

// MetadataResponse is the reply half of the metadata gateway RPC. Result
// holds the provider document as returned by pkg/metadata, left opaque here
// so the bus contract does not depend on the provider models.
type MetadataResponse struct {
	// Kind is the media kind of the result.
	Kind commonv1.MediaKind `json:"kind"`

	// Provider is the provider that answered.
	Provider string `json:"provider,omitempty"`

	// IDs are the external IDs the gateway resolved.
	IDs map[string]string `json:"ids,omitempty"`

	// Result is the provider document, JSON-encoded.
	Result []byte `json:"result,omitempty"`

	// Results holds a list-shaped answer, one JSON-encoded document per
	// entry: the hits of a search, or the entities of a list lookup (a
	// series' episodes, a volume's issues, an artist's albums, an author's
	// books).
	Results [][]byte `json:"results,omitempty"`

	// CachedAt is when the gateway cached the document, if it was a hit.
	CachedAt *time.Time `json:"cachedAt,omitempty"`

	// Error is the failure message when the gateway could not answer.
	Error string `json:"error,omitempty"`

	// Busy, beside Error, is a lookup the gateway's own rate limiter turned
	// away (metadata.ErrLimiterRefused) or a provider throttled
	// (metadata.ErrRateLimited): unanswered, not failed. A caller
	// reads it as an agent too busy to answer (events.ErrResponderBusy),
	// which changes nothing it stores, and asks again at its retry.
	Busy bool `json:"busy,omitempty"`
}

// Schema implements Payload.
func (MetadataResponse) Schema() string { return "catalog.MetadataResponse.v1" }

// PlexExtrasRequest asks the metadata gateway for the extras Plex's
// metadata service holds for one Plex id.
// Subject: clustarr.rpc.catalog.metadata.extras.
type PlexExtrasRequest struct {
	// PlexID is a movie's, show's or season's id in Plex's metadata
	// service (24 hex digits).
	PlexID string `json:"plexID"`
}

// Schema implements Payload.
func (PlexExtrasRequest) Schema() string { return "catalog.PlexExtrasRequest.v1" }

// PlexExtrasResponse is the gateway's answer: the extras as Plex sent them,
// or Error. Extras is empty, never absent, for an item Plex has none for;
// an error is never answered as an empty list, since PMS deletes the
// extras it holds for an item whose list comes back empty.
type PlexExtrasResponse struct {
	Extras []json.RawMessage `json:"extras"`
	// FetchedAt is when Plex was asked; an answer older than the gateway's
	// freshness is one Plex could not be asked again for.
	FetchedAt time.Time `json:"fetchedAt,omitzero"`
	Error     string    `json:"error,omitempty"`
}

// Schema implements Payload.
func (PlexExtrasResponse) Schema() string { return "catalog.PlexExtrasResponse.v1" }

// TrailersRequest asks the metadata gateway which videos the trailer
// providers name for a Movie or Series.
// Subject: clustarr.rpc.catalog.metadata.trailers.
type TrailersRequest struct {
	// Kind is movie or series.
	Kind commonv1.MediaKind `json:"kind"`
	// IDs are the item's external ids (tmdb, tvdb, ...).
	IDs map[string]string `json:"ids"`
}

// Schema implements Payload.
func (TrailersRequest) Schema() string { return "catalog.TrailersRequest.v1" }

// TrailersResponse is the gateway's answer: every provider's videos, in
// the providers' order, or Error. Videos is empty for an item no provider
// names a video for; when none was named and a provider could not be
// asked the answer is Error, never an empty list, so "none" is recorded
// only when it is known.
type TrailersResponse struct {
	Videos []trailers.Video `json:"videos"`
	Error  string           `json:"error,omitempty"`
}

// Schema implements Payload.
func (TrailersResponse) Schema() string { return "catalog.TrailersResponse.v1" }

// ImageSetTask asks the metadata domain's image-set worker for one Movie's
// or Series' set (docs/superpowers/specs/2026-10-22-mediux-image-sets-automation-design.md).
// The remediation loop's image-set stage builds Inputs from its cache, so
// the worker reads no Kubernetes object, and the worker answers into the
// item's clustarr-image-sets record. Subject:
// clustarr.work.catalog.imageset.normal.<mediaKey>; Msg-Id
// events.MsgIDForImageSet(Item.UID, Seq).
type ImageSetTask struct {
	Item   ItemRef        `json:"item"`
	Seq    int64          `json:"seq"`
	Inputs ImageSetInputs `json:"inputs"`
}

// Schema implements Payload.
func (ImageSetTask) Schema() string { return "catalog.ImageSetTask.v1" }

// ImageSetInputs fence an image-set record: the item's ids its answer is
// for, and what the series has, so the worker can judge a set's
// completeness.
type ImageSetInputs struct {
	// Kind is the item's media kind: movie or series.
	Kind string `json:"kind"`
	// TMDBID is the item's TMDB id, when the catalog knows it; TVDBID a
	// series' TheTVDB id, which the worker maps when TMDBID is empty.
	TMDBID string `json:"tmdbID,omitempty"`
	TVDBID string `json:"tvdbID,omitempty"`
	// Seasons are a series' season numbers, specials left out, and
	// Episodes how many episodes each has, keyed by the season number as
	// text.
	Seasons  []int32          `json:"seasons,omitempty"`
	Episodes map[string]int32 `json:"episodes,omitempty"`
	// SetID is the set the owner pinned (spec.imageSetID); empty chooses.
	SetID string `json:"setID,omitempty"`
}

// SameItem reports whether o names the same item: the ids an answer is
// for, as against what the series had, which changes with every aired
// episode and is reconsidered at the refresh.
func (in ImageSetInputs) SameItem(o ImageSetInputs) bool {
	return in.Kind == o.Kind && in.TMDBID == o.TMDBID && in.TVDBID == o.TVDBID && in.SetID == o.SetID
}

// Image scopes: what an ImageSetImage is an image of.
const (
	ImageScopeItem    = ""        // the item's own poster or background
	ImageScopeSeason  = "season"  // a season's poster, specials (0) included
	ImageScopeEpisode = "episode" // an episode's thumbnail
)

// ImageSetImage is one image of an item's composed sets, by Scope: the
// item's own, a season's (Season) or an episode's (Season and Episode). A
// specials poster is scope season, season 0. SetID is the set it came
// from.
type ImageSetImage struct {
	Type    string `json:"type"`
	Scope   string `json:"scope,omitempty"`
	Season  int32  `json:"season,omitempty"`
	Episode int32  `json:"episode,omitempty"`
	URL     string `json:"url"`
	SetID   string `json:"setID,omitempty"`
}

// ImageSetSource is a set an item's images came from and how many it
// supplied; Kind is show, movie or collection.
type ImageSetSource struct {
	SetID   string `json:"setID"`
	Title   string `json:"title,omitempty"`
	Creator string `json:"creator,omitempty"`
	Kind    string `json:"kind,omitempty"`
	URL     string `json:"url,omitempty"`
	Images  int    `json:"images"`
}

// ImageSetAnswer is the worker's answer: the item's images composed from
// its sets -- SetID, Title, Creator and URL the anchor's, Sets every set
// that supplied one, the anchor first -- or NotFound.
type ImageSetAnswer struct {
	Provider  string           `json:"provider,omitempty"`
	SetID     string           `json:"setID,omitempty"`
	Title     string           `json:"title,omitempty"`
	Creator   string           `json:"creator,omitempty"`
	URL       string           `json:"url,omitempty"`
	UpdatedAt *time.Time       `json:"updatedAt,omitempty"`
	Reason    string           `json:"reason,omitempty"`
	NotFound  bool             `json:"notFound,omitempty"`
	Images    []ImageSetImage  `json:"images,omitempty"`
	Sets      []ImageSetSource `json:"sets,omitempty"`
	CheckedAt time.Time        `json:"checkedAt"`
}

// ImageSetRecord is one item's record in clustarr-image-sets, keyed
// events.RecordKey(item UID): the loop's request (Inputs) and the worker's
// Answer.
type ImageSetRecord struct {
	RecordHeader
	Inputs ImageSetInputs  `json:"inputs"`
	Answer *ImageSetAnswer `json:"answer,omitempty"`
}

// Schema implements Payload and is RecordHeader.Schema on every value.
func (ImageSetRecord) Schema() string { return "catalog.ImageSets.v1" }
