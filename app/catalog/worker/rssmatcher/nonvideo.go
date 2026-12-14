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
package rssmatcher

import (
	"context"
	"fmt"

	"github.com/mediactl/clustarr/app/catalog/identity"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/release"
)

// The non-video half of the matcher: an album, a book, an audiobook or a
// comic issue, found by the names index puts on the release
// (schema.Release's Artist, Album, Author and Issue, with ParsedTitle as the
// book title and the comic series). None of these items has an id a release
// carries, so each is found by name, as its *arr finds it from RSS:
//
//   - an album as Lidarr does -- the artist by clean name, then the album by
//     title within that artist (ParsingService.GetArtist, GetAlbums);
//   - a book as Readarr does -- the author by clean name, then the book by
//     title within that author (ParsingService.GetAuthor, GetBooks);
//   - an audiobook, which has no container, by author and title together;
//   - an issue as Mylar does -- the comic (volume) by clean title, then the
//     issue by number within it.
//
// A container that is not monitored hides its items, as Lidarr's and
// Readarr's RSS MonitoredAlbumSpecification / MonitoredBookSpecification
// reject "Artist is not monitored" / "Author is not monitored" before the
// item's own flag is looked at. A release whose names resolve to more than
// one item matches none: Sonarr refuses an ambiguous series title the same
// way (SeriesRepository.FindByTitle -> ReturnSingleSeriesOrThrow), and
// grabbing one release for two items is wrong for one of them. The decision
// engine then checks every match against the item's identity
// (pkg/decision's identity_nonvideo.go) anyway.

// nameKeys keys a creator's name for lookup: release.CleanTitle of it, and of
// its "First Last" form when it is written "Last, First" -- how library
// catalogues and many book releases file a name ("Herbert, Frank") and how a
// sort name reads ("Cave, Nick"). pkg/decision's creatorKeys reads a name the
// same two ways.
var nameKeys = identity.NameKeys

// creditKeys keys a release's credit whole and each co-credited name in it,
// so a co-written book or a featured-artist album is found through any one
// of its creators. Only the release side is split; an item's creators are
// already separate names. The split is pkg/decision's own (CoCredits), so
// the matcher finds every item the identity check would accept a release
// for -- the two cannot drift.
func creditKeys(credit string) []string {
	keys := nameKeys(credit)
	for _, part := range decision.CoCredits(credit) {
		keys = append(keys, nameKeys(part)...)
	}
	return dedupeNonEmpty(keys...)
}

// pairKey is "<left>|<right>", or "" when either half is empty.
var pairKey = identity.PairKey

// artistNameKeys indexes an Artist under its name and sort name.
var artistNameKeys = identity.ArtistNameKeys

// authorNameKeys indexes an Author under its name and sort name.
var authorNameKeys = identity.AuthorNameKeys

// albumKeys indexes an Album under "<artistRef>|<clean title>" for every
// title its identity knows (search.AlbumIdentity).
var albumKeys = identity.AlbumKeys

// bookKeys indexes a Book under "<authorRef>|<clean title>" for its title,
// its "Title: Subtitle" form and every edition's title
// (search.BookIdentity). A standalone Book -- no authorRef -- is not
// indexed: the identity check fails every release for it closed on its
// author, so matching it would only cost a decision.
var bookKeys = identity.BookKeys

// audiobookKeys indexes an Audiobook under "<clean author>|<clean title>"
// for every credited author and every title (search.AudiobookIdentity):
// it has no container to look the author up in first.
var audiobookKeys = identity.AudiobookKeys

// comicTitleKeys indexes a Comic under its clean title and each of its
// alternate titles (identity.ComicTitleKeys).
var comicTitleKeys = identity.ComicTitleKeys

// issueKeys indexes an Issue under "<comicRef>#<issue number key>".
var issueKeys = identity.IssueKeys

