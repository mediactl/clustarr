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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Condition types reported on an ImportList.
const (
	// ImportListConditionReady is True when the list is configured and reachable.
	ImportListConditionReady = "Ready"
	// ImportListConditionAuthenticated is True when the list's credentials are accepted.
	ImportListConditionAuthenticated = "Authenticated"
	// ImportListConditionSynced is True when the last sync completed.
	ImportListConditionSynced = "Synced"
)

// SyncLevel says what happens to catalog items that have fallen off the list.
//
// +kubebuilder:validation:Enum=disabled;logOnly;keepAndUnmonitor;removeAndKeep;removeAndDelete
type SyncLevel string

// Sync levels.
const (
	SyncLevelDisabled         SyncLevel = "disabled"
	SyncLevelLogOnly          SyncLevel = "logOnly"
	SyncLevelKeepAndUnmonitor SyncLevel = "keepAndUnmonitor"
	SyncLevelRemoveAndKeep    SyncLevel = "removeAndKeep"
	SyncLevelRemoveAndDelete  SyncLevel = "removeAndDelete"
)

// TraktListType is the kind of Trakt list being followed.
//
// +kubebuilder:validation:Enum=watchlist;list;collection;popular;trending
type TraktListType string

// Trakt list types.
const (
	TraktListTypeWatchlist  TraktListType = "watchlist"
	TraktListTypeList       TraktListType = "list"
	TraktListTypeCollection TraktListType = "collection"
	TraktListTypePopular    TraktListType = "popular"
	TraktListTypeTrending   TraktListType = "trending"
)

// CustomListFormat is the wire format a custom list is served in.
//
// +kubebuilder:validation:Enum=json;rss
type CustomListFormat string

// Custom list formats.
const (
	CustomListFormatJSON CustomListFormat = "json"
	CustomListFormatRSS  CustomListFormat = "rss"
)

// ArrKind is the *arr flavour an ArrList points at.
//
// +kubebuilder:validation:Enum=radarr;sonarr;lidarr;readarr;clustarr
type ArrKind string

// Arr kinds.
const (
	ArrKindRadarr   ArrKind = "radarr"
	ArrKindSonarr   ArrKind = "sonarr"
	ArrKindLidarr   ArrKind = "lidarr"
	ArrKindReadarr  ArrKind = "readarr"
	ArrKindClustarr ArrKind = "clustarr"
)

// DeviceAuthState is where a device-code authorization flow has got to.
//
// +kubebuilder:validation:Enum=none;pending;authorized;expired
type DeviceAuthState string

// Device auth states.
const (
	DeviceAuthStateNone       DeviceAuthState = "none"
	DeviceAuthStatePending    DeviceAuthState = "pending"
	DeviceAuthStateAuthorized DeviceAuthState = "authorized"
	DeviceAuthStateExpired    DeviceAuthState = "expired"
)

// TraktList follows a list on Trakt.
type TraktList struct {
	// ListType is the kind of Trakt list being followed.
	// +required
	ListType TraktListType `json:"listType"`

	// Username is the Trakt user the list belongs to.
	// +optional
	Username string `json:"username,omitempty"`

	// ListSlug is the slug of a user list, for listType "list".
	// +optional
	ListSlug string `json:"listSlug,omitempty"`

	// Limit caps how many entries are taken from the list.
	// +optional
	// +kubebuilder:validation:Minimum=1
	Limit int32 `json:"limit,omitempty"`
}

// PlexAccounts says whose watchlists a Plex list follows.
// +kubebuilder:validation:Enum=own;managed
type PlexAccounts string

// Whose watchlists a Plex list follows.
const (
	// PlexAccountsOwn is the watchlist of the account the list's token is.
	PlexAccountsOwn PlexAccounts = "own"
	// PlexAccountsManaged is the watchlists of the managed members of the
	// Plex Home the token's account is of.
	PlexAccountsManaged PlexAccounts = "managed"
)

