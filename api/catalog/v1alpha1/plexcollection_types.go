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

// A PlexCollection is a Plex collection declared as a resource
// (docs/superpowers/specs/2026-11-10-plex-collections-design.md): a smart
// one, whose filter Plex evaluates, a normal one, whose members it names,
// or a TMDB collection's (owner, 2026-11-17), whose members are the
// library's movies of that collection -- with the presentation it states.
// cluster-plex reconciles it into Plex and is the only writer of its
// status and of its finalizer (the design's option A, owner 2026-11-10);
// its spec is the UI's, kubectl's or Terraform's. Every optional field
// left out keeps what Plex has, except on a TMDB collection, where the
// title, summary, poster and background left out are TMDB's.
//
// Only a smart collection is a filter in Plex. Plex hides a collection's
// items (settings.mode hideItems, or the library's own setting) by the
// members it stores, and a smart collection stores none, so its items are
// never hidden (2026-11-17, the same on a stock server): a collection
// whose items should hide is a normal or a TMDB one.

const (
	// PlexCollectionConditionSynced is True once Plex holds everything the
	// spec states.
	PlexCollectionConditionSynced = "Synced"

	// PlexCollectionFinalizer is cluster-plex's: it deletes the Plex
	// collection before the resource goes.
	PlexCollectionFinalizer = "clusterplex.io/plex-collection"

	// PlexCollectionStatusManager is the field manager cluster-plex writes
	// status and the finalizer under.
	PlexCollectionStatusManager = "cluster-plex"
)

// The Synced condition's reasons. Synced, Created, Adopted and
// MembersPending read True; the rest False.
const (
	PlexCollectionReasonSynced           = "Synced"
	PlexCollectionReasonCreated          = "Created"
	PlexCollectionReasonAdopted          = "Adopted"
	PlexCollectionReasonMembersPending   = "MembersPending"
	PlexCollectionReasonWaiting          = "Waiting"
	PlexCollectionReasonInvalidRule      = "InvalidRule"
	PlexCollectionReasonUnknownValue     = "UnknownValue"
	PlexCollectionReasonLibraryNotFound  = "LibraryNotFound"
	PlexCollectionReasonNotSmart         = "NotSmart"
	PlexCollectionReasonNotAdoptable     = "NotAdoptable"
	PlexCollectionReasonConflict         = "Conflict"
	PlexCollectionReasonImageUnavailable = "ImageUnavailable"
	PlexCollectionReasonPlexUnavailable  = "PlexUnavailable"
	// CatalogUnavailable: clustarr's Plex provider, which answers a TMDB
	// collection's members and presentation, could not be asked.
	PlexCollectionReasonCatalogUnavailable = "CatalogUnavailable"
)

// PlexItemType is what a collection holds, as Plex types it.
// +kubebuilder:validation:Enum=movie;show;season;episode
type PlexItemType string

const (
	PlexItemMovie   PlexItemType = "movie"
	PlexItemShow    PlexItemType = "show"
	PlexItemSeason  PlexItemType = "season"
	PlexItemEpisode PlexItemType = "episode"
)

// PlexMatch joins a level's rules: all of them, or any.
// +kubebuilder:validation:Enum=all;any
type PlexMatch string

const (
	PlexMatchAll PlexMatch = "all"
	PlexMatchAny PlexMatch = "any"
)

// PlexOperator is a filter condition's operator, in words; cluster-plex
// turns it into Plex's symbol for the field's type
// (pkg/plexfilter.Operators says which a type takes).
// +kubebuilder:validation:Enum=is;isNot;contains;doesNotContain;beginsWith;endsWith;greaterThan;lessThan;before;after;isTrue;isFalse
type PlexOperator string

const (
	PlexOpIs             PlexOperator = "is"
	PlexOpIsNot          PlexOperator = "isNot"
	PlexOpContains       PlexOperator = "contains"
	PlexOpDoesNotContain PlexOperator = "doesNotContain"
	PlexOpBeginsWith     PlexOperator = "beginsWith"
	PlexOpEndsWith       PlexOperator = "endsWith"
	PlexOpGreaterThan    PlexOperator = "greaterThan"
	PlexOpLessThan       PlexOperator = "lessThan"
	PlexOpBefore         PlexOperator = "before"
	PlexOpAfter          PlexOperator = "after"
	PlexOpIsTrue         PlexOperator = "isTrue"
	PlexOpIsFalse        PlexOperator = "isFalse"
)

