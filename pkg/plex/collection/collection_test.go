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

package collection_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plex/collection"
)

type counting struct {
	by    map[string]string
	asked int
}

func (c *counting) Section(_ context.Context, guid string) (string, error) {
	c.asked++
	return c.by[guid], nil
}

func movie(name, plexID string) *catalogv1.Movie {
	m := &catalogv1.Movie{}
	m.Name = name
	if plexID != "" {
		m.Status.Metadata = &catalogv1.MovieMetadata{ExternalIDs: map[string]string{"plex": plexID}}
	}
	return m
}

func TestAPlacerRemembersASectionFoundAndAsksAgainForNone(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	plex := &counting{by: map[string]string{"plex://movie/aaa": "Movies"}}
	p := &collection.Placer{Plex: plex, Clock: func() time.Time { return now }}

	for range 2 {
		at, err := p.Place(t.Context(), movie("contact", "aaa"))
		require.NoError(t, err)
		assert.Equal(t, collection.Shelf{Section: "Movies", ItemType: catalogv1.PlexItemMovie}, at)
	}
	assert.Equal(t, 1, plex.asked, "a found section is remembered")

	for range 2 {
		at, err := p.Place(t.Context(), movie("new", "bbb"))
		require.NoError(t, err)
		assert.Zero(t, at)
	}
	assert.Equal(t, 3, plex.asked, "none found is asked again: the title may reach Plex")

	at, err := p.Place(t.Context(), movie("unmatched", ""))
	require.NoError(t, err)
	assert.Zero(t, at, "no Plex id, no question")
	assert.Equal(t, 3, plex.asked)

	now = now.Add(collection.DefaultTTL)
	_, err = p.Place(t.Context(), movie("contact", "aaa"))
	require.NoError(t, err)
	assert.Equal(t, 4, plex.asked, "asked again after the TTL")
}

func TestAGroupKeepsEachShelfsMembersOnceInOrder(t *testing.T) {
	var g collection.Group
	movies := collection.Shelf{Section: "Movies", ItemType: catalogv1.PlexItemMovie}
	anime := collection.Shelf{Section: "Anime", ItemType: catalogv1.PlexItemMovie}
	g.Add(movies, movie("b", ""))
	g.Add(anime, movie("x", ""))
	g.Add(movies, movie("a", ""))
	g.Add(movies, movie("b", ""))
	assert.Equal(t, []collection.Shelf{movies, anime}, g.Shelves())
	items := g.Members(movies).Items
	require.Len(t, items, 2)
	assert.Equal(t, "b", *items[0].Name)
	assert.Equal(t, "a", *items[1].Name)
	assert.Equal(t, "Movie", *items[0].Kind)
	assert.NotEqual(t, collection.Name("p", movies), collection.Name("p", anime), "a section is in the name")
}