// PlexWatchlist follows Plex watchlists on the token in the list's
// secretRef: the token's own account's, or those of the managed members of
// its Plex Home (the Home watchlists design, 2026-12-30). A managed member
// has no sign-in and no token of its own, and Plex lists its watchlist to
// nobody else, so the import agent asks plex.tv for each member's token on
// the list's (the profile switch a Plex app makes, which plex.tv answers a
// member of the Home for any other) and reads the watchlist with it; the
// token is kept nowhere. A member behind a PIN is switched to with the PIN
// the same Secret holds for it under pins (`name: 1234`, one entry a
// member, on lines or with commas between); with none there, or one
// plex.tv refuses, the list fails and names the member. An item such a
// list adds says whose watchlists hold it (its spec.source.requestedBy).
// +kubebuilder:validation:XValidation:rule="!has(self.members) || size(self.members) == 0 || (has(self.accounts) && self.accounts == 'managed')",message="members names managed members of the Plex Home: it needs accounts: managed"
type PlexWatchlist struct {
	// Accounts is whose watchlists the list follows: own (the default) is
	// the token's account's, managed is those of the managed members of the
	// token's Plex Home, merged into one list.
	// +optional
	Accounts PlexAccounts `json:"accounts,omitempty"`

	// Members names the managed members whose watchlists are followed, by
	// the name the Plex Home gives each, matched without regard to case;
	// empty is every managed member, those the Home gains later included.
	// A name the Home has no managed member of fails the list.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=128
	Members []string `json:"members,omitempty"`
}

// TmdbList follows a TMDB list or a TMDB discover query.
type TmdbList struct {
	// ListID is the numeric ID of a TMDB list.
	// +optional
	ListID *string `json:"listID,omitempty"`

	// Discover is a TMDB discover query, as raw query parameters.
	// +optional
	// +kubebuilder:validation:MaxProperties=32
	Discover map[string]string `json:"discover,omitempty"`
}

// MdbList follows a list hosted on mdblist.com.
type MdbList struct {
	// URL is the mdblist list URL.
	// +required
	URL string `json:"url"`
}

// StevenLu follows the Steven Lu popular-movies feed. It has no settings.
type StevenLu struct{}

// CSVList follows a list of IMDb IDs stored in a ConfigMap.
type CSVList struct {
	// ConfigMapRef names the ConfigMap in the same namespace holding the CSV.
	// +required
	ConfigMapRef corev1.LocalObjectReference `json:"configMapRef"`
}

// CustomList follows a list feed: mdblist.com's list JSON, or an RSS feed.
type CustomList struct {
	// URL is the feed URL: for json, https://mdblist.com/lists/<user>/<slug>/json
	// (a public list, no token); for rss, a feed such as mdblist's
	// /lists/<user>/<slug>?rss=<the list's token>.
	// +required
	URL string `json:"url"`

	// Format is the wire format the feed is served in: json is mdblist's
	// list JSON (each item's TMDB, TheTVDB and IMDb ids), rss an RSS feed
	// whose items carry mdblist's show:/movie: guid or IMDb and TMDB links.
	// +optional
	// +kubebuilder:default=json
	Format CustomListFormat `json:"format,omitempty"`
}

// LetterboxdList follows a public list or watchlist on letterboxd.com. It
// has no API to read it by (Letterboxd grants its API to no personal
// project), so the import agent reads the list's own pages, and each film's
// page once for its TMDB and IMDb ids. It yields films only.
type LetterboxdList struct {
	// URL is the list's address: https://letterboxd.com/<user>/list/<slug>/
	// or https://letterboxd.com/<user>/watchlist/.
	// +required
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:XValidation:rule="self.matches('^https://letterboxd[.]com/[A-Za-z0-9_-]+/(list/[A-Za-z0-9_-]+|watchlist)/?$')",message="url is a letterboxd.com list or watchlist: https://letterboxd.com/<user>/list/<slug>/ or https://letterboxd.com/<user>/watchlist/"
	URL string `json:"url"`
}

