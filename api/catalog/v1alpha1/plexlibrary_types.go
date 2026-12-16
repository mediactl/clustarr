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
)

// PlexLibraryType is a Plex library's type.
// +kubebuilder:validation:Enum=Movie;Show;Music
type PlexLibraryType string

const (
	PlexLibraryMovie PlexLibraryType = "Movie"
	PlexLibraryShow  PlexLibraryType = "Show"
	PlexLibraryMusic PlexLibraryType = "Music"
)

// PlexLibraryMode is where a library's rows come from.
// +kubebuilder:validation:Enum=Projected;Native
type PlexLibraryMode string

const (
	// PlexLibraryProjected is a library whose rows cluster-plex writes
	// from what clustarr posts, matched on clustarr's provider.
	PlexLibraryProjected PlexLibraryMode = "Projected"
	// PlexLibraryNative is a library Plex scans itself, on one of its own
	// agents.
	PlexLibraryNative PlexLibraryMode = "Native"
)

// PlexAgent is a library's metadata agent.
// +kubebuilder:validation:Enum=Clustarr;PlexMovie;PlexTVSeries;PlexMusic;PlexMusicNFO
type PlexAgent string

const (
	// PlexAgentClustarr is clustarr's own provider for the library's type,
	// served by the ui (ui/plex).
	PlexAgentClustarr     PlexAgent = "Clustarr"
	PlexAgentPlexMovie    PlexAgent = "PlexMovie"
	PlexAgentPlexTVSeries PlexAgent = "PlexTVSeries"
	PlexAgentPlexMusic    PlexAgent = "PlexMusic"
	// PlexAgentPlexMusicNFO reads a music library's .nfo files
	// (tv.plex.agents.nfo.music).
	PlexAgentPlexMusicNFO PlexAgent = "PlexMusicNFO"
)

// PlexLibrarySettings is a library's own settings, each a field.
type PlexLibrarySettings struct {
	// SeasonTitles shows a season's title where its agent has one
	// (useSeasonTitles). A show library only; cluster-plex turns it on
	// when unset.
	// +optional
	SeasonTitles *bool `json:"seasonTitles,omitempty"`
}

// PlexLibrarySpec is one Plex library.
// +kubebuilder:validation:XValidation:rule="self.mode != 'Projected' || (self.agent == 'Clustarr' && self.type != 'Music')",message="a Projected library is a Movie or Show library on the Clustarr agent"
// +kubebuilder:validation:XValidation:rule="self.mode != 'Native' || self.agent != 'Clustarr'",message="a Native library is on one of Plex's agents"
// +kubebuilder:validation:XValidation:rule="self.agent == 'Clustarr' || (self.type == 'Movie' && self.agent == 'PlexMovie') || (self.type == 'Show' && self.agent == 'PlexTVSeries') || (self.type == 'Music' && self.agent in ['PlexMusic', 'PlexMusicNFO'])",message="the agent is not one for the library's type"
// +kubebuilder:validation:XValidation:rule="!has(self.formerTitles) || !(self.title in self.formerTitles)",message="a former title is not the title"
// +kubebuilder:validation:XValidation:rule="!has(self.settings) || !has(self.settings.seasonTitles) || self.type == 'Show'",message="seasonTitles is a Show library's"
type PlexLibrarySpec struct {
	// Title is the library's name in Plex. A section of this title, or of
	// a former one, is adopted, never made twice.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	Title string `json:"title"`

	// FormerTitles are names the section had: one found under one is
	// renamed to Title.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=255
	FormerTitles []string `json:"formerTitles,omitempty"`

	Type PlexLibraryType `json:"type"`

	// +optional
	// +kubebuilder:default=Projected
	Mode PlexLibraryMode `json:"mode,omitempty"`

	Agent PlexAgent `json:"agent"`

	// Language is the library's metadata language.
	// +optional
	// +kubebuilder:default="en-US"
	// +kubebuilder:validation:Pattern=`^[a-z]{2,3}(-[A-Z]{2})?$`
	Language string `json:"language,omitempty"`

	// RootFolderRefs name the RootFolders the library shows; cluster-plex
	// maps their paths to its mounts.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	RootFolderRefs []string `json:"rootFolderRefs"`

	// SwitchAgent moves a section found on another agent onto Agent and
	// refreshes it. Off, the difference is reported (Drifted).
	// +optional
	SwitchAgent bool `json:"switchAgent,omitempty"`

	// +optional
	Settings *PlexLibrarySettings `json:"settings,omitempty"`
}

// PlexLibraryStatus is the manager's, written from cluster-plex's answer.
type PlexLibraryStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// SectionKey is the library's section in Plex.
	// +optional
	SectionKey string `json:"sectionKey,omitempty"`

	// Agent is the agent Plex's section is on.
	// +optional
	Agent string `json:"agent,omitempty"`

	// Locations are the section's folders as Plex sees them.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=16
	Locations []string `json:"locations,omitempty"`

	// +optional
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,shortName=plib,categories=clustarr;catalog
// +kubebuilder:printcolumn:name="Title",type=string,JSONPath=`.spec.title`
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Agent",type=string,JSONPath=`.spec.agent`
// +kubebuilder:printcolumn:name="Section",type=string,JSONPath=`.status.sectionKey`
// +kubebuilder:printcolumn:name="Applied",type=string,JSONPath=`.status.conditions[?(@.type=="Applied")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// PlexLibrary is one of the Plex server's libraries, declared in clustarr
// and applied by cluster-plex (ADR-0032). The manager writes its status.
type PlexLibrary struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   PlexLibrarySpec   `json:"spec,omitempty"`
	Status PlexLibraryStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true

// PlexLibraryList contains a list of PlexLibrary.
type PlexLibraryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PlexLibrary `json:"items"`
}

func init() {
	SchemeBuilder.Register(&PlexLibrary{}, &PlexLibraryList{})
}
