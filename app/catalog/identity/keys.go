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

package identity

import (
	"strconv"
	"strings"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/release"
)

// The indexes of library kinds the agents look an item up by: the RSS
// matcher (app/catalog/worker/rssmatcher) and the search worker. A library
// kind is a row of the store, never in an agent's cache, so a list by one of
// these reads the kind's index table, whose rows the manager's indexer keeps
// with the extractors below (RowIndexes); the agents declare the same.
const (
	// IndexEpisodeSeriesSeason indexes Episode by "<seriesRef>/<season>", so
	// one List resolves a whole season pack and a single episode alike.
	IndexEpisodeSeriesSeason = "rssmatcher.clustarr.io/episode-series-season"
	// IndexEpisodeSeriesAbsolute indexes Episode by
	// "<seriesRef>#<absoluteNumber>", for an anime release numbered only
	// absolutely.
	IndexEpisodeSeriesAbsolute = "rssmatcher.clustarr.io/episode-series-absolute"
	// IndexAlbumArtistTitle indexes Album by "<artistRef>|<clean title>".
	IndexAlbumArtistTitle = "rssmatcher.clustarr.io/album-artist-title"
	// IndexBookAuthorTitle indexes Book by "<authorRef>|<clean title>", one
	// entry per title.
	IndexBookAuthorTitle = "rssmatcher.clustarr.io/book-author-title"
	// IndexAudiobookAuthorTitle indexes Audiobook by "<clean author>|<clean
	// title>", one entry per credited author and title.
	IndexAudiobookAuthorTitle = "rssmatcher.clustarr.io/audiobook-author-title"
	// IndexIssueComicNumber indexes Issue by "<comicRef>#<issue number key>".
	IndexIssueComicNumber = "rssmatcher.clustarr.io/issue-comic-number"

	// The declared kinds' (ADR-0030: Movie, Series, Artist, Author, Comic)
	// are rows too, so the manager keeps their index rows the same way.

	// IndexMovieTmdbID indexes Movie by spec.tmdbID, as a decimal string.
	IndexMovieTmdbID = "rssmatcher.clustarr.io/movie-tmdbid"
	// IndexSeriesTvdbID indexes Series by spec.tvdbID, as a decimal string.
	IndexSeriesTvdbID = "rssmatcher.clustarr.io/series-tvdbid"
	// IndexMovieTitleYear indexes Movie by "<cleanTitle>|<year>", one entry
	// per known title.
	IndexMovieTitleYear = "rssmatcher.clustarr.io/movie-title-year"
	// IndexMovieTitle indexes Movie by release.CleanTitle of every title,
	// yearless: the search worker's namesake lookup.
	IndexMovieTitle = "rssmatcher.clustarr.io/movie-title"
	// IndexSeriesTitleYear indexes Series by SeriesTitleKey: its clean title
	// alone, and with its first-aired year -- for its title and every
	// alternate title.
	IndexSeriesTitleYear = "rssmatcher.clustarr.io/series-title-year"
	// IndexArtistName indexes Artist by NameKeys of its name and sort name.
	IndexArtistName = "rssmatcher.clustarr.io/artist-name"
	// IndexAuthorName indexes Author by NameKeys of its name and sort name.
	IndexAuthorName = "rssmatcher.clustarr.io/author-name"
	// IndexComicTitle indexes Comic by its clean title.
	IndexComicTitle = "rssmatcher.clustarr.io/comic-title"
	// IndexBookTitleLead indexes Book by decision.BookTitleLead of each
	// title it is known by: how a release whose name no shape reads finds
	// the books it could be (decision.BookNameLeads).
	IndexBookTitleLead = "rssmatcher.clustarr.io/book-title-lead"
	// IndexAudiobookTitleLead indexes Audiobook the same way.
	IndexAudiobookTitleLead = "rssmatcher.clustarr.io/audiobook-title-lead"
)

