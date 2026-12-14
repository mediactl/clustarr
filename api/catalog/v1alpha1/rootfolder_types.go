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

// Condition types reported on a RootFolder.
const (
	// RootFolderConditionReady is True when the folder exists and is writable.
	RootFolderConditionReady = "Ready"
	// RootFolderConditionDiskSpaceOK is True while free space is above minFreeBytes.
	RootFolderConditionDiskSpaceOK = "DiskSpaceOK"
)

// RootFolderKind is the media kind a root folder stores.
//
// +kubebuilder:validation:Enum=movie;series;music;book;audiobook;comic
type RootFolderKind string

// Root folder kinds.
const (
	RootFolderKindMovie     RootFolderKind = "movie"
	RootFolderKindSeries    RootFolderKind = "series"
	RootFolderKindMusic     RootFolderKind = "music"
	RootFolderKindBook      RootFolderKind = "book"
	RootFolderKindAudiobook RootFolderKind = "audiobook"
	RootFolderKindComic     RootFolderKind = "comic"
)

// NamingDialect is the on-disk layout convention a media server expects.
//
// +kubebuilder:validation:Enum=jellyfin;plex;emby;kodi
type NamingDialect string

// Naming dialects.
const (
	NamingDialectJellyfin NamingDialect = "jellyfin"
	NamingDialectPlex     NamingDialect = "plex"
	NamingDialectEmby     NamingDialect = "emby"
	NamingDialectKodi     NamingDialect = "kodi"
)

// ColonReplacement says how a colon in a title is rendered on disk.
//
// +kubebuilder:validation:Enum=delete;dash;spaceDash;spaceDashSpace;smart
type ColonReplacement string

// Colon replacements.
const (
	ColonReplacementDelete         ColonReplacement = "delete"
	ColonReplacementDash           ColonReplacement = "dash"
	ColonReplacementSpaceDash      ColonReplacement = "spaceDash"
	ColonReplacementSpaceDashSpace ColonReplacement = "spaceDashSpace"
	ColonReplacementSmart          ColonReplacement = "smart"
)

// MultiEpisodeStyle says how a file covering several episodes is named.
//
// +kubebuilder:validation:Enum=extend;duplicate;repeat;scene;range;prefixedRange
type MultiEpisodeStyle string

// Multi-episode naming styles.
const (
	MultiEpisodeStyleExtend        MultiEpisodeStyle = "extend"
	MultiEpisodeStyleDuplicate     MultiEpisodeStyle = "duplicate"
	MultiEpisodeStyleRepeat        MultiEpisodeStyle = "repeat"
	MultiEpisodeStyleScene         MultiEpisodeStyle = "scene"
	MultiEpisodeStyleRange         MultiEpisodeStyle = "range"
	MultiEpisodeStylePrefixedRange MultiEpisodeStyle = "prefixedRange"
)

// Naming override token keys recognised in NamingSpec.Overrides.
const (
	NamingTokenMovieFolder     = "movieFolder"
	NamingTokenMovieFile       = "movieFile"
	NamingTokenSeriesFolder    = "seriesFolder"
	NamingTokenSeasonFolder    = "seasonFolder"
	NamingTokenEpisodeFile     = "episodeFile"
	NamingTokenAnimeFile       = "animeFile"
	NamingTokenDailyFile       = "dailyFile"
	NamingTokenArtistFolder    = "artistFolder"
	NamingTokenAlbumFolder     = "albumFolder"
	NamingTokenTrackFile       = "trackFile"
	NamingTokenAuthorFolder    = "authorFolder"
	NamingTokenBookFile        = "bookFile"
	NamingTokenAudiobookFolder = "audiobookFolder"
	NamingTokenAudiobookFile   = "audiobookFile"
	NamingTokenComicFolder     = "comicFolder"
	NamingTokenIssueFile       = "issueFile"
	// NamingTokenMultiDiscTrackFile overrides the track preset a release of
	// two or more media renders by (Lidarr's multi-disc shape, the
	// 2026-11-10 non-video libraries design's D19).
	NamingTokenMultiDiscTrackFile = "multiDiscTrackFile"
)