// listByKeys lists every object of list's kind indexed under any of keys,
// once each, in first-seen order.
func listByKeys[T any, PT interface {
	*T
	client.Object
}](ctx context.Context, c client.Client, namespace, index string, keys []string, items func(client.ObjectList) []T, newList func() client.ObjectList) ([]PT, error) {
	seen := map[string]bool{}
	var out []PT
	for _, k := range dedupeNonEmpty(keys...) {
		list := newList()
		if err := c.List(ctx, list, client.InNamespace(namespace), client.MatchingFields{index: k}); err != nil {
			return nil, fmt.Errorf("rssmatcher: list by %s: %w", index, err)
		}
		for _, item := range items(list) {
			p := PT(&item)
			if seen[p.GetName()] {
				continue
			}
			seen[p.GetName()] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// singleMonitored applies the matcher's two rules to the items a release's
// names resolved to: more than one is ambiguous and matches none (counted
// before the monitored filter, as Sonarr counts every series), and an
// unmonitored item is never returned.
func singleMonitored(ctx context.Context, kind commonv1.MediaKind, names []string, monitored []bool) []commonv1.MediaRef {
	switch len(names) {
	case 0:
		return nil
	case 1:
		if !monitored[0] {
			return nil
		}
		return []commonv1.MediaRef{{Kind: kind, Name: names[0]}}
	default:
		logging.FromContext(ctx).Debug("rssmatcher: release names several items; not guessing",
			"kind", string(kind), "items", len(names))
		return nil
	}
}

// matchNonVideo dispatches a non-video release to its kind's lookup. A
// comic release -- the classifier's kind for one -- is an issue's.
func matchNonVideo(ctx context.Context, c client.Client, namespace string, rel schema.Release) ([]commonv1.MediaRef, error) {
	switch rel.Kind {
	case commonv1.MediaKindAlbum:
		return matchAlbum(ctx, c, namespace, rel)
	case commonv1.MediaKindBook:
		return matchBook(ctx, c, namespace, rel)
	case commonv1.MediaKindAudiobook:
		return matchAudiobook(ctx, c, namespace, rel)
	case commonv1.MediaKindComic, commonv1.MediaKindIssue:
		return matchIssue(ctx, c, namespace, rel)
	}
	return nil, nil
}

func matchAlbum(ctx context.Context, c client.Client, namespace string, rel schema.Release) ([]commonv1.MediaRef, error) {
	title := release.CleanTitle(rel.Album)
	if title == "" {
		return nil, nil
	}
	artists, err := listByKeys[catalogv1alpha1.Artist](ctx, c, namespace, IndexArtistName, creditKeys(rel.Artist),
		func(l client.ObjectList) []catalogv1alpha1.Artist { return l.(*catalogv1alpha1.ArtistList).Items },
		func() client.ObjectList { return &catalogv1alpha1.ArtistList{} })
	if err != nil {
		return nil, err
	}
	var names []string
	var monitored []bool
	for _, artist := range artists {
		albums, err := listByKeys[catalogv1alpha1.Album](ctx, c, namespace, IndexAlbumArtistTitle, []string{pairKey(artist.Name, title)},
			func(l client.ObjectList) []catalogv1alpha1.Album { return l.(*catalogv1alpha1.AlbumList).Items },
			func() client.ObjectList { return &catalogv1alpha1.AlbumList{} })
		if err != nil {
			return nil, err
		}
		for _, a := range albums {
			names = append(names, a.Name)
			monitored = append(monitored, ptr.Deref(artist.Spec.Monitored, true) && ptr.Deref(a.Spec.Monitored, true))
		}
	}
	return singleMonitored(ctx, commonv1.MediaKindAlbum, names, monitored), nil
}

// matchBook finds a book by the release's author and title, and failing
// that by the two the other way round: a release may name the book first
// ("The stranger - Albert Camus"), which its parse cannot tell (release's
// bookShape), and the identity check accepts either reading in which both
// halves agree (pkg/decision's bookRejection), so the matcher finds what
// the check would accept. A release neither finds -- one whose name no
// shape reads, or reads as some other book -- is looked for by the titles
// its name holds (matchBookNamed), as a search reads it against its item.
func matchBook(ctx context.Context, c client.Client, namespace string, rel schema.Release) ([]commonv1.MediaRef, error) {
	refs, err := matchBookBy(ctx, c, namespace, rel.Author, rel.ParsedTitle)
	if err != nil || len(refs) > 0 {
		return refs, err
	}
	if rel.Author != "" {
		if refs, err = matchBookBy(ctx, c, namespace, rel.ParsedTitle, rel.Author); err != nil || len(refs) > 0 {
			return refs, err
		}
	}
	return matchBookNamed(ctx, c, namespace, rel)
}

// matchBookNamed finds the book a release's name holds whole, for a name
// the author-and-title lookup did not find (owner, 2026-12-14: "The name
// parser for audiobooks/books should be as robust as movies/tv"; a search
// already read such a name against its item, and a feed's release went
// unmatched). The index agent's parse knows two shapes and half of what is
// posted follows neither ("Book.4-Harry.Potter.and.the.Goblet.of.Fire.
// [Full-Cast.Edition].[2026]" names no author at all), so the release
// carries no author and title to look up. Its candidates are the books
// filed under a lead its name gives (decision.BookNameLeads over
// IndexBookTitleLead), and each is judged by the reading a search's
// decision makes (decision.BookNameTitle): the title whole, the author and
// a number at most before it, nothing but tags, the author or a narration
// after it. Of several the name is, the longest title is the one it names
// ("Title (Full-Cast Edition)" over "Title"); several still are ambiguous
// and match none, as everywhere here.
func matchBookNamed(ctx context.Context, c client.Client, namespace string, rel schema.Release) ([]commonv1.MediaRef, error) {
	leads := decision.BookNameLeads(rel.Info.Title)
	if len(leads) == 0 {
		return nil, nil
	}
	books, err := listByKeys[catalogv1alpha1.Book](ctx, c, namespace, IndexBookTitleLead, leads,
		func(l client.ObjectList) []catalogv1alpha1.Book { return l.(*catalogv1alpha1.BookList).Items },
		func() client.ObjectList { return &catalogv1alpha1.BookList{} })
	if err != nil {
		return nil, err
	}
	authors := map[string]*catalogv1alpha1.Author{} // by name; nil for one that is gone
	var best namedBest
	for _, b := range books {
		ref := ptr.Deref(b.Spec.AuthorRef, "")
		author, ok := authors[ref]
		if !ok {
			var a catalogv1alpha1.Author
			switch err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref}, &a); {
			case err == nil:
				author = &a
			case client.IgnoreNotFound(err) != nil:
				return nil, fmt.Errorf("rssmatcher: get author %s: %w", ref, err)
			}
			authors[ref] = author
		}
		if author == nil {
			continue
		}
		t := decision.Target{Kind: commonv1.MediaKindBook, Identity: identity.Book(b, author)}
		best.take(decision.BookNameTitle(t, rel.Info.Title), b.Name,
			ptr.Deref(author.Spec.Monitored, true) && ptr.Deref(b.Spec.Monitored, true))
	}
	return singleMonitored(ctx, commonv1.MediaKindBook, best.names, best.monitored), nil
}

// namedBest keeps the items a name was found to be by their longest title.
type namedBest struct {
	length    int
	names     []string
	monitored []bool
}

// take offers an item the name is by a title of length n: 0 is not the
// item's.
func (b *namedBest) take(n int, name string, monitored bool) {
	switch {
	case n == 0 || n < b.length:
		return
	case n > b.length:
		b.length, b.names, b.monitored = n, nil, nil
	}
	b.names = append(b.names, name)
	b.monitored = append(b.monitored, monitored)
}

func matchBookBy(ctx context.Context, c client.Client, namespace, credit, bookTitle string) ([]commonv1.MediaRef, error) {
	title := release.CleanTitle(bookTitle)
	if title == "" {
		return nil, nil
	}
	authors, err := listByKeys[catalogv1alpha1.Author](ctx, c, namespace, IndexAuthorName, creditKeys(credit),
		func(l client.ObjectList) []catalogv1alpha1.Author { return l.(*catalogv1alpha1.AuthorList).Items },
		func() client.ObjectList { return &catalogv1alpha1.AuthorList{} })
	if err != nil {
		return nil, err
	}
	var names []string
	var monitored []bool
	for _, author := range authors {
		books, err := listByKeys[catalogv1alpha1.Book](ctx, c, namespace, IndexBookAuthorTitle, []string{pairKey(author.Name, title)},
			func(l client.ObjectList) []catalogv1alpha1.Book { return l.(*catalogv1alpha1.BookList).Items },
			func() client.ObjectList { return &catalogv1alpha1.BookList{} })
		if err != nil {
			return nil, err
		}
		for _, b := range books {
			names = append(names, b.Name)
			monitored = append(monitored, ptr.Deref(author.Spec.Monitored, true) && ptr.Deref(b.Spec.Monitored, true))
		}
	}
	return singleMonitored(ctx, commonv1.MediaKindBook, names, monitored), nil
}

// matchAudiobook finds an audiobook by author and title, and failing that
// by the two the other way round, as matchBook does.
func matchAudiobook(ctx context.Context, c client.Client, namespace string, rel schema.Release) ([]commonv1.MediaRef, error) {
	refs, err := matchAudiobookBy(ctx, c, namespace, rel.Author, rel.ParsedTitle)
	if err != nil || len(refs) > 0 {
		return refs, err
	}
	if rel.Author != "" {
		if refs, err = matchAudiobookBy(ctx, c, namespace, rel.ParsedTitle, rel.Author); err != nil || len(refs) > 0 {
			return refs, err
		}
	}
	return matchAudiobookNamed(ctx, c, namespace, rel)
}

// matchAudiobookNamed is matchBookNamed for an audiobook, which carries its
// own authors and narrators.
func matchAudiobookNamed(ctx context.Context, c client.Client, namespace string, rel schema.Release) ([]commonv1.MediaRef, error) {
	leads := decision.BookNameLeads(rel.Info.Title)
	if len(leads) == 0 {
		return nil, nil
	}
	books, err := listByKeys[catalogv1alpha1.Audiobook](ctx, c, namespace, IndexAudiobookTitleLead, leads,
		func(l client.ObjectList) []catalogv1alpha1.Audiobook { return l.(*catalogv1alpha1.AudiobookList).Items },
		func() client.ObjectList { return &catalogv1alpha1.AudiobookList{} })
	if err != nil {
		return nil, err
	}
	var best namedBest
	for _, ab := range books {
		t := decision.Target{Kind: commonv1.MediaKindAudiobook, Identity: identity.Audiobook(ab)}
		best.take(decision.BookNameTitle(t, rel.Info.Title), ab.Name, ptr.Deref(ab.Spec.Monitored, true))
	}
	return singleMonitored(ctx, commonv1.MediaKindAudiobook, best.names, best.monitored), nil
}

func matchAudiobookBy(ctx context.Context, c client.Client, namespace, credit, bookTitle string) ([]commonv1.MediaRef, error) {
	title := release.CleanTitle(bookTitle)
	if title == "" {
		return nil, nil
	}
	var keys []string
	for _, ck := range creditKeys(credit) {
		keys = append(keys, pairKey(ck, title))
	}
	books, err := listByKeys[catalogv1alpha1.Audiobook](ctx, c, namespace, IndexAudiobookAuthorTitle, keys,
		func(l client.ObjectList) []catalogv1alpha1.Audiobook { return l.(*catalogv1alpha1.AudiobookList).Items },
		func() client.ObjectList { return &catalogv1alpha1.AudiobookList{} })
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(books))
	monitored := make([]bool, 0, len(books))
	for _, ab := range books {
		names = append(names, ab.Name)
		monitored = append(monitored, ptr.Deref(ab.Spec.Monitored, true))
	}
	return singleMonitored(ctx, commonv1.MediaKindAudiobook, names, monitored), nil
}

