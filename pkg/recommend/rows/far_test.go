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

package rows_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

func farIDs(prefix string) []string {
	var out []string
	for i := range 8 {
		out = append(out, rt.FarID(prefix, i))
	}
	return out
}

func farInput(p *profile.Profile) rows.FarInput {
	return rows.FarInput{Taste: p, Section: rt.Section, Kind: recommend.KindMovie}
}

func TestTheFarBandIsWhatSharesATheme(t *testing.T) {
	p := rt.FarProfile(true, nil, panelWatches()...)
	srcs := rows.Far(farInput(p))
	require.NotEmpty(t, srcs)
	crime := srcs[0]
	assert.Equal(t, []string{rt.ID("crime", 0), rt.ID("crime", 1)}, sorted(crime.Seeds), "the heaviest pool is the crime one")

	for _, id := range crime.Candidates {
		for _, s := range crime.Seeds {
			assert.LessOrEqual(t, p.Surface(id, s), rows.FarMaxSurface, "%s surface to %s", id, s)
		}
	}
	assert.ElementsMatch(t, farIDs(rt.ComplementPrefix), crime.Candidates,
		"every film that holds the crime themes in another genre, era and language, and no other")
	for _, id := range farIDs(rt.NearPrefix) {
		assert.NotContains(t, crime.Candidates, id, "a film that looks like the seeds is their neighbour: its surface is over the bound")
	}
	for _, id := range farIDs(rt.DecoyPrefix) {
		assert.NotContains(t, crime.Candidates, id, "a film with no theme in common is far, not a complement")
	}
}

func TestTheFarBandLeavesOutWhatIsOnAnotherRowOrPassedOver(t *testing.T) {
	p := rt.FarProfile(true, nil, panelWatches()...)
	comps := farIDs(rt.ComplementPrefix)
	in := farInput(p)
	in.Taken = func(id string) bool { return id == comps[0] }
	in.Passed = func(id string) bool { return id == comps[1] }
	srcs := rows.Far(in)
	require.NotEmpty(t, srcs)
	assert.NotContains(t, srcs[0].Candidates, comps[0], "on another row of theirs")
	assert.NotContains(t, srcs[0].Candidates, comps[1], "passed over")
	assert.Len(t, srcs[0].Candidates, len(comps)-2)
}

func TestALoneSeedIsASource(t *testing.T) {
	p := rt.FarProfile(true, nil, rt.Watch{ID: rt.ID("crime", 1), DaysAgo: 5, Rating: 10})
	srcs := rows.Far(farInput(p))
	require.Len(t, srcs, 1)
	assert.Equal(t, []string{rt.ID("crime", 1)}, srcs[0].Seeds)
	assert.ElementsMatch(t, farIDs(rt.ComplementPrefix), srcs[0].Candidates)
}

func TestAPersonWithNoSeedHasNoSource(t *testing.T) {
	p := rt.FarProfile(true, nil, rt.Watch{ID: rt.ID("comedy", 0), DaysAgo: 8, Rating: 2})
	assert.Empty(t, rows.Far(farInput(p)), "a dislike is no seed")
}