// RootDefaults are the per-folder defaults applied to items added under this
// root folder when the item itself does not set them.
type RootDefaults struct {
	// QualityProfileRef is the default QualityProfile name.
	// +optional
	QualityProfileRef string `json:"qualityProfileRef,omitempty"`

	// TranscodeProfileRef is the default TranscodeProfile name.
	// +optional
	TranscodeProfileRef string `json:"transcodeProfileRef,omitempty"`

	// SubtitleProfileRef is the default SubtitleProfile name.
	// +optional
	SubtitleProfileRef string `json:"subtitleProfileRef,omitempty"`

	// DelayProfileRef is the default DelayProfile name.
	// +optional
	DelayProfileRef string `json:"delayProfileRef,omitempty"`

	// Monitored is the default monitored flag for new items.
	// +optional
	// +kubebuilder:default=true
	Monitored *bool `json:"monitored,omitempty"`

	// MonitorNewItems is the default handling of newly discovered children.
	// +optional
	// +kubebuilder:default=all
	MonitorNewItems MonitorNewItemsMode `json:"monitorNewItems,omitempty"`

	// SearchOnAdd triggers a search as soon as an item is added.
	// +optional
	// +kubebuilder:default=true
	SearchOnAdd *bool `json:"searchOnAdd,omitempty"`

	// MinimumAvailability is the default minimum availability for movies.
	// +optional
	// +kubebuilder:default=released
	MinimumAvailability MinimumAvailability `json:"minimumAvailability,omitempty"`

	// SeriesType is the default series type for series added here.
	// +optional
	// +kubebuilder:default=standard
	SeriesType SeriesType `json:"seriesType,omitempty"`

	// Anime are the defaults an item under this folder takes once its
	// metadata shows it is anime: a series by TVDB genre "Anime", a movie by
	// TMDB genre "Animation" (or "Anime") with Japanese as its original
	// language. The Series and Movie reconcilers apply them once and record
	// status.classification. Unset: no detection.
	// +optional
	Anime *AnimeDefaults `json:"anime,omitempty"`

	// SeasonFolder is the default season-folder flag for series added here.
	// +optional
	// +kubebuilder:default=true
	SeasonFolder *bool `json:"seasonFolder,omitempty"`

	// Tags are applied to every item added under this root folder.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	Tags []string `json:"tags,omitempty"`

	// Region is the Audible marketplace an audiobook root's Add New searches
	// and an audiobook added under it takes (2026-11-10 design §4.8); unset
	// reads as us. Ignored for every other kind.
	// +optional
	Region AudiobookRegion `json:"region,omitempty"`
}

// AnimeDefaults are what an anime series or movie is moved to on
// classification (docs/superpowers/specs/2026-10-06-anime-dual-audio-design.md §4).
type AnimeDefaults struct {
	// QualityProfileRef is the profile an anime series or movie is moved to.
	// +kubebuilder:validation:MinLength=1
	QualityProfileRef string `json:"qualityProfileRef"`

	// SeriesType is the series type an anime series is moved to; a movie
	// has none, so a movie folder's value is unused.
	// +optional
	// +kubebuilder:default=anime
	SeriesType SeriesType `json:"seriesType,omitempty"`

	// RootFolderRef is the RootFolder an anime series is moved to on
	// classification, with the profile and the type (anime library design,
	// 2026-11-25, §2): an anime root (RootFolderSpec.AnimeRoot), which is
	// what puts the series in the Anime library rather than TV Shows. It is
	// applied before the series has an episode, so nothing is searched or
	// imported under this folder first. A series is not classified while
	// the folder it names is missing or is no anime root. Unset moves an
	// anime nowhere; a movie root sets none, anime films staying with the
	// other films.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	RootFolderRef string `json:"rootFolderRef,omitempty"`
}

// AnimeRoot reports whether s is an anime root: a series folder whose
// default series type is anime. The root folder a Series is stored under
// decides its library -- Anime under an anime root, TV Shows under any
// other -- in Plex, whose libraries are folders, and in the ui alike
// (anime library design, 2026-11-25, §1).
func (s RootFolderSpec) AnimeRoot() bool {
	return s.Kind == RootFolderKindSeries && s.Defaults.SeriesType == SeriesTypeAnime
}

