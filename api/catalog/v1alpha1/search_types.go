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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// Condition types reported on a Search.
const (
	// SearchConditionCompleted is True once every selected indexer has answered
	// or timed out.
	SearchConditionCompleted = "Completed"
	// SearchConditionFailed is True when the search could not be run at all.
	SearchConditionFailed = "Failed"
	// SearchConditionReady is True when status.results reflects spec.
	SearchConditionReady = "Ready"
)

// SearchPhase is the coarse lifecycle state of a search.
//
// +kubebuilder:validation:Enum=Pending;Running;Completed;Failed
type SearchPhase string

// Search phases.
const (
	SearchPhasePending   SearchPhase = "Pending"
	SearchPhaseRunning   SearchPhase = "Running"
	SearchPhaseCompleted SearchPhase = "Completed"
	SearchPhaseFailed    SearchPhase = "Failed"
)

// IndexerOutcomeState is how one indexer answered a search.
//
// +kubebuilder:validation:Enum=ok;timeout;error;skipped
type IndexerOutcomeState string

// Indexer outcome states.
const (
	IndexerOutcomeOK      IndexerOutcomeState = "ok"
	IndexerOutcomeTimeout IndexerOutcomeState = "timeout"
	IndexerOutcomeError   IndexerOutcomeState = "error"
	IndexerOutcomeSkipped IndexerOutcomeState = "skipped"
)

// IndexerOutcome records how one indexer fared during the search.
type IndexerOutcome struct {
	// Name is the Indexer the outcome belongs to.
	// +required
	Name string `json:"name"`

	// State is how the indexer answered.
	// +optional
	State IndexerOutcomeState `json:"state,omitempty"`

	// Count is how many releases the indexer returned.
	// +optional
	Count int32 `json:"count,omitempty"`

	// DurationMs is how long the indexer took, in milliseconds.
	// +optional
	DurationMs int32 `json:"durationMs,omitempty"`

	// Error is the error the indexer returned, if any.
	// +optional
	Error string `json:"error,omitempty"`
}

// GrabResult reports what happened to one requested grab.
type GrabResult struct {
	// GUID is the release GUID the user asked to grab.
	// +required
	GUID string `json:"guid"`

	// DownloadRef is the id of the grab entry the release became.
	// +optional
	DownloadRef string `json:"downloadRef,omitempty"`

	// Error is why the grab failed, if it did.
	// +optional
	Error string `json:"error,omitempty"`
}

// SearchSpec defines the desired state of Search.
//
// +kubebuilder:validation:XValidation:rule="(has(self.query) ? 1 : 0) + (has(self.mediaRef) ? 1 : 0) == 1",message="exactly one of query or mediaRef must be set"
// +kubebuilder:validation:XValidation:rule="!has(self.season) || (has(self.mediaRef) && (self.mediaRef.kind == 'series' || (self.mediaRef.kind == 'comic' && self.season == 1)))",message="season needs mediaRef.kind series, or comic with season 1 (the volume)"
// +kubebuilder:validation:XValidation:rule="!has(self.mediaRef) || self.mediaRef.kind != 'series' || has(self.season) || (has(self.grabBest) && self.grabBest)",message="a series search either grabs (grabBest) or names a season: an interactive search is per season"
// +kubebuilder:validation:XValidation:rule="!has(self.mediaRef) || self.mediaRef.kind != 'series' || !has(self.grabBest) || !self.grabBest || !has(self.grab) || size(self.grab) == 0",message="a series search with grabBest grabs through the series; spec.grab needs an interactive season search"
// +kubebuilder:validation:XValidation:rule="!has(self.mediaRef) || self.mediaRef.kind != 'comic' || !has(self.season) || !has(self.grabBest) || !self.grabBest || !has(self.grab) || size(self.grab) == 0",message="a comic's volume search with grabBest grabs through the comic; spec.grab needs an interactive volume search"
type SearchSpec struct {
	// Query is a free-text search term.
	// +optional
	Query *string `json:"query,omitempty"`

	// MediaRef searches for a specific catalog item, using its provider IDs.
	// +optional
	MediaRef *commonv1.MediaRef `json:"mediaRef,omitempty"`

	// Kinds restricts the search to these media kinds.
	// +optional
	// +kubebuilder:validation:MaxItems=10
	Kinds []commonv1.MediaKind `json:"kinds,omitempty"`

	// IndexerRefs restricts the search to these Indexers; empty means all
	// indexers that support interactive search.
	// +optional
	// +kubebuilder:validation:MaxItems=100
	IndexerRefs []string `json:"indexerRefs,omitempty"`

	// Categories restricts the search to these Newznab/Torznab category IDs.
	// +optional
	// +kubebuilder:validation:MaxItems=100
	Categories []int32 `json:"categories,omitempty"`

	// Limit caps how many results are kept.
	// +optional
	// +kubebuilder:default=100
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=200
	Limit int32 `json:"limit,omitempty"`

	// Grab lists the release GUIDs the user wants grabbed; the controller
	// grabs each on the item.
	// +optional
	// +kubebuilder:validation:MaxItems=50
	Grab []string `json:"grab,omitempty"`

	// Override allows grabbing results that were permanently rejected.
	// +optional
	Override bool `json:"override,omitempty"`

	// GrabBest grabs the top-ranked approved result once the results are
	// in, as the automatic search would: Readarr's and Lidarr's "search
	// monitored". A release with any rejection, temporary included, is
	// never grabbed this way, so an item already queued, downloading or at
	// cutoff is not grabbed again. The grab is grabbedBy search and not
	// manual, so the importer applies its upgrade rules. A Search on an
	// author, artist or comic passes it to each child Search.
	// +optional
	GrabBest bool `json:"grabBest,omitempty"`

	// TTL is how long the Search object lives after it completes. A Go
	// client (the UI's "search now" among them) always sends a Duration, so
	// the Search controller floors a zero (or negative) one to this default
	// rather than delete a Search the moment it answers.
	// +optional
	// +kubebuilder:default="1h"
	TTL metav1.Duration `json:"ttl,omitempty"`

	// Season narrows a series search to one season (0 is the specials). With
	// grabBest the series searches that season and grabs what it finds;
	// without it this is an interactive season search, its results in
	// status.results. With mediaRef.kind series, or comic, whose one season
	// is its volume, VolumeSearchSeason (2026-11-10 design D10, §9.4): a
	// comic search naming it is the Comic's own volume pack search -- with
	// grabBest planned by the Comic key from status.volumeSearch, without
	// it interactive -- where one naming no season fans out per Issue
	// (ContainerKind).
	// +optional
	// +kubebuilder:validation:Minimum=0
	Season *int32 `json:"season,omitempty"`
}

