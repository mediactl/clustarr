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

// Package identity is what names a catalog item: its identity, what a
// release's title must name to be it (pkg/decision's identity check), and
// the keys the agents look an item up by in the library store's index
// tables. The search and RSS workers read both; the manager registers the
// indexes, whose rows its indexer keeps with these extractors (the
// ADR-0025 batch, E4), so they live apart from the workers the manager
// never links.
package identity

import (
	"regexp"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/decision"
)

// Album is the decision.Identity of an Album of artist: the album title,
// the artist's name and sort name as its creators (a sort name like
// "Beatles, The" is keyed both ways round by the identity check), the year
// of its first release, and the year of each edition it accepts
// (albumEditionYears). artist may be nil, which leaves Creators empty and
// fails every release closed on its artist.
func Album(a *catalogv1alpha1.Album, artist *catalogv1alpha1.Artist) decision.Identity {
	var id decision.Identity
	if md := a.Status.Metadata; md != nil {
		id.Titles = AppendTitles(id.Titles, md.Title)
		id.Year = UTCYear(md.ReleaseDate)
		id.EditionYears = albumEditionYears(a)
	}
	if artist != nil && artist.Status.Metadata != nil {
		id.Creators = AppendTitles(id.Creators, artist.Status.Metadata.Name, artist.Status.Metadata.SortName)
	}
	return id
}

// Book is the decision.Identity of a Book by author: its title, the
// "Title: Subtitle" form a release often carries, every edition's own title
// (a translated or retitled edition is the same work), and the author's name
// and sort name as creators. author is nil for a standalone book, which
// leaves Creators empty: the identity check then fails every release closed
// on its author rather than accept one by title alone.
func Book(b *catalogv1alpha1.Book, author *catalogv1alpha1.Author) decision.Identity {
	var id decision.Identity
	if md := b.Status.Metadata; md != nil {
		id.Titles = AppendTitles(id.Titles, md.Title, withSubtitle(md.Title, md.Subtitle))
		for _, e := range md.Editions {
			id.Titles = AppendTitles(id.Titles, e.Title)
		}
		id.Year = UTCYear(md.ReleaseDate)
	}
	if author != nil && author.Status.Metadata != nil {
		id.Creators = AppendTitles(id.Creators, author.Status.Metadata.Name, author.Status.Metadata.SortName)
	}
	return id
}

// Audiobook is the decision.Identity of an Audiobook: its title and
// "Title: Subtitle" form, and every author Audible lists as its creators.
// Narrators are not creators: a release names the author, and matching a
// narrator would let a different book read by the same voice through.
func Audiobook(ab *catalogv1alpha1.Audiobook) decision.Identity {
	var id decision.Identity
	md := ab.Status.Metadata
	if md == nil {
		return id
	}
	id.Titles = AppendTitles(id.Titles, md.Title, withSubtitle(md.Title, md.Subtitle), WithoutBookNumber(md.Title))
	for _, a := range md.Authors {
		id.Creators = AppendTitles(id.Creators, a.Name)
	}
	id.Narrators = AppendTitles(id.Narrators, md.Narrators...)
	id.Year = UTCYear(md.ReleaseDate)
	return id
}

// bookNumberSuffix is the place in its series Audible writes after a title:
// "Harry Potter and the Sorcerer's Stone, Book 1".
var bookNumberSuffix = regexp.MustCompile(`(?i)\s*,\s*(?:book|volume|vol\.?|part)\s+\d+\s*$`)

// WithoutBookNumber is title without the place in its series that Audible
// appends ("..., Book 1"), or "" when it carries none. No release writes
// that suffix: the book is posted as "Harry Potter and the Sorcerer's
// Stone", so the title with it is neither found by a query nor matched by a
// name (talos, 2026-12-14: a person's search for it answered nothing). It
// is the same book, not another edition, so the title without it is one of
// the item's titles and the one a search asks for.
func WithoutBookNumber(title string) string {
	if loc := bookNumberSuffix.FindStringIndex(title); loc != nil && loc[0] > 0 {
		return title[:loc[0]]
	}
	return ""
}

// Issue is the decision.Identity of an Issue of comic: the COMIC's
// (volume's) title and its alternate titles, because that is what a
// release names -- a manga's romanized title as often as its English one,
// as a series' alternate titles are its (2026-12-03 parity audit) -- the
// issue's own
// number, and the year of the issue's cover date. There is deliberately no
// fallback to the volume's start year when the issue has no date: a volume
// runs for years, and bounding issue 50 by the year issue 1 came out would
// reject every correct release of it.
func Issue(iss *catalogv1alpha1.Issue, comic *catalogv1alpha1.Comic) decision.Identity {
	id := decision.Identity{Issue: iss.Spec.Number, Year: UTCYear(iss.Status.Date)}
	if comic != nil && comic.Status.Metadata != nil {
		id.Titles = AppendTitles(id.Titles, comic.Status.Metadata.Title)
		id.Titles = AppendTitles(id.Titles, comic.Status.Metadata.AlternateTitles...)
	}
	return id
}

// withSubtitle is the "Title: Subtitle" form, or "" when there is no
// subtitle (AppendTitles drops it).
func withSubtitle(title, subtitle string) string {
	if title == "" || subtitle == "" {
		return ""
	}
	return title + ": " + subtitle
}

// albumEditionYears is the UTC year of each release of a's group the album
// accepts -- every release while spec.anyReleaseOk (the default), else only
// the one its tracks come from (status.metadata.selectedReleaseID, or the
// spec.releaseID pin before one is selected) -- each once, undated releases
// left out: a remaster released decades after the original is then the
// album it is (decision.Identity.EditionYears).
func albumEditionYears(a *catalogv1alpha1.Album) []int {
	md := a.Status.Metadata
	if md == nil {
		return nil
	}
	anyOK := ptr.Deref(a.Spec.AnyReleaseOk, true)
	selected := md.SelectedReleaseID
	if selected == "" {
		selected = ptr.Deref(a.Spec.ReleaseID, "")
	}
	var years []int
	seen := map[int]bool{}
	for _, r := range md.Releases {
		if !anyOK && r.ID != selected {
			continue
		}
		if y := UTCYear(r.ReleaseDate); y != 0 && !seen[y] {
			seen[y] = true
			years = append(years, y)
		}
	}
	return years
}

// UTCYear is t's year in UTC, 0 when t is unknown. metav1.Time decodes into
// the local zone, and a year read locally is wrong by one near New Year.
func UTCYear(t *metav1.Time) int {
	if t == nil || t.IsZero() {
		return 0
	}
	return t.UTC().Year()
}

// AppendTitles appends each non-empty title to dst that dst does not
// already hold, in order.
func AppendTitles(dst []string, titles ...string) []string {
	for _, t := range titles {
		if t == "" {
			continue
		}
		dup := false
		for _, have := range dst {
			if have == t {
				dup = true
				break
			}
		}
		if !dup {
			dst = append(dst, t)
		}
	}
	return dst
}