// NamingSpec controls how catalog lays files out under the root folder.
type NamingSpec struct {
	// Dialect is the media-server layout convention to follow.
	// +optional
	// +kubebuilder:default=jellyfin
	Dialect NamingDialect `json:"dialect,omitempty"`

	// ColonReplacement says how colons in titles are rendered on disk.
	// +optional
	// +kubebuilder:default=smart
	ColonReplacement ColonReplacement `json:"colonReplacement,omitempty"`

	// MultiEpisodeStyle says how multi-episode files are named.
	// +optional
	// +kubebuilder:default=prefixedRange
	MultiEpisodeStyle MultiEpisodeStyle `json:"multiEpisodeStyle,omitempty"`

	// Overrides replaces individual naming tokens of the dialect. Recognised
	// keys are movieFolder, movieFile, seriesFolder, seasonFolder, episodeFile,
	// animeFile, dailyFile, artistFolder, albumFolder, trackFile,
	// multiDiscTrackFile (the track preset of a release with two or more
	// media), authorFolder, bookFile, audiobookFolder, audiobookFile,
	// comicFolder and issueFile.
	// +optional
	// +kubebuilder:validation:MaxProperties=17
	Overrides map[string]string `json:"overrides,omitempty"`

	// RenameFiles lets import rename a library file to its canonical
	// name whenever catalog reports it is not (status.naming). Off by
	// default: a library imported before codec tokens existed differs on
	// every file. A LibraryScan with spec.rename runs a pass regardless.
	// +optional
	// +kubebuilder:default=false
	RenameFiles *bool `json:"renameFiles,omitempty"`

	// OrganizeFolders lets the rename pass move a non-video file whose
	// canonical path lies in another folder strictly under its container's
	// folder -- an album track under its Artist's folder, a book under its
	// Author's, a part under its Audiobook's author's (the first folder of
	// the audiobook's below the root, so a part follows a book whose own
	// folder was renamed), an issue under its Comic's --
	// into that folder, creating it, with the file's sidecars, and pruning
	// the empty folders it left up to the container's folder (the 2026-11-10
	// non-video libraries design's D19; Lidarr's rename moves a track into
	// its computed album folder). Off, such a proposal is held as a folder
	// move (the 2026-09-24 naming design's D5: files only, not folders), as
	// every video file's still is. Needs renameFiles. Off by default; read
	// through OrganizeFoldersOrDefault.
	// +optional
	// +kubebuilder:default=false
	OrganizeFolders *bool `json:"organizeFolders,omitempty"`

	// RenameTranscoded lets import rename a file the transcode controller transcoded
	// (status.transcode.profileTag) to its canonical file name, in the
	// folder it is already in, so a name that described the source codec
	// ("[EAC3 5.1][h264]") does not outlive it. A canonical folder that
	// differs ("Season 03" for "Season 3") is left alone: renaming only the
	// transcoded files there would split a season. renameFiles, when on,
	// renames every file its own way instead.
	// +optional
	RenameTranscoded bool `json:"renameTranscoded,omitempty"`

	// WriteNFO has the import agent write Kodi-shape artist.nfo and
	// album.nfo files beside a music root's artists and albums, and an
	// audiobook root's authors and audiobooks, for Plex's music agent to
	// read (2026-11-10 design §8). Nil reads as true for a music or
	// audiobook root; the field is ignored for every other kind. Off plans
	// nothing and removes nothing.
	// +optional
	WriteNFO *bool `json:"writeNFO,omitempty"`
}

// RecycleBin holds deleted files for a grace period instead of unlinking them.
type RecycleBin struct {
	// Path is where deleted files are moved.
	// +optional
	// +kubebuilder:default="/data/.recycle"
	Path string `json:"path,omitempty"`

	// CleanupDays is how long a recycled file is kept before it is removed;
	// 0 disables the cleanup, keeping recycled files until removed by hand
	// (Sonarr's RecycleBinCleanupDays: RecycleBinProvider.Cleanup returns
	// early at 0). A pointer so a Go client can send that 0: with omitempty
	// it would be dropped and defaulted back to 7. Unset means 7; read it
	// through CleanupDaysOrDefault.
	// +optional
	// +kubebuilder:default=7
	// +kubebuilder:validation:Minimum=0
	CleanupDays *int32 `json:"cleanupDays,omitempty"`
}

// Perms is the ownership and mode applied to imported files and folders.
type Perms struct {
	// FileMode is the octal mode applied to imported files.
	// +optional
	// +kubebuilder:default="0664"
	// +kubebuilder:validation:Pattern=`^0[0-7]{3}$`
	FileMode string `json:"fileMode,omitempty"`

	// DirMode is the octal mode applied to created directories.
	// +optional
	// +kubebuilder:default="0775"
	// +kubebuilder:validation:Pattern=`^0[0-7]{3}$`
	DirMode string `json:"dirMode,omitempty"`

	// Group is the numeric GID imported files are chgrp'd to.
	// +optional
	Group *int64 `json:"group,omitempty"`
}

