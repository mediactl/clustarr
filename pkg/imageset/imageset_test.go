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

package imageset_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/imageset"
)

// MediUX's export for Cyberpunk: Edgerunners (set 38985, by RandalPink87),
// as the owner gave it in 2026-10, before MediUX moved to mediux.io: the
// show's poster, each season's poster and each episode's thumbnail, keyed by
// the show's TheTVDB id; no background. Its links are to a host that
// answers no more.
const edgerunners = `384541: # TVDB id for Cyberpunk: Edgerunners. Set by RandalPink87 on MediUX. https://mediux.pro/sets/38985
  url_poster: https://api.mediux.pro/assets/3cec73e6-4f43-4b49-b7b4-2ca132b8e49a
  seasons:
    1:
      url_poster: https://api.mediux.pro/assets/4aa6df5a-66a7-411b-83fb-960a449f44e0
      episodes:
        1:
          url_poster: https://api.mediux.pro/assets/a0e12102-0983-4eb9-993f-5f8bf49ee7b8
        2:
          url_poster: https://api.mediux.pro/assets/0df0d794-adf0-4f76-b7e4-46f4e01a4758
        10:
          url_poster: https://api.mediux.pro/assets/7734bc4b-9118-43b1-bee5-c40eb55f5f22
    2:
      url_poster: https://api.mediux.pro/assets/6dee8b27-cddf-404c-954a-b3561b54c6ab
      episodes:
        1:
          url_poster: https://api.mediux.pro/assets/250cb54e-8164-4429-9ef2-11563863b2cc
`

func TestParseReadsMediUXsExportFromBeforeItsMove(t *testing.T) {
	entries, err := imageset.Parse(edgerunners)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	e := entries[0]
	require.Equal(t, "384541", e.ID)
	require.Equal(t, []catalogv1.ArtworkOverride{
		{Type: catalogv1.ImageTypePoster, URL: "https://img.mediux.io/assets/jpg/3cec73e6-4f43-4b49-b7b4-2ca132b8e49a.jpg"},
	}, e.Artwork, "a poster and no background, at the address MediUX serves it from now")
	one, two, ten := int32(1), int32(2), int32(10)
	require.Equal(t, []catalogv1.SeasonArtworkOverride{
		{Season: 1, Type: catalogv1.ImageTypePoster, URL: "https://img.mediux.io/assets/jpg/4aa6df5a-66a7-411b-83fb-960a449f44e0.jpg"},
		{Season: 1, Episode: &one, Type: catalogv1.ImageTypeScreenshot, URL: "https://img.mediux.io/assets/jpg/a0e12102-0983-4eb9-993f-5f8bf49ee7b8.jpg"},
		{Season: 1, Episode: &two, Type: catalogv1.ImageTypeScreenshot, URL: "https://img.mediux.io/assets/jpg/0df0d794-adf0-4f76-b7e4-46f4e01a4758.jpg"},
		{Season: 1, Episode: &ten, Type: catalogv1.ImageTypeScreenshot, URL: "https://img.mediux.io/assets/jpg/7734bc4b-9118-43b1-bee5-c40eb55f5f22.jpg"},
		{Season: 2, Type: catalogv1.ImageTypePoster, URL: "https://img.mediux.io/assets/jpg/6dee8b27-cddf-404c-954a-b3561b54c6ab.jpg"},
		{Season: 2, Episode: &one, Type: catalogv1.ImageTypeScreenshot, URL: "https://img.mediux.io/assets/jpg/250cb54e-8164-4429-9ef2-11563863b2cc.jpg"},
	}, e.SeasonArtwork, "seasons then episodes, in number order, episode 10 after 2")
	got, ok := imageset.For(entries, "384541")
	require.True(t, ok)
	require.Equal(t, e, got)
	got, ok = imageset.For(entries, "999")
	require.True(t, ok, "the only entry stands for an item whose id it does not name")
	require.Equal(t, e, got)
}

func TestParseReadsThePosterDBIdsAndStringKeys(t *testing.T) {
	entries, err := imageset.Parse(`
"603":
  tpdb_poster: 12345
  tpdb_background: "67890"
  seasons:
    "0":
      tpdb_poster: 1
"604": {}
`)
	require.NoError(t, err)
	require.Len(t, entries, 1, "an entry with no image is left out")
	require.Equal(t, []catalogv1.ArtworkOverride{
		{Type: catalogv1.ImageTypePoster, URL: "https://theposterdb.com/api/assets/12345"},
		{Type: catalogv1.ImageTypeFanart, URL: "https://theposterdb.com/api/assets/67890"},
	}, entries[0].Artwork)
	require.Equal(t, []catalogv1.SeasonArtworkOverride{{Season: 0, Type: catalogv1.ImageTypePoster, URL: "https://theposterdb.com/api/assets/1"}}, entries[0].SeasonArtwork)
	_, ok := imageset.For(append(entries, imageset.Entry{ID: "x"}), "nope")
	require.False(t, ok, "two entries and neither is the item's")
}

func TestParseRefusesWhatIsNoSet(t *testing.T) {
	_, err := imageset.Parse("")
	require.True(t, errors.Is(err, imageset.ErrNoEntries))
	_, err = imageset.Parse("1:\n  seasons:\n    x:\n      url_poster: https://a/b\n")
	require.ErrorContains(t, err, "season")
	_, err = imageset.Parse("1:\n  seasons:\n    1:\n      episodes:\n        0:\n          url_poster: https://a/b\n")
	require.ErrorContains(t, err, "episode")
	_, err = imageset.Parse("- not a map")
	require.Error(t, err)
}