func matchIssue(ctx context.Context, c client.Client, namespace string, rel schema.Release) ([]commonv1.MediaRef, error) {
	number := decision.IssueNumberKey(rel.Issue)
	if number == "" {
		return nil, nil
	}
	comics, err := listByKeys[catalogv1alpha1.Comic](ctx, c, namespace, IndexComicTitle, []string{release.CleanTitle(rel.ParsedTitle)},
		func(l client.ObjectList) []catalogv1alpha1.Comic { return l.(*catalogv1alpha1.ComicList).Items },
		func() client.ObjectList { return &catalogv1alpha1.ComicList{} })
	if err != nil {
		return nil, err
	}
	var names []string
	var monitored []bool
	for _, comic := range comics {
		issues, err := listByKeys[catalogv1alpha1.Issue](ctx, c, namespace, IndexIssueComicNumber, []string{comic.Name + "#" + number},
			func(l client.ObjectList) []catalogv1alpha1.Issue { return l.(*catalogv1alpha1.IssueList).Items },
			func() client.ObjectList { return &catalogv1alpha1.IssueList{} })
		if err != nil {
			return nil, err
		}
		for _, iss := range issues {
			names = append(names, iss.Name)
			monitored = append(monitored, ptr.Deref(comic.Spec.Monitored, true) && ptr.Deref(iss.Spec.Monitored, true))
		}
	}
	return singleMonitored(ctx, commonv1.MediaKindIssue, names, monitored), nil
}
