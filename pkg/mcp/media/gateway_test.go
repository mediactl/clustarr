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

package media_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// gatewayBus answers the metadata gateway's three RPCs the way the gateway
// does: its documents are the real metadata types, marshalled.
type gatewayBus struct {
	subjects []string
	busy     error
	failWith string
}

func (g *gatewayBus) Request(_ context.Context, subject string, in, out any) error {
	g.subjects = append(g.subjects, subject)
	if g.busy != nil {
		return g.busy
	}
	req := in.(schema.MetadataRequest)
	resp := out.(*schema.MetadataResponse)
	if g.failWith != "" {
		resp.Error = g.failWith
		return nil
	}
	switch subject {
	case events.RPCMetadataResolve:
		if req.IDs[metadata.KeyTMDB] == "404" {
			resp.IDs = map[string]string{}
			return nil
		}
		resp.IDs = map[string]string{metadata.KeyTVDB: "81189"}
	case events.RPCMetadataLookup:
		var doc any
		if req.Kind == commonv1.MediaKindSeries {
			doc = metadata.Series{
				IDs: metadata.ExternalIDs{metadata.KeyTVDB: req.IDs[metadata.KeyTVDB], metadata.KeyIMDb: "tt0903747"}, Title: "Breaking Bad", Year: 2008,
				Genres: []string{"Drama"}, Status: "ended", Overview: "A teacher turns to crime.",
				Similar: []metadata.SimilarRef{{Title: "Better Call Saul", Year: 2015, IDs: metadata.ExternalIDs{metadata.KeyTMDB: "60059"}}},
			}
		} else {
			doc = metadata.Movie{
				IDs: metadata.ExternalIDs{metadata.KeyTMDB: req.IDs[metadata.KeyTMDB], metadata.KeyIMDb: "tt0113277"}, Title: "Heat", Year: 1995,
				Genres: []string{"Crime"}, Runtime: 170, Certification: "R", Overview: "Thieves and a cop.",
				Collection: &metadata.Collection{Title: "Heat Collection"},
				Ratings:    metadata.Ratings{metadata.RatingSourceTMDB: {ValueCentis: 797, Votes: 7000}},
				People: []metadata.Person{
					{Name: "Michael Mann", Kind: metadata.PersonDirector}, {Name: "Al Pacino", Kind: metadata.PersonCast},
				},
				Similar: []metadata.SimilarRef{
					{Title: "Collateral", Year: 2004, IDs: metadata.ExternalIDs{metadata.KeyTMDB: "1538"}},
					{Title: "No id", Year: 2000},
				},
			}
		}
		b, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		resp.Result = b
	case events.RPCMetadataSearch:
		for _, h := range []metadata.SearchHit{
			{IDs: metadata.ExternalIDs{metadata.KeyTMDB: "949"}, Title: "Heat", Year: 1995},
			{IDs: metadata.ExternalIDs{metadata.KeyTVDB: "1"}, Title: "A hit with no TMDB id"},
		} {
			b, _ := json.Marshal(h)
			resp.Results = append(resp.Results, b)
		}
	}
	return nil
}

func TestBusGatewayReadsTheMoviesDocumentIntoACatalogTitle(t *testing.T) {
	bus := &gatewayBus{}
	clock := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	g := &media.BusGateway{Bus: bus, Clock: func() time.Time { return clock }}

	title, err := g.Title(t.Context(), recommend.KindMovie, 949)
	require.NoError(t, err)
	assert.Equal(t, "m949", title.ID)
	assert.Equal(t, "Heat", title.Title)
	assert.Equal(t, []string{"Michael Mann"}, title.Directors)
	assert.Equal(t, []string{"Al Pacino"}, title.Cast)
	assert.Equal(t, "Heat Collection", title.Franchise)
	assert.InDelta(t, 7.97, title.Rating, 0.001)
	assert.Equal(t, "Thieves and a cop.", title.Summary)
	assert.False(t, title.OnServer, "the provider's document says nothing of the server")
	assert.Equal(t, []string{"m1538"}, title.Similar)

	sim, err := g.Similar(t.Context(), recommend.KindMovie, 949)
	require.NoError(t, err)
	require.Len(t, sim, 1, "a similar title with no TMDB id is left out")
	assert.Equal(t, "Collateral", sim[0].Title)

	assert.Equal(t, []string{events.RPCMetadataLookup}, bus.subjects, "the second read is the cache's")
	clock = clock.Add(media.GatewayTTL + time.Minute)
	_, err = g.Title(t.Context(), recommend.KindMovie, 949)
	require.NoError(t, err)
	assert.Len(t, bus.subjects, 2, "a day later it asks again")
}

func TestBusGatewayResolvesASeriesThroughItsTVDBId(t *testing.T) {
	bus := &gatewayBus{}
	g := &media.BusGateway{Bus: bus}
	title, err := g.Title(t.Context(), recommend.KindSeries, 1396)
	require.NoError(t, err)
	assert.Equal(t, "s1396", title.ID)
	assert.EqualValues(t, 81189, title.TvdbID)
	assert.Equal(t, "ended", title.Status)
	assert.Equal(t, []string{events.RPCMetadataResolve, events.RPCMetadataLookup}, bus.subjects)

	_, err = g.Title(t.Context(), recommend.KindSeries, 404)
	assert.ErrorContains(t, err, "TheTVDB id")
}

func TestBusGatewaySearchDropsHitsWithNoTMDBId(t *testing.T) {
	g := &media.BusGateway{Bus: &gatewayBus{}}
	hits, err := g.Search(t.Context(), recommend.KindMovie, "heat", 1995)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, "m949", hits[0].ID)
}

func TestBusGatewayFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		bus  *gatewayBus
		busy bool
	}{
		{"responder busy", &gatewayBus{busy: fmt.Errorf("x: %w", events.ErrResponderBusy)}, true},
		{"provider error", &gatewayBus{failWith: "tmdb said no"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &media.BusGateway{Bus: tc.bus}
			_, err := g.Title(t.Context(), recommend.KindMovie, 949)
			require.Error(t, err)
			assert.Equal(t, tc.busy, errorsIsBusy(err))
			_, err = g.Search(t.Context(), recommend.KindMovie, "x", 0)
			require.Error(t, err)
		})
	}
	_, err := (&media.BusGateway{Bus: busyFlag{}}).Title(t.Context(), recommend.KindMovie, 1)
	assert.True(t, errorsIsBusy(err), "a response that says busy is ErrBusy")
}

type busyFlag struct{}

func (busyFlag) Request(_ context.Context, _ string, _, out any) error {
	out.(*schema.MetadataResponse).Busy = true
	return nil
}

func errorsIsBusy(err error) bool { return errors.Is(err, media.ErrBusy) }
