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

package projection

import (
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/cards"
)

// The library's cards moved to pkg/data/cards (the stateless ui design,
// 2026-12-03), where the data service answers the library page from them.
// These names are theirs until the projection is deleted (its phase 4).

type (
	FolderItem    = cards.FolderItem
	Avail         = cards.Avail
	Condition     = cards.Condition
	Enum          = cards.Enum
	Field         = cards.Field
	FieldType     = cards.FieldType
	LibraryFilter = cards.LibraryFilter
	LibraryItem   = cards.LibraryItem
	LibraryQuery  = cards.LibraryQuery
	LibrarySort   = cards.LibrarySort
	Op            = cards.Op
	Ref           = cards.Ref
	Tab           = cards.Tab
)

const (
	ArtNoWebP             = cards.ArtNoWebP
	ArtWidthCard          = cards.ArtWidthCard
	ArtWidthFull          = cards.ArtWidthFull
	ArtWidthRow           = cards.ArtWidthRow
	FieldBool             = cards.FieldBool
	FieldDate             = cards.FieldDate
	FieldEnum             = cards.FieldEnum
	FieldList             = cards.FieldList
	FieldNumber           = cards.FieldNumber
	FieldString           = cards.FieldString
	FieldTextList         = cards.FieldTextList
	FilterAll             = cards.FilterAll
	FilterContinuing      = cards.FilterContinuing
	FilterCutoffUnmet     = cards.FilterCutoffUnmet
	FilterDownloading     = cards.FilterDownloading
	FilterEnded           = cards.FilterEnded
	FilterMissing         = cards.FilterMissing
	FilterMonitored       = cards.FilterMonitored
	FilterUnmonitored     = cards.FilterUnmonitored
	FilterWanted          = cards.FilterWanted
	ImageBanner           = cards.ImageBanner
	ImageClearart         = cards.ImageClearart
	ImageDisc             = cards.ImageDisc
	ImageFanart           = cards.ImageFanart
	ImageHeadshot         = cards.ImageHeadshot
	ImageLogo             = cards.ImageLogo
	ImagePoster           = cards.ImagePoster
	ImageScreenshot       = cards.ImageScreenshot
	ImageThumb            = cards.ImageThumb
	OpAfter               = cards.OpAfter
	OpBefore              = cards.OpBefore
	OpContains            = cards.OpContains
	OpEndsWith            = cards.OpEndsWith
	OpEq                  = cards.OpEq
	OpGt                  = cards.OpGt
	OpGte                 = cards.OpGte
	OpIn                  = cards.OpIn
	OpInLast              = cards.OpInLast
	OpInNext              = cards.OpInNext
	OpLt                  = cards.OpLt
	OpLte                 = cards.OpLte
	OpNe                  = cards.OpNe
	OpNotContains         = cards.OpNotContains
	OpNotIn               = cards.OpNotIn
	OpNotInLast           = cards.OpNotInLast
	OpNotInNext           = cards.OpNotInNext
	OpStartsWith          = cards.OpStartsWith
	ProviderIDASIN        = cards.ProviderIDASIN
	ProviderIDOpenLibrary = cards.ProviderIDOpenLibrary
	SortAdded             = cards.SortAdded
	SortEpisodes          = cards.SortEpisodes
	SortNetwork           = cards.SortNetwork
	SortNextAiring        = cards.SortNextAiring
	SortNextRelease       = cards.SortNextRelease
	SortPreviousAiring    = cards.SortPreviousAiring
	SortPreviousRelease   = cards.SortPreviousRelease
	SortProfile           = cards.SortProfile
	SortRating            = cards.SortRating
	SortReleased          = cards.SortReleased
	SortRuntime           = cards.SortRuntime
	SortSize              = cards.SortSize
	SortStatus            = cards.SortStatus
	SortTitle             = cards.SortTitle
	SortYear              = cards.SortYear
	TabAnime              = cards.TabAnime
	TabAudiobooks         = cards.TabAudiobooks
	TabBooks              = cards.TabBooks
	TabComics             = cards.TabComics
	TabMovies             = cards.TabMovies
	TabMusic              = cards.TabMusic
	TabTV                 = cards.TabTV
)

var (
	Find               = cards.Find
	FolderHolderOf     = cards.FolderHolderOf
	AnimeRootOf        = cards.AnimeRootOf
	Arrange            = cards.Arrange
	ArtKeyOf           = cards.ArtKeyOf
	ArtPath            = cards.ArtPath
	ArtSrc             = cards.ArtSrc
	Artist             = cards.Artist
	Audiobook          = cards.Audiobook
	Author             = cards.Author
	Availability       = cards.Availability
	Book               = cards.Book
	Comic              = cards.Comic
	ForTab             = cards.ForTab
	IsContainer        = cards.IsContainer
	JumpLetter         = cards.JumpLetter
	KindOf             = cards.KindOf
	LeafAvail          = cards.LeafAvail
	LeafWanted         = cards.LeafWanted
	LibraryFields      = cards.LibraryFields
	LibraryFilters     = cards.LibraryFilters
	LibrarySorts       = cards.LibrarySorts
	LibraryStatus      = cards.LibraryStatus
	LookupField        = cards.LookupField
	Movie              = cards.Movie
	NewCondition       = cards.NewCondition
	OpLabel            = cards.OpLabel
	Ops                = cards.Ops
	ParseConditions    = cards.ParseConditions
	ParseLibraryFilter = cards.ParseLibraryFilter
	ParseLibrarySort   = cards.ParseLibrarySort
	ParseTab           = cards.ParseTab
	PosterSrc          = cards.PosterSrc
	Rendition          = cards.Rendition
	Series             = cards.Series
	Tabs               = cards.Tabs
	Word               = cards.Word
)

// momentOf is t's time, zero for none.
func momentOf(t *timestamppb.Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.AsTime()
}

// lowerWord is an enum's value as a setting's word: "inCinemas", "anime".
func lowerWord(e Enum) string {
	w := Word(e)
	if w == "" {
		return ""
	}
	return strings.ToLower(w[:1]) + w[1:]
}
