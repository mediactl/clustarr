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

package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/mediakind"
	"github.com/mediactl/clustarr/ui/projection"
)

// The ui holds none of the custom resources' types (the owner, 2026-12-02),
// so the words it shares with the manager -- a kind's name, a phase's, an
// image's type, a store's region -- are its own constants, or read from the
// data service's enums by word(). This holds each to the word the manager
// writes: one that drifted would draw a page as if the state were unknown.
func TestTheUIsWordsAreTheManagers(t *testing.T) {
	// An enum's value reads as the manager's string for it.
	assert.Equal(t, string(commonv1.LeafPhaseCutoffUnmet), word(pb.LeafPhase_LEAF_PHASE_CUTOFF_UNMET))
	assert.Equal(t, string(commonv1.LeafPhaseDownloading), word(pb.LeafPhase_LEAF_PHASE_DOWNLOADING))
	assert.Equal(t, string(catalogv1.SearchPhaseCompleted), word(pb.SearchPhase_SEARCH_PHASE_COMPLETED))
	assert.Equal(t, string(catalogv1.TranscodePhaseRunning), word(pb.TranscodePhase_TRANSCODE_PHASE_RUNNING))
	assert.Empty(t, word(pb.LeafPhase_LEAF_PHASE_UNSPECIFIED))
	assert.Empty(t, word(pb.LeafPhase(99)))
	assert.Equal(t, string(commonv1.MediaKindAudiobook), lower(pb.MediaKind_MEDIA_KIND_AUDIOBOOK))
	assert.Equal(t, string(commonv1.ProtocolUsenet), lower(pb.Protocol_PROTOCOL_USENET))

	// The constants.
	assert.Equal(t, string(catalogv1.SearchPhaseFailed), searchFailed)
	assert.Equal(t, catalogv1.SearchConditionFailed, searchConditionFailed)
	assert.Equal(t, catalogv1.SearchConditionReady, searchConditionReady)
	assert.Equal(t, string(catalogv1.ImageTypePoster), artPoster)
	assert.Equal(t, string(catalogv1.ImageTypeFanart), artFanart)
	assert.Equal(t, string(catalogv1.ImageTypeLogo), artLogo)
	assert.Equal(t, string(catalogv1.MarkersNotFound), markersNotFound)
	assert.Equal(t, string(catalogv1.MarkersError), markersError)
	assert.Equal(t, string(catalogv1.SegmentSourceChapters), sourceChapters)
	assert.Equal(t, string(catalogv1.SegmentSourceAnalysis), sourceAnalysis)
	assert.Equal(t, string(catalogv1.ArtistRunStatusEnded), artistEnded)
	assert.Equal(t, catalogv1.DeleteFiles, deleteMode(true, true))
	assert.Equal(t, catalogv1.DeleteRecords, deleteMode(true, false))
	assert.Empty(t, deleteMode(false, true))

	// What the video pages read.
	assert.Equal(t, string(catalogv1.EpisodePhaseCutoffUnmet), word(pb.EpisodePhase_EPISODE_PHASE_CUTOFF_UNMET))
	assert.Equal(t, string(catalogv1.EpisodePhaseDownloading), word(pb.EpisodePhase_EPISODE_PHASE_DOWNLOADING))
	assert.Equal(t, string(catalogv1.MinimumAvailabilityInCinemas), camel(pb.MinimumAvailability_MINIMUM_AVAILABILITY_IN_CINEMAS))
	assert.Equal(t, string(catalogv1.MinimumAvailabilityTBA), camel(pb.MinimumAvailability_MINIMUM_AVAILABILITY_TBA))
	assert.Equal(t, string(catalogv1.SeriesTypeAnime), lower(pb.SeriesType_SERIES_TYPE_ANIME))
	assert.Equal(t, string(catalogv1.EpisodeOrderDVD), lower(pb.EpisodeOrder_EPISODE_ORDER_DVD))
	assert.Equal(t, string(catalogv1.EpisodeOrderOfficial), orderOfficial)
	assert.Equal(t, string(catalogv1.ImageSetNone), imageSetNone)
	assert.Equal(t, string(catalogv1.ImageTypeScreenshot), artScreenshot)
	assert.Equal(t, commonv1.IDKeyIMDB, idIMDb)
	for want, got := range map[commonv1.HdrFormat]string{
		commonv1.HdrFormatPQ10: hdrPQ10, commonv1.HdrFormatHDR10: hdrHDR10, commonv1.HdrFormatHDR10Plus: hdrHDR10Plus,
		commonv1.HdrFormatHLG10: hdrHLG10, commonv1.HdrFormatDolbyVision: hdrDV, commonv1.HdrFormatDolbyVisionHDR10: hdrDVHDR10,
		commonv1.HdrFormatDolbyVisionSDR: hdrDVSDR, commonv1.HdrFormatDolbyVisionHLG: hdrDVHLG,
		commonv1.HdrFormatDolbyVisionHDR10Plus: hdrDVHDR10Plus,
	} {
		assert.Equal(t, string(want), got)
	}
	assert.Equal(t, string(catalogv1.SubtitleStateDownloaded), subDownloaded)
	assert.Equal(t, string(catalogv1.SubtitleStateUpgradable), subUpgradable)
	for want, got := range map[catalogv1.SubtitlesPhase]string{
		catalogv1.SubtitlesPhaseNotWanted: subsNotWanted, catalogv1.SubtitlesPhaseWanted: subsWanted,
		catalogv1.SubtitlesPhaseSearching: subsSearching, catalogv1.SubtitlesPhaseSatisfied: subsSatisfied,
		catalogv1.SubtitlesPhaseBlocked: subsBlocked,
	} {
		assert.Equal(t, string(want), got)
	}

	assert.Equal(t, string(catalogv1.SeasonSearchQueued), seasonSearchQueued)
	assert.Equal(t, string(catalogv1.SeasonSearchSearching), seasonSearchSearching)
	assert.Equal(t, string(catalogv1.SeasonSearchAnswered), seasonSearchAnswered)
	assert.Equal(t, string(catalogv1.MangaFlagYesAndRightToLeft), camel(pb.MangaFlag_MANGA_FLAG_YES_AND_RIGHT_TO_LEFT))
	assert.Equal(t, string(catalogv1.MangaFlagNo), camel(pb.MangaFlag_MANGA_FLAG_NO))
	assert.Equal(t, string(catalogv1.ComicKindManga), lower(pb.ComicKind_COMIC_KIND_MANGA))
	// A comic's source is its provider's name, which the issue links read.
	co := comicMsg(&catalogv1.Comic{Spec: catalogv1.ComicSpec{Source: catalogv1.ComicSourceMangaDex}})
	assert.Equal(t, "mangadex", co.GetSource())
	assert.Equal(t, "comicvine", string(catalogv1.ComicSourceComicVine))

	// Every Audible store the manager knows has its site here.
	assert.Equal(t, string(catalogv1.AudiobookRegionUS), regionUS)
	for _, region := range []catalogv1.AudiobookRegion{
		catalogv1.AudiobookRegionUS, catalogv1.AudiobookRegionUK, catalogv1.AudiobookRegionCA, catalogv1.AudiobookRegionAU,
		catalogv1.AudiobookRegionDE, catalogv1.AudiobookRegionFR, catalogv1.AudiobookRegionES, catalogv1.AudiobookRegionIN,
		catalogv1.AudiobookRegionIT, catalogv1.AudiobookRegionJP,
	} {
		assert.Contains(t, audibleDomains, string(region))
	}
	assert.Len(t, audibleDomains, 10)
}