// VolumeSearchSeason is the one spec.season a comic Search may name: a
// Comic's volume, the season the Comic key's volume search plans
// (searchplan.VolumeNumber, which the CEL rule above restates as 1).
const VolumeSearchSeason int32 = 1

// PlannedBySeries reports a Search a container's key plans and mirrors into
// status.seasons: a series or season search with grabBest (Wave S), whose
// seasons the Series searches one at a time, grabbing what they find, the
// Search mirroring status.seasonSearch; or, since 2026-11-10 (the non-video
// design D10), a comic's volume search with grabBest -- spec.season on a
// Comic, the one season that is the volume -- which the Comic key serves
// from status.volumeSearch the same way. The name predates the Comic's
// volume search, as searchplan.SeasonView.Series does; a comic Search
// naming no season still fans out per Issue (FansOut).
func (s SearchSpec) PlannedBySeries() bool {
	if s.MediaRef == nil || !s.GrabBest {
		return false
	}
	switch s.MediaRef.Kind {
	case commonv1.MediaKindSeries:
		return true
	case commonv1.MediaKindComic:
		return s.Season != nil
	default:
		return false
	}
}

// PlannedByComic reports the Comic key's share of PlannedBySeries: a
// comic's volume search with grabBest.
func (s SearchSpec) PlannedByComic() bool {
	return s.PlannedBySeries() && s.MediaRef.Kind == commonv1.MediaKindComic
}

// FansOut reports a Search that fans out into its container's monitored
// children -- an author's books, an artist's albums, a comic's issues
// (ContainerKind) -- rather than searching the container itself. A comic's
// volume search, spec.season set, is the Comic's own: planned (grabBest,
// PlannedBySeries) or interactive, as a series' seasons are, so it never
// fans out.
func (s SearchSpec) FansOut() bool {
	return s.MediaRef != nil && ContainerKind(s.MediaRef.Kind) && s.Season == nil
}

// SearchSeason is one season of a planned series search, as the Search
// reports it.
type SearchSeason struct {
	// Number is the season number; 0 is the specials.
	// +kubebuilder:validation:Minimum=0
	Number int32 `json:"number"`
	// Phase is the season's phase, copied from the Series.
	Phase SeasonSearchPhase `json:"phase"`
	// Reason says why the season was skipped, failed or canceled.
	// +optional
	Reason SeasonSearchReason `json:"reason,omitempty"`
	// Results is how many releases the season's answer held.
	// +optional
	// +kubebuilder:validation:Minimum=0
	Results int32 `json:"results,omitempty"`
	// Approved is how many of them were approved.
	// +optional
	// +kubebuilder:validation:Minimum=0
	Approved int32 `json:"approved,omitempty"`
	// Grabbed is how many of the Series' grabs came from the season's
	// approved releases.
	// +optional
	// +kubebuilder:validation:Minimum=0
	Grabbed int32 `json:"grabbed,omitempty"`
}