// LLMList adds the titles a language model answers a prompt with (the
// recommendations design, 2026-12-16, §14), shown the watch history of the
// Plex server's people. Grounded (the default), the model chooses from the
// titles TMDB recommends beside what they watched that the library lacks,
// and can name nothing else; freeform, it names titles of its own, and each
// is looked up by title and year, one that is not found dropped. The model
// is any OpenAI-compatible chat completions API: secretRef's apiKey, when
// set, is its bearer token.
// +kubebuilder:validation:XValidation:rule="!has(self.ignoreHistory) || !self.ignoreHistory || (has(self.freeform) && self.freeform)",message="ignoreHistory needs freeform: a grounded list chooses from what the history recommends"
type LLMList struct {
	// Prompt is what the list is for, in a sentence or a few: "cozy
	// mysteries", "what we should watch on a family night".
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4000
	Prompt string `json:"prompt"`

	// Users are the plex.tv usernames whose watch history the model is
	// shown, merged, matched without regard to case; empty is the server
	// owner's.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=128
	Users []string `json:"users,omitempty"`

	// Freeform lets the model name titles of its own rather than choose
	// from those the history recommends.
	// +optional
	Freeform bool `json:"freeform,omitempty"`

	// IgnoreHistory shows a freeform model only the prompt.
	// +optional
	IgnoreHistory bool `json:"ignoreHistory,omitempty"`

	// Limit is how many titles of each kind the list adds, best first.
	// +optional
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=50
	Limit int32 `json:"limit,omitempty"`

	// URL is the API server's root, without /v1
	// ("http://llama-swap.llama-swap.svc.cluster.local:8080"); empty is the
	// import agent's default.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^https?://`
	URL string `json:"url,omitempty"`

	// Model is the model asked; empty is the import agent's default.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Model string `json:"model,omitempty"`
}

// RecommendedList adds the titles the server lacks that the recommender
// (the recommender design, 2026-12-16, §10) found for one person: those of
// the catalog, movies and series, that nothing they watched rules out, that
// their share lets them play and that their taste scores at MinScore or
// more. The recommend agent keeps the person's wants; this list adds those
// at the bar, and the usual search and download follow. One list for each
// person, so their wants can be seen, paused or removed apart from anyone
// else's. It reads no Secret.
type RecommendedList struct {
	// User is the person's name as a PlexCollection's spec.recommended.users
	// names them: their plex.tv username, or the name the owner's Plex Home
	// gives a member that has none, matched without regard to case.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`\S`
	User string `json:"user"`

	// MinScore is the lowest steadied score a title is added at, in tenths
	// of a point: 80 is 8.0, the owner's bar, and there is no upper limit
	// but the scale's 100. The recommender keeps nothing under 7.0, so a
	// bar under 70 adds what 70 does.
	// +optional
	// +kubebuilder:default=80
	// +kubebuilder:validation:Minimum=60
	// +kubebuilder:validation:Maximum=100
	MinScore int32 `json:"minScore,omitempty"`
}

// ListCollection keeps a Plex collection of the list's titles that are in
// the library (the recommendations design, 2026-12-16, §12): a normal
// collection in each Plex section that holds any of them, of that
// section's, kept by the manager after every sync and deleted with the
// list or this field. It needs the manager's Plex server
// (manager.plexUsers).
type ListCollection struct {
	// Title is the collection's title in Plex; empty is the list's name.
	// +optional
	// +kubebuilder:validation:MaxLength=128
	Title string `json:"title,omitempty"`

	// Summary is the collection's summary in Plex.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Summary string `json:"summary,omitempty"`

	// Visibility is where Plex promotes the collection; absent, nowhere.
	// +optional
	Visibility *PlexVisibility `json:"visibility,omitempty"`
}

// ArrList follows the library of another *arr instance, including another
// Clustarr.
type ArrList struct {
	// BaseURL is the instance's base URL.
	// +required
	BaseURL string `json:"baseURL"`

	// Kind is the *arr flavour being followed.
	// +required
	Kind ArrKind `json:"kind"`
}