// RootFolderSpec defines the desired state of RootFolder.
// +kubebuilder:validation:XValidation:rule="!has(self.defaults) || !has(self.defaults.anime) || !has(self.defaults.anime.rootFolderRef) || self.kind == 'series'",message="defaults.anime.rootFolderRef is a series root folder's: an anime film stays under its movie root"
type RootFolderSpec struct {
	// Path is the absolute path of the root folder; it is immutable and must
	// live under /data/media/. It is a clean path: no "." or ".." segment
	// and no empty one ("//"), so "/data/media/../x" cannot pass the prefix
	// check and resolve outside the library.
	// +required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="path is immutable"
	// +kubebuilder:validation:XValidation:rule="self.startsWith('/data/media/')",message="path must start with /data/media/"
	// +kubebuilder:validation:XValidation:rule="!self.contains('/../') && !self.endsWith('/..') && !self.contains('/./') && !self.endsWith('/.') && !self.contains('//')",message="path must be clean: no '.' or '..' segment and no empty segment ('//')"
	Path string `json:"path"`

	// Kind is the media kind stored under this root folder.
	// +required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="kind is immutable"
	Kind RootFolderKind `json:"kind"`

	// Defaults are applied to items added under this root folder.
	// +optional
	Defaults RootDefaults `json:"defaults,omitempty"`

	// Naming controls the on-disk layout.
	// +optional
	Naming NamingSpec `json:"naming,omitempty"`

	// RecycleBin configures the deletion grace period.
	// +optional
	RecycleBin RecycleBin `json:"recycleBin,omitempty"`

	// MinFreeBytes is the amount of free space that must remain for imports to
	// be allowed; 0 disables the check.
	// +optional
	// +kubebuilder:default=0
	// +kubebuilder:validation:Minimum=0
	MinFreeBytes int64 `json:"minFreeBytes,omitempty"`

	// Permissions is the ownership and mode applied to imported files.
	// +optional
	Permissions Perms `json:"permissions,omitempty"`

	// ScanSchedule is a cron expression; import creates a LibraryScan per tick.
	// Empty means no periodic rescan.
	// +optional
	// +kubebuilder:validation:MaxLength=120
	ScanSchedule string `json:"scanSchedule,omitempty"`
}

// RootFolderStatus describes the observed state of RootFolder.
type RootFolderStatus struct {
	// ObservedGeneration is the generation of the spec this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions represent the latest available observations of the root folder's state.
	// +optional
	// +listType=map
	// +listMapKey=type
	// +patchStrategy=merge
	// +patchMergeKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// Accessible is true when the path exists and catalog can write to it.
	// +optional
	Accessible bool `json:"accessible,omitempty"`

	// FreeBytes is the free space on the filesystem backing the path.
	// +optional
	FreeBytes int64 `json:"freeBytes,omitempty"`

	// TotalBytes is the total size of the filesystem backing the path.
	// +optional
	TotalBytes int64 `json:"totalBytes,omitempty"`

	// UnmappedFolders lists folders under the path with no catalog item.
	// +optional
	// +kubebuilder:validation:MaxItems=200
	UnmappedFolders []string `json:"unmappedFolders,omitempty"`

	// ItemCount is the number of catalog items rooted here.
	// +optional
	ItemCount int32 `json:"itemCount,omitempty"`

	// LastScannedAt is when the folder was last walked.
	// +optional
	LastScannedAt *metav1.Time `json:"lastScannedAt,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,shortName=rf,categories=clustarr;catalog
// +kubebuilder:printcolumn:name="Kind",type=string,JSONPath=`.spec.kind`
// +kubebuilder:printcolumn:name="Path",type=string,JSONPath=`.spec.path`
// +kubebuilder:printcolumn:name="Items",type=integer,JSONPath=`.status.itemCount`
// +kubebuilder:printcolumn:name="Free",type=integer,JSONPath=`.status.freeBytes`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// RootFolder is a library location on disk that catalog items are stored under.
// +kubebuilder:validation:XValidation:rule="!has(self.spec.defaults) || !has(self.spec.defaults.anime) || !has(self.spec.defaults.anime.rootFolderRef) || self.spec.defaults.anime.rootFolderRef != self.metadata.name",message="defaults.anime.rootFolderRef names another root folder, not this one"
type RootFolder struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   RootFolderSpec   `json:"spec,omitempty"`
	Status RootFolderStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true

// RootFolderList contains a list of RootFolder.
type RootFolderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []RootFolder `json:"items"`
}

func init() {
	SchemeBuilder.Register(&RootFolder{}, &RootFolderList{})
}