// PlexCollectionMode is Plex's collection mode: how the collection and
// its items show in the library.
// +kubebuilder:validation:Enum=default;hideCollection;hideItems;showCollectionAndItems
type PlexCollectionMode string

const (
	PlexModeDefault                PlexCollectionMode = "default"
	PlexModeHideCollection         PlexCollectionMode = "hideCollection"
	PlexModeHideItems              PlexCollectionMode = "hideItems"
	PlexModeShowCollectionAndItems PlexCollectionMode = "showCollectionAndItems"
)

// PlexCollectionOrder is a normal collection's item order in Plex.
// +kubebuilder:validation:Enum=releaseDate;alphabetical
type PlexCollectionOrder string

const (
	PlexOrderReleaseDate  PlexCollectionOrder = "releaseDate"
	PlexOrderAlphabetical PlexCollectionOrder = "alphabetical"
)

// PlexCondition is one row of a filter: a field, an operator and a value.
type PlexCondition struct {
	// Field is Plex's filter key, as a library's Meta lists it: "title",
	// "genre", "show.network", "episode.audioLanguage".
	// +kubebuilder:validation:Pattern=`^[a-zA-Z]+(\.[a-zA-Z]+)?$`
	Field string `json:"field"`

	// Operator compares the field with the value.
	Operator PlexOperator `json:"operator"`

	// Value is written as a person reads it: a tag's name ("Anime"), an
	// ISO 639-1 language ("en"), a date or Plex's relative form ("-6w").
	// isTrue and isFalse take none.
	// +optional
	Value string `json:"value,omitempty"`
}

// PlexFilterRule is a top-level entry of a filter: a condition, or a group
// of conditions with a match of its own. One level of groups.
// +kubebuilder:validation:XValidation:rule="has(self.field) != has(self.match)",message="a rule is a condition (field, operator) or a group (match, rules), not both"
// +kubebuilder:validation:XValidation:rule="!has(self.field) || has(self.operator)",message="a condition needs an operator"
// +kubebuilder:validation:XValidation:rule="!has(self.match) || has(self.rules)",message="a group needs rules"
type PlexFilterRule struct {
	// Field, Operator and Value make this rule a condition (PlexCondition).
	// +optional
	// +kubebuilder:validation:Pattern=`^[a-zA-Z]+(\.[a-zA-Z]+)?$`
	Field string `json:"field,omitempty"`
	// +optional
	Operator PlexOperator `json:"operator,omitempty"`
	// +optional
	Value string `json:"value,omitempty"`

	// Match and Rules make this rule a group.
	// +optional
	Match PlexMatch `json:"match,omitempty"`
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	Rules []PlexCondition `json:"rules,omitempty"`
}

// PlexFilter is a smart collection's filter.
type PlexFilter struct {
	// Match joins the top-level rules.
	// +kubebuilder:default=all
	// +optional
	Match PlexMatch `json:"match,omitempty"`

	// Rules are the filter's conditions and groups, in order.
	// +listType=atomic
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	Rules []PlexFilterRule `json:"rules"`
}

// PlexSort is a smart collection's sort: Plex's sort key
// ("titleSort", "addedAt", "rating", "random").
type PlexSort struct {
	// +kubebuilder:validation:MinLength=1
	Field string `json:"field"`
	// +optional
	Descending bool `json:"descending,omitempty"`
}