// ListDefaults are applied to every catalog item this list adds.
type ListDefaults struct {
	// QualityProfileRef is the QualityProfile added items are ranked against.
	// +required
	QualityProfileRef string `json:"qualityProfileRef"`

	// RootFolderRef is the RootFolder an item this list adds is created
	// under. It places an item once: a sync keeps the root folder an item
	// already has, so a series its classification routed to the anime root,
	// or one moved by hand, is not taken back, and changing this moves
	// nothing the list added before.
	// +required
	RootFolderRef string `json:"rootFolderRef"`

	// DelayProfileRef pins a DelayProfile on added items.
	// +optional
	DelayProfileRef *string `json:"delayProfileRef,omitempty"`

	// Monitored is the monitored flag put on added items.
	// +optional
	// +kubebuilder:default=true
	Monitored *bool `json:"monitored,omitempty"`

	// MonitorNewItems is the monitorNewItems mode put on added parents.
	// +optional
	// +kubebuilder:default=all
	MonitorNewItems MonitorNewItemsMode `json:"monitorNewItems,omitempty"`

	// MinimumAvailability is the minimum availability put on added movies.
	// +optional
	// +kubebuilder:default=released
	MinimumAvailability MinimumAvailability `json:"minimumAvailability,omitempty"`

	// SeriesType is the series type put on added series.
	// +optional
	// +kubebuilder:default=standard
	SeriesType SeriesType `json:"seriesType,omitempty"`

	// SeasonFolder is the season-folder flag put on added series.
	// +optional
	// +kubebuilder:default=true
	SeasonFolder *bool `json:"seasonFolder,omitempty"`

	// SearchOnAdd searches for an item as soon as the list adds it.
	// +optional
	// +kubebuilder:default=true
	SearchOnAdd *bool `json:"searchOnAdd,omitempty"`

	// Tags are applied to every item the list adds.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	Tags []string `json:"tags,omitempty"`
}

// ListLibraries sort what a list adds into the library it belongs in --
// Movies, TV Shows or Anime -- each with a switch, a root folder and a
// quality profile over spec.defaults' (owner, 2026-12-08: "allow
// categorizing the media to import and selecting the correct root folder and
// quality profile per library"). When TV or Anime is switched off, or
// Anime names its own root folder, a series is sorted before it is added,
// by its metadata and the rule the catalog's anime classification uses
// (TheTVDB's genre "Anime"): an anime is then created under the Anime
// library's root folder with its profile, and the anime defaults of the
// root folder it would otherwise be created under do not apply to it; a
// series whose metadata the gateway cannot answer is not added until it
// can. Otherwise an anime is created as TV's, and moved by that root
// folder's anime defaults as any anime is. A film is not sorted: an anime
// film stays in Movies, as a root folder's anime defaults keep it
// (RootFolder defaults.anime.rootFolderRef).
//
// +kubebuilder:validation:XValidation:rule="!has(self.anime) || !has(self.anime.qualityProfileRef) || has(self.anime.rootFolderRef)",message="libraries.anime names a quality profile only with its root folder: without one an anime takes its root folder's anime defaults"
type ListLibraries struct {
	// Movies is where a film the list adds goes.
	// +optional
	Movies *ListLibrary `json:"movies,omitempty"`

	// TV is where a series the list adds goes when its metadata is not anime.
	// Its root folder is a series root folder that is not an anime root.
	// +optional
	TV *ListLibrary `json:"tv,omitempty"`

	// Anime is where a series the list adds goes when its metadata is anime.
	// Its root folder is an anime root (a series root folder whose default
	// series type is anime); the series takes the anime series type. With
	// no root folder an anime goes where TV's would, its root folder's anime
	// defaults then moving it as they move any anime.
	// +optional
	Anime *ListLibrary `json:"anime,omitempty"`
}

// ListLibrary is one library's share of a list: whether the list adds what
// belongs in it, and where.
type ListLibrary struct {
	// Enabled adds what belongs in this library. Off, the list adds none of
	// it and only records it as listed, so another list still sees it
	// wanted.
	// +optional
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled,omitempty"`

	// RootFolderRef is the root folder this library's items are added
	// under. Empty: the list's default (for Anime, TV Shows').
	// +optional
	RootFolderRef string `json:"rootFolderRef,omitempty"`

	// QualityProfileRef is the quality profile this library's items are
	// added with. Empty: the list's default (for Anime, its root folder's).
	// +optional
	QualityProfileRef string `json:"qualityProfileRef,omitempty"`
}