// RowIndexes are the indexes above with their extractors: the agents
// declare them, and the manager registers them so its indexer keeps their
// rows.
func RowIndexes() []k8s.FieldIndex {
	return []k8s.FieldIndex{
		{Object: &catalogv1alpha1.Episode{}, Name: IndexEpisodeSeriesSeason, Extract: EpisodeSeasonKeys},
		{Object: &catalogv1alpha1.Episode{}, Name: IndexEpisodeSeriesAbsolute, Extract: EpisodeAbsoluteKeys},
		{Object: &catalogv1alpha1.Album{}, Name: IndexAlbumArtistTitle, Extract: AlbumKeys},
		{Object: &catalogv1alpha1.Book{}, Name: IndexBookAuthorTitle, Extract: BookKeys},
		{Object: &catalogv1alpha1.Audiobook{}, Name: IndexAudiobookAuthorTitle, Extract: AudiobookKeys},
		{Object: &catalogv1alpha1.Issue{}, Name: IndexIssueComicNumber, Extract: IssueKeys},
		{Object: &catalogv1alpha1.Movie{}, Name: IndexMovieTmdbID, Extract: MovieTmdbIDKeys},
		{Object: &catalogv1alpha1.Series{}, Name: IndexSeriesTvdbID, Extract: SeriesTvdbIDKeys},
		{Object: &catalogv1alpha1.Movie{}, Name: IndexMovieTitleYear, Extract: MovieTitleYearKeys},
		{Object: &catalogv1alpha1.Movie{}, Name: IndexMovieTitle, Extract: MovieTitleKeys},
		{Object: &catalogv1alpha1.Series{}, Name: IndexSeriesTitleYear, Extract: SeriesTitleYearKeys},
		{Object: &catalogv1alpha1.Artist{}, Name: IndexArtistName, Extract: ArtistNameKeys},
		{Object: &catalogv1alpha1.Author{}, Name: IndexAuthorName, Extract: AuthorNameKeys},
		{Object: &catalogv1alpha1.Comic{}, Name: IndexComicTitle, Extract: ComicTitleKeys},
		{Object: &catalogv1alpha1.Book{}, Name: IndexBookTitleLead, Extract: BookTitleLeadKeys},
		{Object: &catalogv1alpha1.Audiobook{}, Name: IndexAudiobookTitleLead, Extract: AudiobookTitleLeadKeys},
	}
}

// MovieTmdbIDKeys is IndexMovieTmdbID's value function: spec.tmdbID as a
// decimal string, and nothing for a Movie without one.
func MovieTmdbIDKeys(o client.Object) []string {
	m, ok := o.(*catalogv1alpha1.Movie)
	if !ok || m.Spec.TmdbID == 0 {
		return nil
	}
	return []string{strconv.FormatInt(m.Spec.TmdbID, 10)}
}

// SeriesTvdbIDKeys is IndexSeriesTvdbID's value function.
func SeriesTvdbIDKeys(o client.Object) []string {
	s, ok := o.(*catalogv1alpha1.Series)
	if !ok || s.Spec.TvdbID == 0 {
		return nil
	}
	return []string{strconv.FormatInt(s.Spec.TvdbID, 10)}
}

// TitleYearKey is the IndexMovieTitleYear value for one title and year: the
// title half is release.CleanTitle, which lower-cases, strips articles and
// punctuation, so "The Matrix", "THE MATRIX!" and "Matrix, The" collapse to
// one key (release.Normalize is for display, not for equality).
func TitleYearKey(title string, year int32) string {
	clean := release.CleanTitle(title)
	if clean == "" {
		return ""
	}
	return clean + "|" + strconv.Itoa(int(year))
}

// MovieTitleYearKeys indexes a Movie under every title a release might use:
// its title, original title and every alternate title, each with the
// movie's year. A movie whose metadata has not arrived is still
// id-matchable (spec.tmdbID), not title-matchable.
func MovieTitleYearKeys(o client.Object) []string {
	m, ok := o.(*catalogv1alpha1.Movie)
	if !ok || m.Status.Metadata == nil {
		return nil
	}
	md := m.Status.Metadata
	keys := []string{TitleYearKey(md.Title, md.Year), TitleYearKey(md.OriginalTitle, md.Year)}
	for _, alt := range md.AlternateTitles {
		keys = append(keys, TitleYearKey(alt, md.Year))
	}
	return DedupeNonEmpty(keys...)
}

// MovieTitleKey is the IndexMovieTitle value of one title.
func MovieTitleKey(title string) string { return release.CleanTitle(title) }