// PlexMember is one item of a normal collection: a clustarr Movie or
// Series in the collection's namespace.
type PlexMember struct {
	// +kubebuilder:validation:Enum=Movie;Series
	Kind string `json:"kind"`
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// PlexSmart keeps a collection of listed members in Plex as a smart
// collection whose filter names exactly those items (the personal
// collections design, 2026-12-30, §4.4): Plex orders it by spec.sort.
type PlexSmart struct {
	// Unwatched shows whoever looks only what they have not watched: a
	// film not played through, a series with an episode left.
	// +optional
	Unwatched bool `json:"unwatched,omitempty"`
}

// PlexMembers are a normal collection's members. An object, so that a
// selector can join Items later (the design's computed collections).
// +kubebuilder:validation:XValidation:rule="!has(self.smart) || size(self.items) <= 200",message="a smart collection of members names at most 200"
type PlexMembers struct {
	// +listType=atomic
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=1000
	Items []PlexMember `json:"items"`

	// Smart keeps the members in Plex as a smart collection of them.
	// +optional
	Smart *PlexSmart `json:"smart,omitempty"`
}

// PlexTMDBCollection makes the collection a TMDB collection's: its members
// are the Movies of the resource's namespace that TMDB lists in it
// (Movie status.metadata.collection), kept in step as movies come and go,
// and whatever the spec leaves out of title, summary, poster and
// background is TMDB's. In Plex it is a normal collection.
type PlexTMDBCollection struct {
	// ID is the collection's TMDB id: 95051 in
	// themoviedb.org/collection/95051-the-up-collection.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="a TMDB collection's id is immutable"
	ID int64 `json:"id"`
}

// PlexRecommended makes the collection the titles of the library that a
// language model recommends to the named people from their watch history
// (the recommendations design, 2026-12-16, §14): chosen among those TMDB
// recommends beside what they watched, of the collection's item type, that
// they have not watched, in the collection's library. The manager has the
// recommend agent ask the model whenever their history or this spec
// changes, and writes the answer as the collection's members under its own
// field manager: declare a recommended collection without members. In
// Plex it is a normal collection.
// +kubebuilder:validation:XValidation:rule="!has(self.rows) || self.rows <= 1 || !has(self.users) || size(self.users) <= 1",message="more than one row is for one person: name at most one user"
// +kubebuilder:validation:XValidation:rule="!has(self.everyone) || !self.everyone || !has(self.users) || size(self.users) == 0",message="everyone names nobody: leave users out"
type PlexRecommended struct {
	// Everyone makes this a declaration for each person: the manager keeps
	// a collection like this one for the server's owner and for every
	// person the server is shared with that a PlexUser declares, each
	// chosen from that person's own history and seen by them alone, and
	// this one holds no titles and is no collection in Plex. A person's
	// collection takes this spec, with "{name}" in title, sortTitle and
	// summary read as the person's name; one that is not the owner's is
	// shown on the Home of the people the server is shared with
	// (visibility.friendsHome) wherever this one's visibility puts it,
	// and nowhere else: the owner sees every collection. A collection of
	// the same library and item type that names one person alone is
	// theirs in place of this one's (the recommender design, 2026-12-16,
	// §19).
	// +optional
	Everyone bool `json:"everyone,omitempty"`

	// Users are the plex.tv usernames whose watch history it is chosen
	// from, merged, matched without regard to case; empty is the server
	// owner's.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=128
	Users []string `json:"users,omitempty"`

	// Prompt steers the choice: "lighter things for a weeknight". Absent,
	// the model picks what they would most enjoy next.
	// +optional
	// +kubebuilder:validation:MaxLength=4000
	Prompt string `json:"prompt,omitempty"`

	// Limit is how many titles the collection holds at most, best first.
	// +optional
	// +kubebuilder:default=20
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	Limit int32 `json:"limit,omitempty"`

	// Rows is how many rows the person is given: 1 is this collection,
	// Top picks, alone; more add Up next and "Because you liked ..."
	// panels, each a collection of its own the manager keeps beside this
	// one (the recommender design, 2026-12-16, §5.10). More than one row
	// is for one person.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10
	Rows int32 `json:"rows,omitempty"`

	// URL is the OpenAI-compatible API server's root, without /v1; empty
	// is the recommend agent's default.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^https?://`
	URL string `json:"url,omitempty"`

	// Model is the model asked; empty is the recommend agent's default.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Model string `json:"model,omitempty"`

	// Smart has the manager keep each collection it makes of this one, and
	// their rows, as smart collections of their members (members.smart),
	// ordered by spec.sort. A title for everyone then needs no "{name}",
	// and the rows' titles name nobody.
	// +optional
	Smart *PlexSmart `json:"smart,omitempty"`
}

// PlexImage is an image cluster-plex fetches and uploads to Plex: https
// on a public host, or anything under clustarr UI's own /art/.
type PlexImage struct {
	// +kubebuilder:validation:Pattern=`^https?://`
	URL string `json:"url"`
}

// PlexCollectionSettings are the collection's own Plex settings.
type PlexCollectionSettings struct {
	// Mode is how the collection and its items show in the library.
	// +optional
	Mode PlexCollectionMode `json:"mode,omitempty"`
	// Order is a normal collection's item order.
	// +optional
	Order PlexCollectionOrder `json:"order,omitempty"`
}

// PlexVisibility is where Plex promotes the collection as a hub of its
// own (Plex Web's "Visible on"). All three are set together.
type PlexVisibility struct {
	LibraryRecommended bool `json:"libraryRecommended"`
	Home               bool `json:"home"`
	FriendsHome        bool `json:"friendsHome"`
}

// PlexCollectionSpec is a Plex collection.
// +kubebuilder:validation:XValidation:rule="(has(self.filter) ? 1 : 0) + (has(self.tmdbCollection) ? 1 : 0) + (has(self.recommended) ? 1 : (has(self.members) ? 1 : 0)) == 1",message="a collection is exactly one of smart (filter), normal (members), a TMDB collection's (tmdbCollection) and recommended, whose members the manager writes"
// +kubebuilder:validation:XValidation:rule="has(self.filter) == has(oldSelf.filter) && has(self.tmdbCollection) == has(oldSelf.tmdbCollection) && has(self.recommended) == has(oldSelf.recommended) && (has(self.recommended) || has(self.members) == has(oldSelf.members))",message="a collection cannot change between smart, normal, a TMDB collection's and recommended"
// +kubebuilder:validation:XValidation:rule="!has(self.members) || self.itemType in ['movie', 'show']",message="a normal collection holds movies or shows"
// +kubebuilder:validation:XValidation:rule="!has(self.tmdbCollection) || self.itemType == 'movie'",message="a TMDB collection holds movies"
// +kubebuilder:validation:XValidation:rule="!has(self.recommended) || self.itemType in ['movie', 'show']",message="a recommended collection holds movies or shows"
// +kubebuilder:validation:XValidation:rule="has(self.title) || has(self.tmdbCollection)",message="title is required, except on a TMDB collection, which takes TMDB's"
// +kubebuilder:validation:XValidation:rule="!has(self.limit) || has(self.filter)",message="limit belongs to a smart collection's filter"
// +kubebuilder:validation:XValidation:rule="!has(self.sort) || has(self.filter) || (has(self.members) && has(self.members.smart)) || (has(self.recommended) && has(self.recommended.smart))",message="sort belongs to a smart collection: a filter, members.smart or recommended.smart"
// +kubebuilder:validation:XValidation:rule="!has(self.settings) || !has(self.settings.order) || (!has(self.filter) && !(has(self.members) && has(self.members.smart)) && !(has(self.recommended) && has(self.recommended.smart)))",message="settings.order belongs to a normal or TMDB collection; a smart one is ordered by its sort"
// +kubebuilder:validation:XValidation:rule="!has(self.recommended) || !has(self.topics)",message="a recommended collection is chosen for its person and carries no topics"
// +kubebuilder:validation:XValidation:rule="!has(self.recommended) || !has(self.recommended.everyone) || !self.recommended.everyone || has(self.recommended.smart) || (has(self.title) && self.title.contains('{name}'))",message="a collection for everyone whose title has no {name} must be smart: two normal collections of one title are one in Plex"
// +kubebuilder:validation:XValidation:rule="!has(self.members) || self.members.items.all(m, m.kind == (self.itemType == 'movie' ? 'Movie' : 'Series'))",message="a movie collection's members are Movies, a show collection's Series"
type PlexCollectionSpec struct {
	// Library is the Plex library section, by title.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="library is immutable"
	Library string `json:"library"`

	// Title is the collection's title in Plex. A TMDB collection may leave
	// it out and take TMDB's.
	// +optional
	// +kubebuilder:validation:MinLength=1
	Title string `json:"title,omitempty"`

	// ItemType is what the collection holds.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="itemType is immutable"
	ItemType PlexItemType `json:"itemType"`

	// Filter makes the collection smart.
	// +optional
	Filter *PlexFilter `json:"filter,omitempty"`

	// Sort is a smart collection's sort; absent keeps Plex's.
	// +optional
	Sort *PlexSort `json:"sort,omitempty"`

	// Limit is a smart collection's LIMIT TO; absent keeps Plex's.
	// +optional
	// +kubebuilder:validation:Minimum=1
	Limit *int32 `json:"limit,omitempty"`

	// Members make the collection normal.
	// +optional
	Members *PlexMembers `json:"members,omitempty"`
	// TMDBCollection makes the collection a TMDB collection's.
	// +optional
	TMDBCollection *PlexTMDBCollection `json:"tmdbCollection,omitempty"`

	// Recommended makes the collection the library's titles a language
	// model recommends to the named people from what they watched.
	// +optional
	Recommended *PlexRecommended `json:"recommended,omitempty"`

	// Summary is the collection's summary; absent keeps Plex's.
	// +optional
	Summary *string `json:"summary,omitempty"`

	// SortTitle is the collection's sort title; absent keeps Plex's.
	// +optional
	SortTitle *string `json:"sortTitle,omitempty"`

	// ContentRating is the collection's own content rating in Plex ("G",
	// "TV-G"); absent keeps Plex's, and Plex gives a collection none. A
	// person whose share lists the ratings they may play is shown only the
	// collections whose own rating is one of them, whatever their titles
	// are rated: with none, a collection of nothing but films rated G is
	// not shown to them at all.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	ContentRating *string `json:"contentRating,omitempty"`

	// Poster and Background are the collection's images; absent keeps
	// Plex's.
	// +optional
	Poster *PlexImage `json:"poster,omitempty"`
	// +optional
	Background *PlexImage `json:"background,omitempty"`

	// Settings are the collection's mode and order; absent keeps Plex's.
	// +optional
	Settings *PlexCollectionSettings `json:"settings,omitempty"`

	// Visibility is where Plex promotes the collection; absent keeps
	// Plex's.
	// +optional
	Visibility *PlexVisibility `json:"visibility,omitempty"`

	// Labels are the Plex labels the collection carries: a person's
	// share can exclude a label, so a collection carrying one is not seen
	// by them. cluster-plex adds the labels listed and removes one it
	// added that is no longer listed; a label put on in Plex stays.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=128
	// +kubebuilder:validation:items:Pattern=`^[^,|=]+$`
	Labels []string `json:"labels,omitempty"`

	// Topics say what the collection is about ("westerns", "horror"):
	// cluster-plex labels it Clustarr-topic-<slug> for each, and a person
	// whose profile avoids one is not shown it. Not on a recommended
	// collection.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=64
	// +kubebuilder:validation:items:Pattern=`^[^,|=]*[\p{L}\p{N}][^,|=]*$`
	Topics []string `json:"topics,omitempty"`
}

// PlexRecommendedRow is one of a recommended collection's rows beside the
// collection itself, and the collection the manager made for it.
type PlexRecommendedRow struct {
	// Kind is top, next, seed, pool or far.
	// +kubebuilder:validation:MaxLength=16
	Kind string `json:"kind"`
	// Key names the row within its family: "next", "seed-m603".
	// +kubebuilder:validation:MaxLength=64
	Key string `json:"key"`
	// Seed is a seed panel's seed and Pool the pool a panel reads.
	// +optional
	// +kubebuilder:validation:MaxLength=32
	Seed string `json:"seed,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxLength=32
	Pool string `json:"pool,omitempty"`
	// Title is the row's title in Plex.
	// +kubebuilder:validation:MaxLength=256
	Title string `json:"title"`
	// Collection is the PlexCollection made for the row; empty when the
	// row has too few titles to be shown.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Collection string `json:"collection,omitempty"`
	// Titles is how many titles the row holds.
	// +optional
	Titles int32 `json:"titles,omitempty"`
}

// PlexRecommendedStatus is the manager's, under catalog-recommend-rows.
type PlexRecommendedStatus struct {
	// Rows are the family's rows beside the collection, in the order Plex
	// shows them.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=10
	Rows []PlexRecommendedRow `json:"rows,omitempty"`

	// People are the people it is for, listed or waiting.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=100
	People []PlexRecommendedPerson `json:"people,omitempty"`
}

// PlexRecommendedPersonState says whether a person has their collection.
// +kubebuilder:validation:Enum=Listed;Waiting
type PlexRecommendedPersonState string

const (
	PlexRecommendedListed  PlexRecommendedPersonState = "Listed"
	PlexRecommendedWaiting PlexRecommendedPersonState = "Waiting"
)

// PlexRecommendedPerson is one person a recommended collection is for, and
// why they have a list or are waiting (the personal collections design,
// §4.1). The manager's, under catalog-recommend-people.
type PlexRecommendedPerson struct {
	// Name is the person as a recommended collection names them
	// (recommend.PersonName).
	// +kubebuilder:validation:MaxLength=128
	Name    string                     `json:"name"`
	Account int64                      `json:"account"`
	State   PlexRecommendedPersonState `json:"state"`
	// Evidence is how many titles of the library, of the item type, they
	// played, finished, rated, marked, are part way through or want.
	// +optional
	Evidence int32 `json:"evidence,omitempty"`
	// Liked says a declared like of theirs matches recommend.MinLiked
	// titles of the library or more.
	// +optional
	Liked bool `json:"liked,omitempty"`
	// Picks is how many titles their collection holds; under
	// recommend.MinRowPicks it holds none.
	// +optional
	Picks int32 `json:"picks,omitempty"`
	// Collection is the PlexCollection made for them by a declaration for
	// everyone; empty while they wait, and on a collection that names them.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Collection string `json:"collection,omitempty"`
}

// PlexImageStatus is the image cluster-plex last uploaded.
type PlexImageStatus struct {
	URL  string `json:"url"`
	SHA1 string `json:"sha1"`
	// +optional
	FetchedAt *metav1.Time `json:"fetchedAt,omitempty"`
}

// PlexCollectionStatus is cluster-plex's, but for Recommended, which is the
// manager's.
type PlexCollectionStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// RatingKey is the Plex collection this resource holds.
	// +optional
	RatingKey string `json:"ratingKey,omitempty"`

	// Adopted is true when the collection existed before the resource.
	// +optional
	Adopted bool `json:"adopted,omitempty"`

	// Content is a smart collection's filter as Plex holds it after the
	// last sync.
	// +optional
	Content string `json:"content,omitempty"`

	// ItemCount is Plex's childCount after the last sync.
	// +optional
	ItemCount int32 `json:"itemCount,omitempty"`

	// MissingMembers counts a normal or TMDB collection's members Plex
	// does not hold yet, and Missing names the first of them: a normal
	// collection's by the member's name, a TMDB collection's by the
	// movie's title.
	// +optional
	MissingMembers int32 `json:"missingMembers,omitempty"`
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=20
	Missing []PlexMember `json:"missing,omitempty"`

	// Poster and Background are the images last uploaded.
	// +optional
	Poster *PlexImageStatus `json:"poster,omitempty"`
	// +optional
	Background *PlexImageStatus `json:"background,omitempty"`

	// +optional
	LastSyncedAt *metav1.Time `json:"lastSyncedAt,omitempty"`

	// Labels are the labels cluster-plex keeps on the collection in Plex:
	// spec.labels and the topic labels (Clustarr-topic-<slug>) at its last
	// sync; one it no longer lists is taken off.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=24
	// +kubebuilder:validation:items:MaxLength=128
	Labels []string `json:"labels,omitempty"`

	// ContentRating is the content rating cluster-plex keeps on the
	// collection in Plex, spec.contentRating at its last sync: with none
	// stated any more it is taken off, if Plex still holds that one.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	ContentRating string `json:"contentRating,omitempty"`

	// Recommended is what the manager's keeper made of a recommended
	// collection: its rows beside it.
	// +optional
	Recommended *PlexRecommendedStatus `json:"recommended,omitempty"`

	// +optional
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,shortName=pcol,categories=clustarr;catalog
// +kubebuilder:printcolumn:name="Library",type=string,JSONPath=`.spec.library`
// +kubebuilder:printcolumn:name="Title",type=string,JSONPath=`.spec.title`
// +kubebuilder:printcolumn:name="Items",type=integer,JSONPath=`.status.itemCount`
// +kubebuilder:printcolumn:name="Synced",type=string,JSONPath=`.status.conditions[?(@.type=="Synced")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// PlexCollection is a Plex collection -- smart, normal or a TMDB
// collection's -- declared as a resource; cluster-plex reconciles it into
// Plex.
type PlexCollection struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   PlexCollectionSpec   `json:"spec,omitempty"`
	Status PlexCollectionStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true

// PlexCollectionList contains a list of PlexCollection.
type PlexCollectionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PlexCollection `json:"items"`
}

func init() {
	SchemeBuilder.Register(&PlexCollection{}, &PlexCollectionList{})
}