// ListedMetadata is what a list puts on every catalog item it names --
// one it added and one that was in the library already, by hand, by a scan
// or by another list -- so the list's items can be told apart afterwards:
// a smart Plex collection filters on a tag (cluster-plex writes an item's
// spec.tags as its Plex labels), and a label is selectable with kubectl
// (owner, 2026-11-17: "import lists should be able to add additional tags
// and metadata to each item. This way it's easy to bundle them back into a
// collection"). ListDefaults, by contrast, are an added item's first
// values and only the list's own additions take them.
//
// The ImportList controller applies it at each sync under a field manager
// of the list's own (k8s.ManagerImportListed), so two lists naming one item
// each keep their own entries, and takes it off an item the list no longer
// names, when the block changes, and when the list is deleted
// (ImportListFinalizerListed). A disabled list keeps what it put.
//
// +kubebuilder:validation:XValidation:rule="!has(self.labels) || self.labels.all(k, !k.contains('clustarr.io/') && !k.contains('kubernetes.io/') && !k.contains('k8s.io/'))",message="labels may not use a clustarr.io, kubernetes.io or k8s.io key: those are read as instructions"
// +kubebuilder:validation:XValidation:rule="!has(self.annotations) || self.annotations.all(k, !k.contains('clustarr.io/') && !k.contains('kubernetes.io/') && !k.contains('k8s.io/'))",message="annotations may not use a clustarr.io, kubernetes.io or k8s.io key: those are read as instructions"
type ListedMetadata struct {
	// Tags are joined to the item's spec.tags. A tag is free text, shown
	// in Plex as written ("Criterion Collection").
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=63
	Tags []string `json:"tags,omitempty"`

	// Labels are set on the item's metadata.labels. Keys and values follow
	// Kubernetes' label syntax; a list whose labels do not marks nothing,
	// and status.lastError says why.
	// +optional
	// +kubebuilder:validation:MaxProperties=16
	Labels map[string]string `json:"labels,omitempty"`

	// Annotations are set on the item's metadata.annotations.
	// +optional
	// +kubebuilder:validation:MaxProperties=16
	Annotations map[string]string `json:"annotations,omitempty"`
}

// ImportListFinalizerListed is the ImportList controller's on a list that
// carries spec.listed, or did: before the list goes, what it put on its
// items is taken off them.
const ImportListFinalizerListed = "catalog.clustarr.io/listed-items"

