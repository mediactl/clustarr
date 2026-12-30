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

package window_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/window"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// personRecord is the signals of a person who did watches and has the wanted
// titles on a watchlist, built by signals.Build as the feed builds them.
func personRecord(titles []recommend.Title, pr *recommend.PersonProfile, wanted []string, watches ...recommendtest.Watch) signals.Record {
	byID := map[string]recommend.Title{}
	for _, t := range titles {
		byID[t.ID] = t
	}
	item := func(id string) signals.Item {
		t := byID[id]
		return signals.Item{Kind: t.Kind, Name: t.Name, TmdbID: t.TmdbID, TvdbID: t.TvdbID, Title: t.Title, Year: t.Year}
	}
	ago := func(days float64) time.Time {
		return recommendtest.Now.Add(-time.Duration(days * float64(recommendtest.Day)))
	}
	in := signals.Input{Items: map[string]signals.Item{}, Wanted: map[string]time.Time{}}
	for _, w := range watches {
		in.Items[w.ID] = item(w.ID)
		in.Plays = append(in.Plays, signals.Play{ID: w.ID, At: ago(w.DaysAgo)})
		st := signals.Standing{ID: w.ID, Count: 1, LastAt: ago(w.DaysAgo)}
		if w.Rating > 0 {
			st.Rated, st.Rating, st.RatedAt = true, w.Rating, ago(w.DaysAgo)
		}
		in.Standings = append(in.Standings, st)
	}
	for _, id := range wanted {
		in.Items[id] = item(id)
		in.Wanted[id] = ago(3)
	}
	rec := signals.Build(signals.Record{Account: recommendtest.Account, Username: "owner"}, in, recommendtest.Now)
	rec.Profile = pr
	return rec
}

func topOf(pr *recommend.PersonProfile, wanted []string, watches ...recommendtest.Watch) (window.Window, *profile.Profile) {
	titles := recommendtest.Catalog()
	p := profile.Build(personRecord(titles, pr, wanted, watches...), titles, nil, recommendtest.Now)
	return window.Top(p, recommendtest.Section, recommend.KindMovie, window.RebuildSize, nil), p
}

// TestALikeIsAReasonAndAnAvoidIsNone: a person with nothing in their record
// and a liked topic is shown the titles of the topic, and not one an avoid
// of theirs also matches.
func TestALikeIsAReasonAndAnAvoidIsNone(t *testing.T) {
	w, _ := topOf(&recommend.PersonProfile{Likes: []string{"comedy"}}, nil)
	require.True(t, w.Thin)
	require.Len(t, w.Entries, 14, "the comedy films")
	for _, e := range w.Entries {
		assert.True(t, strings.HasPrefix(e.ID, "m3"), e.ID)
	}
	// Slapstick is avoided: the likes still list the rest of the comedies.
	w, _ = topOf(&recommend.PersonProfile{Likes: []string{"comedy"}, Avoids: []string{"slapstick"}}, nil)
	assert.Empty(t, w.Entries, "every comedy of the fixture is slapstick")
	w, _ = topOf(&recommend.PersonProfile{Likes: []string{"comedy"}, Avoids: []string{"comedy-theme-3"}}, nil)
	require.Len(t, w.Entries, 13)
	assert.NotContains(t, w.IDs(), recommendtest.ID("comedy", 3))
}

// TestAWatchlistPullsThePicksTowardWhatResemblesIt: six crime films on their
// watchlist and nothing watched: the window is the crime films, and not the
// better rated shelves; and a watchlist makes the person no less thin, since
// a want is not a watch.
func TestAWatchlistPullsThePicksTowardWhatResemblesIt(t *testing.T) {
	var wanted []string
	for n := range window.ThinTitles + 1 {
		wanted = append(wanted, recommendtest.ID("crime", n))
	}
	w, p := topOf(nil, wanted)
	require.True(t, w.Thin, "a watchlist makes no pool")
	require.NotEmpty(t, w.Entries)
	for _, e := range w.Entries {
		assert.True(t, strings.HasPrefix(e.ID, "m1"), "%s resembles what they want", e.ID)
		assert.Positive(t, e.Affinity)
		assert.True(t, p.Reasoned(e.ID))
	}
	for _, id := range wanted {
		assert.NotContains(t, w.IDs(), id, "it is on their list already")
	}
	// The same person with no list has nothing.
	w, _ = topOf(nil, nil)
	assert.Empty(t, w.Entries)
}

// TestAnAvoidedTitleIsInNoWindow: the full path and the thin path alike.
func TestAnAvoidedTitleIsInNoWindow(t *testing.T) {
	avoid := &recommend.PersonProfile{Avoids: []string{"heist"}}
	for name, watches := range map[string][]recommendtest.Watch{"thin": recommendtest.Loved()[2:4], "full": recommendtest.Loved()} {
		w, _ := topOf(avoid, nil, watches...)
		assert.Equal(t, name == "thin", w.Thin, name)
		for _, e := range w.Entries {
			assert.False(t, strings.HasPrefix(e.ID, "m1"), "%s: %s: every crime film has the keyword", name, e.ID)
		}
	}
	w, _ := topOf(nil, nil, recommendtest.Loved()...)
	assert.True(t, slices.ContainsFunc(w.IDs(), func(id string) bool { return strings.HasPrefix(id, "m1") }), "the control: with no avoid the crime films are in the window")
}