// MovieTitleKeys is IndexMovieTitle's value function: MovieTitleKey of the
// movie's title, original title and every alternate title, deduplicated. A
// movie whose metadata has not landed is not indexed.
func MovieTitleKeys(o client.Object) []string {
	m, ok := o.(*catalogv1alpha1.Movie)
	if !ok || m.Status.Metadata == nil {
		return nil
	}
	md := m.Status.Metadata
	keys := []string{MovieTitleKey(md.Title), MovieTitleKey(md.OriginalTitle)}
	for _, alt := range md.AlternateTitles {
		keys = append(keys, MovieTitleKey(alt))
	}
	return DedupeNonEmpty(keys...)
}

// SeriesTitleKey is the IndexSeriesTitleYear value a series title is looked
// up by: release.CleanTitle of the title, with the year appended when it is
// non-zero. A TV release rarely carries a year, and when it does the parser
// leaves it inside the series title, so a series is indexed under both its
// yearless and its year-suffixed key.
func SeriesTitleKey(title string, year int32) string {
	if year > 0 {
		title += " " + strconv.Itoa(int(year))
	}
	return release.CleanTitle(title)
}

// SeriesTitleYearKeys is IndexSeriesTitleYear's value function: the
// SeriesTitleKey of its title and every alternate title, yearless and with
// its first-aired year.
func SeriesTitleYearKeys(o client.Object) []string {
	s, ok := o.(*catalogv1alpha1.Series)
	if !ok || s.Status.Metadata == nil {
		return nil
	}
	md := s.Status.Metadata
	keys := []string{SeriesTitleKey(md.Title, 0), SeriesTitleKey(md.Title, md.Year)}
	for _, alt := range md.AlternateTitles {
		keys = append(keys, SeriesTitleKey(alt.Title, 0), SeriesTitleKey(alt.Title, md.Year))
	}
	return DedupeNonEmpty(keys...)
}

// ArtistNameKeys indexes an Artist under its name and sort name.
func ArtistNameKeys(o client.Object) []string {
	a, ok := o.(*catalogv1alpha1.Artist)
	if !ok || a.Status.Metadata == nil {
		return nil
	}
	return DedupeNonEmpty(append(NameKeys(a.Status.Metadata.Name), NameKeys(a.Status.Metadata.SortName)...)...)
}

// AuthorNameKeys indexes an Author under its name and sort name.
func AuthorNameKeys(o client.Object) []string {
	a, ok := o.(*catalogv1alpha1.Author)
	if !ok || a.Status.Metadata == nil {
		return nil
	}
	return DedupeNonEmpty(append(NameKeys(a.Status.Metadata.Name), NameKeys(a.Status.Metadata.SortName)...)...)
}

// ComicTitleKeys indexes a Comic under its clean title and each of its
// alternate titles, as a series is indexed under its alternate titles: a
// manga is released under its romanized title as often as its English one
// (MangaDex and AniList fill both).
func ComicTitleKeys(o client.Object) []string {
	c, ok := o.(*catalogv1alpha1.Comic)
	if !ok || c.Status.Metadata == nil {
		return nil
	}
	keys := []string{release.CleanTitle(c.Status.Metadata.Title)}
	for _, alt := range c.Status.Metadata.AlternateTitles {
		keys = append(keys, release.CleanTitle(alt))
	}
	return DedupeNonEmpty(keys...)
}

// SeasonKey is IndexEpisodeSeriesSeason's value for a series' season.
func SeasonKey(seriesRef string, season int32) string {
	return seriesRef + "/" + strconv.Itoa(int(season))
}

// EpisodeSeasonKeys is IndexEpisodeSeriesSeason's value function.
func EpisodeSeasonKeys(o client.Object) []string {
	ep, ok := o.(*catalogv1alpha1.Episode)
	if !ok || ep.Spec.SeriesRef == "" {
		return nil
	}
	return []string{SeasonKey(ep.Spec.SeriesRef, ep.Spec.SeasonNumber)}
}

// AbsoluteKey is IndexEpisodeSeriesAbsolute's value for a series' absolute
// episode number.
func AbsoluteKey(seriesRef string, absolute int32) string {
	return seriesRef + "#" + strconv.Itoa(int(absolute))
}