// DeviceAuth tracks a device-code authorization flow, as Trakt and Plex use.
type DeviceAuth struct {
	// State is where the flow has got to.
	// +optional
	// +kubebuilder:default=none
	State DeviceAuthState `json:"state,omitempty"`

	// UserCode is the code the user types at the verification URL.
	// +optional
	UserCode string `json:"userCode,omitempty"`

	// VerificationURL is where the user goes to approve the flow.
	// +optional
	VerificationURL string `json:"verificationURL,omitempty"`

	// ExpiresAt is when the user code stops being accepted.
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`

	// TokenExpiresAt is when the granted access token expires.
	// +optional
	TokenExpiresAt *metav1.Time `json:"tokenExpiresAt,omitempty"`
}

// ImportListSpec defines the desired state of ImportList.
//
// +kubebuilder:validation:XValidation:rule="(has(self.trakt) ? 1 : 0) + (has(self.plex) ? 1 : 0) + (has(self.tmdb) ? 1 : 0) + (has(self.mdblist) ? 1 : 0) + (has(self.stevenLu) ? 1 : 0) + (has(self.imdbCSV) ? 1 : 0) + (has(self.custom) ? 1 : 0) + (has(self.arr) ? 1 : 0) + (has(self.letterboxd) ? 1 : 0) + (has(self.llm) ? 1 : 0) + (has(self.recommended) ? 1 : 0) == 1",message="exactly one of trakt, plex, tmdb, mdblist, stevenLu, imdbCSV, custom, arr, letterboxd, llm or recommended must be set"
//
// A list may name only kinds its provider can yield (gap-fix ruling R-10):
// such a list is refused at admission, not skipped at sync time. The table
// is app/import/worker/importlist.YieldableKinds', and
// app/import/controller/importlist's TestAdmissionMatchesYieldableKinds holds
// the admission rules to it for every provider and kind.
//
// +kubebuilder:validation:XValidation:rule="!(has(self.trakt) || has(self.plex) || has(self.tmdb) || has(self.mdblist) || has(self.imdbCSV)) || self.kinds.all(k, k == 'movie' || k == 'series')",message="trakt, plex, tmdb, mdblist and imdbCSV lists yield only movie and series"
// +kubebuilder:validation:XValidation:rule="!has(self.stevenLu) || self.kinds.all(k, k == 'movie')",message="a stevenLu list yields only movie"
// +kubebuilder:validation:XValidation:rule="!has(self.letterboxd) || self.kinds.all(k, k == 'movie')",message="a letterboxd list yields only movie"
// +kubebuilder:validation:XValidation:rule="!has(self.llm) || self.kinds.all(k, k == 'movie' || k == 'series')",message="an llm list yields only movie and series"
// +kubebuilder:validation:XValidation:rule="!has(self.recommended) || self.kinds.all(k, k == 'movie' || k == 'series')",message="a recommended list yields only movie and series"
// +kubebuilder:validation:XValidation:rule="!(has(self.llm) || has(self.recommended)) || !has(self.syncLevel) || self.syncLevel == 'disabled' || self.syncLevel == 'logOnly'",message="an llm or recommended list only adds: a title leaves it once the library has it, so syncLevel is disabled or logOnly"
// +kubebuilder:validation:XValidation:rule="!has(self.collection) || self.kinds.exists(k, k == 'movie' || k == 'series')",message="a collection holds the list's movies and series, and the list yields neither"
// +kubebuilder:validation:XValidation:rule="!has(self.arr) || self.kinds.all(k, self.arr.kind == 'clustarr' || (self.arr.kind == 'radarr' && k == 'movie') || (self.arr.kind == 'sonarr' && k == 'series') || (self.arr.kind == 'lidarr' && k == 'album') || (self.arr.kind == 'readarr' && (k == 'book' || k == 'audiobook')))",message="an arr list yields only its instance's kinds: radarr movie, sonarr series, lidarr album, readarr book or audiobook, clustarr any"
type ImportListSpec struct {
	// Kinds are the catalog kinds this list may add.
	// +required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=6
	// +kubebuilder:validation:items:Enum=movie;series;album;book;audiobook;comic
	Kinds []string `json:"kinds"`

	// Enabled turns the list on or off without deleting it.
	// +optional
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled,omitempty"`

	// AutomaticAdd adds items as they appear; when false the list is only reported.
	// +optional
	// +kubebuilder:default=true
	AutomaticAdd *bool `json:"automaticAdd,omitempty"`

	// RefreshInterval is how often the list is polled, as written, 15s at the
	// least. Unset it is 2m for plex and for a custom list of a Plex watchlist
	// feed, 12h for trakt, tmdb and mdblist, 6h for custom, imdbCSV and llm,
	// 15m for arr, 1h for recommended, 24h for stevenLu and letterboxd. A plex
	// or custom list is asked whether it changed and synced at once when it
	// did, besides a full sync every 6h or, when longer, every interval; any
	// other list is read whole at each poll.
	// +optional
	// +kubebuilder:validation:XValidation:rule="duration(self) == duration('0s') || duration(self) >= duration('15s')",message="refreshInterval is 15s at the least"
	RefreshInterval metav1.Duration `json:"refreshInterval,omitempty"`

	// SecretRef names a Secret in the same namespace holding the credentials.
	// +optional
	SecretRef *corev1.LocalObjectReference `json:"secretRef,omitempty"`

	// Trakt follows a list on Trakt.
	// +optional
	Trakt *TraktList `json:"trakt,omitempty"`

	// Plex follows Plex watchlists on the secretRef's token: the token's
	// own account's, or those of the managed members of its Plex Home.
	// +optional
	Plex *PlexWatchlist `json:"plex,omitempty"`

	// Tmdb follows a TMDB list or discover query.
	// +optional
	Tmdb *TmdbList `json:"tmdb,omitempty"`

	// Mdblist follows a list hosted on mdblist.com.
	// +optional
	Mdblist *MdbList `json:"mdblist,omitempty"`

	// StevenLu follows the Steven Lu popular-movies feed.
	// +optional
	StevenLu *StevenLu `json:"stevenLu,omitempty"`

	// ImdbCSV follows a list of IMDb IDs stored in a ConfigMap.
	// +optional
	ImdbCSV *CSVList `json:"imdbCSV,omitempty"`

	// Custom follows an arbitrary JSON or RSS feed.
	// +optional
	Custom *CustomList `json:"custom,omitempty"`

	// Arr follows the library of another *arr instance.
	// +optional
	Arr *ArrList `json:"arr,omitempty"`

	// Letterboxd follows a public list or watchlist on letterboxd.com.
	// +optional
	Letterboxd *LetterboxdList `json:"letterboxd,omitempty"`

	// LLM adds the titles a language model answers a prompt with, shown
	// the watch history of the Plex server's people.
	// +optional
	LLM *LLMList `json:"llm,omitempty"`

	// Recommended adds the titles the server lacks that the recommender
	// found for one person, whose taste scores them at the list's bar.
	// +optional
	Recommended *RecommendedList `json:"recommended,omitempty"`

	// Defaults are applied to every catalog item this list adds.
	// +required
	Defaults ListDefaults `json:"defaults"`

	// Libraries sort the films and series the list adds into Movies, TV
	// Shows and Anime, each with a switch, a root folder and a quality
	// profile over Defaults'. Absent adds every entry with Defaults'.
	// +optional
	Libraries *ListLibraries `json:"libraries,omitempty"`

	// Listed is put on every item the list names, whoever added it, and
	// taken off when the list no longer names it.
	// +optional
	Listed *ListedMetadata `json:"listed,omitempty"`

	// Collection keeps a Plex collection of the list's movies and series
	// that are in the library, in each section that holds them.
	// +optional
	Collection *ListCollection `json:"collection,omitempty"`

	// SyncLevel says what happens to items that have fallen off the list.
	// An llm or recommended list lists what the library lacks, so a title
	// falls off it by being downloaded: such a list is disabled or logOnly.
	// +optional
	// +kubebuilder:default=logOnly
	SyncLevel SyncLevel `json:"syncLevel,omitempty"`
}