// An item's image is served by the ui under the item's kind and uid, with
// the image's digest as its version: a row's cover and a page's backdrop
// are that address, read from the message's artwork, and nothing for an
// item with no such image.
func TestAnItemsArtIsServedUnderItsKindAndUID(t *testing.T) {
	book := &catalogv1.Book{Status: catalogv1.BookStatus{Artwork: []catalogv1.ArtworkEntry{
		{Type: catalogv1.ImageTypeFanart, Digest: "sha256:back"}, {Type: catalogv1.ImageTypePoster, Digest: "sha256:front"},
	}}}
	book.Name, book.UID = "dune", "uid-9"
	row := bookRow("default", bookMsg(book), time.Now())
	assert.Equal(t, "/art/book/uid-9/poster?v=sha256:front", row.Cover)
	url, key := art(mediakind.Book, "uid-9", bookMsg(book).GetState().GetArtwork(), artFanart)
	assert.Equal(t, "/art/book/uid-9/fanart?v=sha256:back", url)
	assert.Equal(t, "book/uid-9/fanart", key)
	url, key = art(mediakind.Book, "uid-9", bookMsg(book).GetState().GetArtwork(), artLogo)
	assert.Empty(t, url)
	assert.Empty(t, key)
	assert.Empty(t, bookRow("default", bookMsg(&catalogv1.Book{}), time.Now()).Cover)

	// An audiobook's page takes its backdrop the same way.
	scheme, err := NewReaderScheme()
	require.NoError(t, err)
	audiobook := &catalogv1.Audiobook{
		ObjectMeta: metav1.ObjectMeta{Name: "dune-audio", Namespace: "default", UID: "uid-10"},
		Spec:       catalogv1.AudiobookSpec{ASIN: "B002V1BPOQ"},
		Status:     catalogv1.AudiobookStatus{Artwork: []catalogv1.ArtworkEntry{{Type: catalogv1.ImageTypeFanart, Digest: "sha256:sand"}}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(audiobook).Build()
	srv := NewServer(t.Context(), Options{
		Data: datatest.Serve(t, c, datatest.Options{Namespace: "default"}),
		Library: func(context.Context) []projection.LibraryItem {
			return []projection.LibraryItem{{Ref: projection.Ref{Namespace: "default", Name: "dune-audio"}, Kind: mediakind.Audiobook, Title: "Dune"}}
		},
	})
	v, ok := srv.audiobookView(t.Context(), "default", "dune-audio")
	require.True(t, ok)
	assert.Equal(t, "/art/audiobook/uid-10/fanart?v=sha256:sand", v.Backdrop)
}

// A row redrawn after its toggle shows what was just asked, whatever the
// read that draws it says: here the stored book and issue still say
// monitored, as a read racing the write would.
func TestARowRedrawnAfterItsToggleShowsWhatWasAsked(t *testing.T) {
	scheme, err := NewReaderScheme()
	require.NoError(t, err)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&catalogv1.Book{
			ObjectMeta: metav1.ObjectMeta{Name: "dune", Namespace: "default"},
			Spec:       catalogv1.BookSpec{WorkID: "OL1W", AuthorRef: new("frank-herbert"), Monitored: new(true)},
			Status:     catalogv1.BookStatus{Metadata: &catalogv1.BookMetadata{Title: "Dune"}},
		},
		&catalogv1.Issue{
			ObjectMeta: metav1.ObjectMeta{Name: "saga-1", Namespace: "default"},
			Spec:       catalogv1.IssueSpec{ComicRef: "saga", Number: "1", CalculatedNumberCentis: 100, Monitored: new(true)},
			Status:     catalogv1.IssueStatus{Title: "Chapter One"},
		},
	).Build()
	srv := NewServer(t.Context(), Options{Data: datatest.Serve(t, c, datatest.Options{Namespace: "default"})})
	post := func() *http.Request { return httptest.NewRequest(http.MethodPost, "/", nil) }

	rec := httptest.NewRecorder()
	srv.replyBookRow(rec, post(), "default", "dune", false, nil)
	assert.Contains(t, rec.Body.String(), "Dune", "the row is the book's as the service holds it")
	assert.Contains(t, rec.Body.String(), `data-monitored="false"`)
	rec = httptest.NewRecorder()
	srv.replyIssueRow(rec, post(), "default", "saga-1", false, nil)
	assert.Contains(t, rec.Body.String(), "Chapter One")
	assert.Contains(t, rec.Body.String(), `data-monitored="false"`)
}