// farWorld is n taste clusters of two seeds and a complement each, in a
// library of its own, so more sources than FarSources have a complement.
func farWorld(n int) ([]recommend.Title, []rt.Watch) {
	var titles []recommend.Title
	var ws []rt.Watch
	for k := range n {
		mk := func(name string, i int, genres, kw []string, year int32) recommend.Title {
			id := int64(5000 + k*10 + i)
			return recommend.Title{
				ID: recommend.TitleID(recommend.KindMovie, id), Kind: recommend.KindMovie, TmdbID: id,
				Title: fmt.Sprintf("%s %d", name, k), Name: fmt.Sprintf("%s-%d", name, k), Year: year,
				Genres: genres, Keywords: kw, Directors: []string{fmt.Sprintf("%s-director-%d", name, k)},
				Cast: []string{fmt.Sprintf("%s-actor-%d", name, k)}, Franchise: fmt.Sprintf("%s-franchise-%d", name, k),
				Language: "en", Runtime: 100, Certification: "R", Rating: 8, Votes: 5000, OnServer: true,
				Section: rt.Section, AddedAt: rt.Now.Add(-90 * rt.Day),
			}
		}
		kw := []string{fmt.Sprintf("w%d", k), fmt.Sprintf("w%d", k+10), fmt.Sprintf("k%d-c", k)}
		a := mk("seedA", 0, []string{fmt.Sprintf("home-%d", k)}, append(slices.Clone(kw), fmt.Sprintf("a%d", k)), 1980+int32(k))
		b := mk("seedB", 1, []string{fmt.Sprintf("home-%d", k)}, append(slices.Clone(kw), fmt.Sprintf("b%d", k)), 1980+int32(k))
		c := mk("comp", 2, []string{fmt.Sprintf("away-%d", k)}, append(slices.Clone(kw[:2]), fmt.Sprintf("c%d", k)), 1950+int32(k))
		titles = append(titles, a, b, c)
		// The lower the k, the heavier: the later ones are watched longer ago.
		ws = append(ws, rt.Watch{ID: a.ID, DaysAgo: float64(5 + 40*k), Rating: 10}, rt.Watch{ID: b.ID, DaysAgo: float64(6 + 40*k), Rating: 10})
	}
	// Fillers give the library a spread of pairs, so that a resemblance is
	// read against something: each holds three of thirty keywords and one
	// of six genres.
	for i := range 90 {
		id := int64(6000 + i)
		titles = append(titles, recommend.Title{
			ID: recommend.TitleID(recommend.KindMovie, id), Kind: recommend.KindMovie, TmdbID: id,
			Title: fmt.Sprintf("filler %d", i), Name: fmt.Sprintf("filler-%d", i), Year: 1960 + int32(i%50),
			Genres:    []string{fmt.Sprintf("g%d", i%6)},
			Keywords:  []string{fmt.Sprintf("w%d", i%30), fmt.Sprintf("w%d", (i*7+3)%30), fmt.Sprintf("w%d", (i*11+5)%30)},
			Directors: []string{fmt.Sprintf("fd%d", i%25)}, Cast: []string{fmt.Sprintf("fa%d", i%40)},
			Language: "en", Runtime: 100, Certification: "R", Rating: 6, Votes: 500, OnServer: true,
			Section: rt.Section, AddedAt: rt.Now.Add(-90 * rt.Day),
		})
	}
	return titles, ws
}

func TestAtMostThreeSourcesAndTheHeaviestFirst(t *testing.T) {
	titles, ws := farWorld(5)
	p := profile.Build(rt.Record(true, titles, ws...), titles, nil, rt.Now)
	require.GreaterOrEqual(t, len(p.Pools(rt.Section, recommend.KindMovie)), 4, "the fixture makes a pool for each cluster")
	srcs := rows.Far(farInput(p))
	require.Len(t, srcs, rows.FarSources)
	for i, src := range srcs {
		assert.Len(t, src.Seeds, 2)
		assert.Contains(t, src.Seeds, recommend.TitleID(recommend.KindMovie, int64(5000+i*10)), "source %d is cluster %d, the heavier first", i, i)
		assert.NotEmpty(t, src.Candidates)
		assert.LessOrEqual(t, len(src.Candidates), rows.FarPerSource)
		for _, other := range srcs[i+1:] {
			assert.NotEqual(t, src.Candidates, other.Candidates, "a title answers one source")
		}
	}
	w0, _ := p.Weight(srcs[0].Seeds[0])
	w2, _ := p.Weight(srcs[2].Seeds[0])
	assert.Greater(t, w0.Pull(), w2.Pull(), "heaviest lasting pull first")
}

func sorted(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}