// export is an export MediUX answered with, kept unchanged
// (test/data/imageset).
func export(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "test", "data", "imageset", name))
	require.NoError(t, err)
	return string(b)
}

// Since its move MediUX exports a Kometa metadata file: the entries under
// one metadata key, each keyed by MediUX's own name for it and naming its
// item in match.mapping_id, the show's TheTVDB id.
func TestParseReadsMediUXsExport(t *testing.T) {
	entries, err := imageset.Parse(export(t, "mediux-show-set-41471.yaml"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	e := entries[0]
	require.Equal(t, "384541", e.ID, "the id the entry matches by, not its key show-105248-set-41471")
	require.Equal(t, []catalogv1.ArtworkOverride{
		{Type: catalogv1.ImageTypePoster, URL: "https://img.mediux.io/assets/jpg/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.jpg"},
		{Type: catalogv1.ImageTypeFanart, URL: "https://img.mediux.io/assets/jpg/e327acb6-82be-4b4e-9668-c3a1458b76bd.jpg"},
	}, e.Artwork)
	one := int32(1)
	require.Contains(t, e.SeasonArtwork, catalogv1.SeasonArtworkOverride{Season: 1, Type: catalogv1.ImageTypePoster, URL: "https://img.mediux.io/assets/jpg/aac49b70-9c8e-4eab-838b-4e6e1ead8cc3.jpg"})
	require.Contains(t, e.SeasonArtwork, catalogv1.SeasonArtworkOverride{Season: 1, Episode: &one, Type: catalogv1.ImageTypeScreenshot, URL: "https://img.mediux.io/assets/jpg/a750367b-41be-4e75-8514-52dd0efae9f0.jpg"})
	require.Len(t, e.SeasonArtwork, 22, "two seasons' posters and twenty titlecards")
	_, ok := imageset.For(entries, "384541")
	require.True(t, ok)

	film, err := imageset.Parse(export(t, "mediux-movie-set-28860.yaml"))
	require.NoError(t, err)
	require.Len(t, film, 1)
	require.Equal(t, "603", film[0].ID, "a film's is its TMDB id")
	require.Len(t, film[0].Artwork, 2)
	require.Empty(t, film[0].SeasonArtwork)
}

// A set's logo is the item's logo, and its square art the item's square art. Neither export kept here has one, so
// the line is added to the show's, where MediUX's guide says it goes: beside
// url_poster.
func TestParseKeepsASetsLogo(t *testing.T) {
	const logo = "https://img.mediux.io/assets/original/6d5b60e2-ad28-4e03-8dcf-dddbcbdec4fc.png"
	doc := export(t, "mediux-show-set-41471.yaml")
	const after = "    url_background: "
	require.Contains(t, doc, after)
	doc = strings.Replace(doc, after, "    url_logo: \""+logo+"\"\n    url_square_art: \"https://img.mediux.io/assets/jpg/7733b956-cde0-4ee1-be99-1b5dfc0aed1f.jpg\"\n"+after, 1)

	entries, err := imageset.Parse(doc)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, []catalogv1.ArtworkOverride{
		{Type: catalogv1.ImageTypePoster, URL: "https://img.mediux.io/assets/jpg/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.jpg"},
		{Type: catalogv1.ImageTypeFanart, URL: "https://img.mediux.io/assets/jpg/e327acb6-82be-4b4e-9668-c3a1458b76bd.jpg"},
		{Type: catalogv1.ImageTypeLogo, URL: logo},
		{Type: catalogv1.ImageTypeSquareArt, URL: "https://img.mediux.io/assets/jpg/7733b956-cde0-4ee1-be99-1b5dfc0aed1f.jpg"},
	}, entries[0].Artwork, "the logo as it was linked")

	// The older shape takes one too, and a set that is only a logo is a set.
	entries, err = imageset.Parse("603:\n  url_logo: " + logo + "\n")
	require.NoError(t, err)
	require.Equal(t, []catalogv1.ArtworkOverride{{Type: catalogv1.ImageTypeLogo, URL: logo}}, entries[0].Artwork)
}

// A show MediUX has no TheTVDB id for is exported with mapping_id: null. Its
// entry is kept under its key, which no item's id is, so it stands for the
// item it is pasted on only when it is the document's one entry.
func TestParseKeepsAnEntryThatNamesNoItem(t *testing.T) {
	doc := strings.Replace(export(t, "mediux-show-set-41471.yaml"), "mapping_id: 384541", "mapping_id: null", 1)
	entries, err := imageset.Parse(doc)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "show-105248-set-41471", entries[0].ID)
	_, ok := imageset.For(entries, "384541")
	require.True(t, ok, "the only entry")

	// A boxset's document has an entry for each of its titles.
	both := doc + strings.SplitN(export(t, "mediux-movie-set-28860.yaml"), "metadata:\n", 2)[1]
	entries, err = imageset.Parse(both)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	got, ok := imageset.For(entries, "603")
	require.True(t, ok)
	require.Equal(t, "603", got.ID)
	_, ok = imageset.For(entries, "384541")
	require.False(t, ok, "two entries, and the show's names no item")
}
