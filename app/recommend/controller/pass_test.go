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

package controller_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/metadata/extended"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// passRig is a pass over the signals a real feed wrote from the rig's
// Plex: the pass reads nothing else of what people watched.
type passRig struct {
	*rig
	pass *controller.Pass
	ext  events.KV
	hist events.KV
}

func newPassRig(t *testing.T) *passRig {
	t.Helper()
	r := newRig(t, append(library(), people()...)...)
	ext, hist := r.bus.KV(events.BucketMetadataExtended), r.bus.KV(events.BucketRecommendHistory)
	return &passRig{rig: r, ext: ext, hist: hist, pass: &controller.Pass{
		Reader: r.client, Namespace: ns, Signals: r.sig, Extended: ext, History: hist,
		Every: 24 * time.Hour, Clock: r.clock.Now,
	}}
}

// once reads Plex into the signals, then passes.
func (r *passRig) once(t *testing.T) map[int64]recommend.History {
	t.Helper()
	require.NoError(t, r.feed.Once(t.Context()))
	require.NoError(t, r.pass.Once(t.Context()))
	hs, err := recommend.Histories(t.Context(), r.hist)
	require.NoError(t, err)
	out := map[int64]recommend.History{}
	for _, h := range hs {
		out[h.Account] = h
	}
	return out
}

func putDoc(t *testing.T, kv events.KV, kind commonv1.MediaKind, uid types.UID, similar ...extended.Similar) {
	t.Helper()
	b, err := extended.Encode(extended.Doc{Similar: similar})
	require.NoError(t, err)
	_, err = kv.Put(t.Context(), extended.Key(kind, uid), b)
	require.NoError(t, err)
}

func candidates(cs []recommend.Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Title)
	}
	return out
}

func TestAPassWritesEachManagedPersonsHistoryAndTheTitlesTheirWatchingRecommends(t *testing.T) {
	r := newPassRig(t)
	p := r.plex
	p.play(1, guidArrival, at(3))
	p.episode(1, guidSeverance, 1, 1, at(1))
	p.play(1, "plex://movie/zzz9", at(2)) // not in the library
	p.episode(friend, guidSeverance, 1, 2, at(5))
	p.play(friend, guidArrival, at(6))
	p.play(friend, guidAnnihilation, at(7))
	p.play(gone, guidArrival, at(2))
	p.play(homeUser, guidArrival, at(2))
	putDoc(t, r.ext, commonv1.MediaKindMovie, "u-arrival",
		extended.Similar{Title: "Interstellar", Year: 2014, TmdbID: 157336, Poster: "https://image.tmdb.org/t/p/w500/i.jpg"},
		extended.Similar{Title: "Annihilation", Year: 2018, TmdbID: 300668})
	putDoc(t, r.ext, commonv1.MediaKindSeries, "u-severance",
		extended.Similar{Title: "Dark", Year: 2017, TmdbID: 70523})

	byAccount := r.once(t)
	require.Len(t, byAccount, 2, "the owner and the Active friend; never the removed user or the Home member")
	for _, h := range byAccount {
		assert.Equal(t, now, h.BuiltAt)
	}
	mine := byAccount[owner]
	assert.Equal(t, "owner", mine.Username)
	assert.True(t, mine.Owner, "a list that names nobody is the owner's")
	assert.False(t, byAccount[friend].Owner)
	assert.Equal(t, []string{"Interstellar", "Annihilation", "Dark"}, candidates(mine.Candidates))
	assert.Equal(t, "https://image.tmdb.org/t/p/w500/i.jpg", mine.Candidates[0].Poster, "a candidate carries its document's poster")
	assert.Equal(t, []string{"Arrival (2016)"}, mine.Candidates[0].Because)
	assert.False(t, mine.Candidates[0].InLibrary)
	assert.True(t, mine.Candidates[1].InLibrary, "Annihilation is in the library, and the owner has not watched it")
	require.Len(t, mine.Recent, 2)
	assert.Equal(t, "Severance", mine.Recent[0].Title, "most recent first")
	assert.Equal(t, recommend.KindSeries, mine.Recent[0].Kind)
	assert.Equal(t, int64(95396), mine.Recent[0].TmdbID, "a series' TMDB id from its metadata")
	assert.Equal(t, at(1), mine.Recent[0].ViewedAt)

	theirs := byAccount[friend]
	assert.Equal(t, []string{"Interstellar", "Dark"}, candidates(theirs.Candidates),
		"the friend watched Annihilation, though it has no extended document yet")
	assert.Len(t, theirs.Recent, 3)
}

// Owner, 2026-12-16: "Make marked-as-watched count". A title marked as
// watched is in no watch history Plex's API answers (talos: Brazil); it is
// a row of Plex's own table, so anyone's mark counts now, not the owner's
// alone, and what they marked is never recommended to them.
func TestWhatSomeoneMarkedAsWatchedIsWatched(t *testing.T) {
	r := newPassRig(t)
	r.plex.play(1, guidArrival, at(3))
	r.plex.mark(1, guidAnnihilation, at(1))
	r.plex.play(friend, guidArrival, at(3))
	putDoc(t, r.ext, commonv1.MediaKindMovie, "u-arrival", extended.Similar{Title: "Annihilation", Year: 2018, TmdbID: 300668})

	byAccount := r.once(t)
	mine := byAccount[owner]
	require.Len(t, mine.Recent, 2, "Arrival played, Annihilation marked as watched")
	assert.Equal(t, "Annihilation", mine.Recent[0].Title, "most recent first")
	assert.Empty(t, mine.Candidates, "what the owner marked as watched is never recommended to them")
	assert.Equal(t, []string{"Annihilation"}, candidates(byAccount[friend].Candidates), "the owner's mark is the owner's alone")
}

func TestWhatWasOnlyStartedOrRatedOrWatchedLongAgoIsNoSource(t *testing.T) {
	r := newPassRig(t)
	p := r.plex
	p.play(1, guidArrival, at(400))
	p.rate(1, guidAnnihilation, "movie", 9, at(1))
	p.set(friend, guidArrival, "movie", func(s *settingOf) {
		s.ViewOffset, s.Duration, s.LastViewedAt = 60_000, 6_000_000, at(1).Unix()
	})
	putDoc(t, r.ext, commonv1.MediaKindMovie, "u-arrival", extended.Similar{Title: "Interstellar", Year: 2014, TmdbID: 157336})
	putDoc(t, r.ext, commonv1.MediaKindMovie, "u-annihilation", extended.Similar{Title: "Ex Machina", Year: 2015, TmdbID: 264660})

	byAccount := r.once(t)
	mine := byAccount[owner]
	assert.Equal(t, owner, mine.Account, "written, so a stale history does not outlive what they watch")
	assert.Empty(t, mine.Recent, "a play past the lookback, and a rating with no play")
	assert.Empty(t, mine.Candidates)
	assert.Empty(t, byAccount[friend].Recent, "a film stopped a minute in")
}

func TestAPersonWithNothingInTheLibraryHasAnEmptyHistory(t *testing.T) {
	r := newPassRig(t)
	r.plex.play(1, "plex://movie/zzz9", at(3))
	h := r.once(t)[owner]
	assert.Equal(t, owner, h.Account)
	assert.Empty(t, h.Recent)
	assert.Empty(t, h.Candidates)
}