// ImportListStatus describes the observed state of ImportList. The list's own
// items live in the clustarr-importlist KV bucket, not here.
type ImportListStatus struct {
	// ObservedGeneration is the generation of the spec this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions represent the latest available observations of the list's state.
	// +optional
	// +listType=map
	// +listMapKey=type
	// +patchStrategy=merge
	// +patchMergeKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// LastSyncAt is when the list was last polled.
	// +optional
	LastSyncAt *metav1.Time `json:"lastSyncAt,omitempty"`

	// NextSyncAt is when the list will next be polled.
	// +optional
	NextSyncAt *metav1.Time `json:"nextSyncAt,omitempty"`

	// ItemCount is how many entries the last sync returned.
	// +optional
	ItemCount int32 `json:"itemCount,omitempty"`

	// AddedCount is how many catalog items the last sync created.
	// +optional
	AddedCount int32 `json:"addedCount,omitempty"`

	// ExcludedCount is how many entries an ImportExclusion suppressed.
	// +optional
	ExcludedCount int32 `json:"excludedCount,omitempty"`

	// RemovedCount is how many catalog items the last sync removed or unmonitored.
	// +optional
	RemovedCount int32 `json:"removedCount,omitempty"`

	// Auth tracks an in-flight device-code authorization flow.
	// +optional
	Auth *DeviceAuth `json:"auth,omitempty"`

	// LastError is the most recent sync error.
	// +optional
	LastError string `json:"lastError,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,shortName=il,categories=clustarr;catalog
// +kubebuilder:printcolumn:name="Enabled",type=boolean,JSONPath=`.spec.enabled`
// +kubebuilder:printcolumn:name="Sync",type=string,JSONPath=`.spec.syncLevel`
// +kubebuilder:printcolumn:name="Items",type=integer,JSONPath=`.status.itemCount`
// +kubebuilder:printcolumn:name="Added",type=integer,JSONPath=`.status.addedCount`
// +kubebuilder:printcolumn:name="Last Sync",type=date,JSONPath=`.status.lastSyncAt`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// ImportList is a remote list of desired media that catalog keeps the
// catalog in step with.
type ImportList struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ImportListSpec   `json:"spec,omitempty"`
	Status ImportListStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true

// ImportListList contains a list of ImportList.
type ImportListList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ImportList `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ImportList{}, &ImportListList{})
}