// EpisodeAbsoluteKeys is IndexEpisodeSeriesAbsolute's value function: only
// an Episode with an absolute number has one.
func EpisodeAbsoluteKeys(o client.Object) []string {
	ep, ok := o.(*catalogv1alpha1.Episode)
	if !ok || ep.Spec.SeriesRef == "" || ep.Status.AbsoluteNumber == nil {
		return nil
	}
	return []string{AbsoluteKey(ep.Spec.SeriesRef, *ep.Status.AbsoluteNumber)}
}

// AlbumKeys is IndexAlbumArtistTitle's value function: one key per title of
// the album's identity, under its artist.
func AlbumKeys(o client.Object) []string {
	a, ok := o.(*catalogv1alpha1.Album)
	if !ok || a.Spec.ArtistRef == "" {
		return nil
	}
	var keys []string
	for _, t := range Album(a, nil).Titles {
		keys = append(keys, PairKey(a.Spec.ArtistRef, release.CleanTitle(t)))
	}
	return DedupeNonEmpty(keys...)
}

// BookKeys is IndexBookAuthorTitle's value function: one key per title of
// the book's identity, under its author; a standalone book has none.
func BookKeys(o client.Object) []string {
	b, ok := o.(*catalogv1alpha1.Book)
	if !ok {
		return nil
	}
	author := ptr.Deref(b.Spec.AuthorRef, "")
	if author == "" {
		return nil
	}
	var keys []string
	for _, t := range Book(b, nil).Titles {
		keys = append(keys, PairKey(author, release.CleanTitle(t)))
	}
	return DedupeNonEmpty(keys...)
}

// AudiobookKeys is IndexAudiobookAuthorTitle's value function: a key per
// credited author's name key and title.
func AudiobookKeys(o client.Object) []string {
	ab, ok := o.(*catalogv1alpha1.Audiobook)
	if !ok {
		return nil
	}
	id := Audiobook(ab)
	var keys []string
	for _, creator := range id.Creators {
		for _, ck := range NameKeys(creator) {
			for _, t := range id.Titles {
				keys = append(keys, PairKey(ck, release.CleanTitle(t)))
			}
		}
	}
	return DedupeNonEmpty(keys...)
}

// BookTitleLeadKeys is IndexBookTitleLead's value function: the lead of
// every title BookKeys files the book under, and like it nothing for a
// standalone Book, which no release is accepted for.
func BookTitleLeadKeys(o client.Object) []string {
	b, ok := o.(*catalogv1alpha1.Book)
	if !ok || ptr.Deref(b.Spec.AuthorRef, "") == "" {
		return nil
	}
	return titleLeads(Book(b, nil).Titles)
}

// AudiobookTitleLeadKeys is IndexAudiobookTitleLead's value function: the
// lead of every title the audiobook is known by.
func AudiobookTitleLeadKeys(o client.Object) []string {
	ab, ok := o.(*catalogv1alpha1.Audiobook)
	if !ok {
		return nil
	}
	return titleLeads(Audiobook(ab).Titles)
}

func titleLeads(titles []string) []string {
	keys := make([]string, 0, len(titles))
	for _, t := range titles {
		keys = append(keys, decision.BookTitleLead(t))
	}
	return DedupeNonEmpty(keys...)
}

// IssueKeys is IndexIssueComicNumber's value function.
func IssueKeys(o client.Object) []string {
	iss, ok := o.(*catalogv1alpha1.Issue)
	if !ok || iss.Spec.ComicRef == "" {
		return nil
	}
	if k := decision.IssueNumberKey(iss.Spec.Number); k != "" {
		return []string{iss.Spec.ComicRef + "#" + k}
	}
	return nil
}

// NameKeys keys a person's name as written and, for a "Last, First" sort
// name, as "First Last".
func NameKeys(name string) []string {
	keys := []string{release.CleanTitle(name)}
	if last, first, ok := strings.Cut(name, ","); ok && !strings.Contains(first, ",") {
		keys = append(keys, release.CleanTitle(first+" "+last))
	}
	return DedupeNonEmpty(keys...)
}

// PairKey is "<left>|<right>", or "" when either is empty.
func PairKey(left, right string) string {
	if left == "" || right == "" {
		return ""
	}
	return left + "|" + right
}

// DedupeNonEmpty is keys without empties and repeats, in order; nil when
// none is left.
func DedupeNonEmpty(keys ...string) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == "" {
			continue
		}
		dup := false
		for _, existing := range out {
			if existing == k {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