// SearchChildren counts a container Search's child Searches: one per
// monitored book, album or issue of the author, artist or comic it names.
type SearchChildren struct {
	// Total is how many child Searches the container Search created.
	Total int32 `json:"total"`
	// Running is how many have not finished.
	// +optional
	Running int32 `json:"running,omitempty"`
	// Completed is how many finished with results.
	// +optional
	Completed int32 `json:"completed,omitempty"`
	// Failed is how many failed.
	// +optional
	Failed int32 `json:"failed,omitempty"`
	// Grabbed is how many grabbed a release.
	// +optional
	Grabbed int32 `json:"grabbed,omitempty"`
}

// LabelParentSearch names the container Search a child Search was created
// by. A child is owned by that Search, deleted with it, and never expires
// on its own TTL.
const LabelParentSearch = "catalog.clustarr.io/parent-search"

// MaxContainerChildren is how many of a container Search's children are
// searched at a time: a container with more monitored children wanted is
// worked through this many at once, the next after the last has finished
// (owner, 2026-12-14: a search of Hellblazer, 287 issues wanted, failed
// TooManyChildren and created nothing).
const MaxContainerChildren = 200

// MaxContainerChildrenTotal caps a container Search's fan-out altogether:
// each child is a Search of its own, kept until its parent goes, and a
// container with more monitored children wanted than this fails the Search
// and creates nothing.
const MaxContainerChildrenTotal = 2000

// ContainerKind reports whether a Search on kind fans out into its
// monitored children -- an author's books, an artist's albums, a comic's
// issues -- rather than searching for the item itself. A series is not one:
// television wants season packs, which this fan-out does not do; a series
// is searched one season at a time by the Series itself (SearchSpec.Season,
// PlannedBySeries). A comic is one only without spec.season: naming its
// volume makes the Search the Comic's own pack search (SearchSpec.FansOut
// says which).
func ContainerKind(kind commonv1.MediaKind) bool {
	switch kind {
	case commonv1.MediaKindAuthor, commonv1.MediaKindArtist, commonv1.MediaKindComic:
		return true
	default:
		return false
	}
}

// SearchStatus describes the observed state of Search.
type SearchStatus struct {
	// ObservedGeneration is the generation of the spec this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions represent the latest available observations of the search's state.
	// +optional
	// +listType=map
	// +listMapKey=type
	// +patchStrategy=merge
	// +patchMergeKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// Phase is the coarse lifecycle state of the search.
	// +optional
	Phase SearchPhase `json:"phase,omitempty"`

	// StartedAt is when the search began.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// FinishedAt is when the search finished.
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`

	// IndexerOutcomes records how each selected indexer fared.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=100
	IndexerOutcomes []IndexerOutcome `json:"indexerOutcomes,omitempty"`

	// Results is the ranked result set with the decision engine's verdicts.
	// +optional
	// +kubebuilder:validation:MaxItems=200
	Results []commonv1.ReleaseDecision `json:"results,omitempty"`

	// Grabbed reports what happened to each requested grab.
	// +optional
	// +listType=map
	// +listMapKey=guid
	// +kubebuilder:validation:MaxItems=50
	Grabbed []GrabResult `json:"grabbed,omitempty"`

	// Children counts a container Search's child Searches (author, artist
	// or comic); absent on any other Search.
	// +optional
	Children *SearchChildren `json:"children,omitempty"`

	// OtherTitles is how many of status.results, at their end, are for other
	// titles: a WrongItem, UnknownItem or UnableToParse rejection. The ui
	// collapses them; they stay so a person can override a mislabelled one.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=200
	OtherTitles int32 `json:"otherTitles,omitempty"`

	// Seasons is a planned series search's progress, one entry per season.
	// +optional
	// +listType=map
	// +listMapKey=number
	// +kubebuilder:validation:MaxItems=200
	Seasons []SearchSeason `json:"seasons,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,shortName=srch,categories=clustarr;catalog
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Results",type=integer,JSONPath=`.status.indexerOutcomes[0].count`
// +kubebuilder:printcolumn:name="Started",type=date,JSONPath=`.status.startedAt`
// +kubebuilder:printcolumn:name="Finished",type=date,JSONPath=`.status.finishedAt`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Search is a short-lived interactive search. It is deleted once spec.ttl has
// elapsed after the search completed.
type Search struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SearchSpec   `json:"spec,omitempty"`
	Status SearchStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true

// SearchList contains a list of Search.
type SearchList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Search `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Search{}, &SearchList{})
}
