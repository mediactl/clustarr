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

package dataserver_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

func whyServer(t *testing.T, more ...client.Object) pb.RecommendServiceClient {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	buckets, objs := datatest.RecommendedWorld(t, time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC))
	objs = append(objs, more...)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	return datatest.Serve(t, c, datatest.Options{Namespace: datatest.WorldNamespace, Recommend: buckets}).Recommend
}

// Why reads what the recommender's own producers wrote: the rows in Plex's
// order, each pick's basis made readable (a title with what she did with it,
// a pool by its name or its heaviest titles, a note by its text), where a
// pick came from, the notes, the journal and the wants.
func TestWhyExplainsARecommendedCollectionFromTheRecommendersRecords(t *testing.T) {
	why := whyServer(t)
	ans, err := why.Why(t.Context(), &pb.WhyRequest{Id: datatest.WorldTop})
	require.NoError(t, err)
	assert.Equal(t, datatest.WorldTop, ans.GetCollection())
	assert.True(t, ans.GetRecommended())
	require.Len(t, ans.GetPeople(), 1)
	p := ans.GetPeople()[0]
	assert.Equal(t, "alice", p.GetName())
	assert.True(t, p.GetHasRecord())

	require.Len(t, p.GetRows(), 3)
	assert.Equal(t, []string{"top", "next", "far"}, []string{p.Rows[0].GetKey(), p.Rows[1].GetKey(), p.Rows[2].GetKey()}, "Plex's order")
	assert.Equal(t, "Up next", p.Rows[1].GetTitle())
	assert.Equal(t, datatest.WorldNext, p.Rows[1].GetCollection())

	top := p.Rows[0].GetPicks()
	require.Len(t, top, 1)
	assert.Equal(t, "Collateral", top[0].GetTitle())
	assert.EqualValues(t, 2004, top[0].GetYear())
	assert.Equal(t, "A night-time Los Angeles thriller in Heat's mould.", top[0].GetReason())
	require.Len(t, top[0].GetBasis(), 3)
	assert.Equal(t, &pb.WhyBasis{Kind: "title", Text: "Heat", Detail: "rated 9"}, wire(top[0].Basis[0]))
	assert.Equal(t, &pb.WhyBasis{Kind: "pool", Text: "neo-noir"}, wire(top[0].Basis[1]))
	assert.Equal(t, &pb.WhyBasis{Kind: "note", Text: "prefers slow burns"}, wire(top[0].Basis[2]))
	assert.Equal(t, "chosen from the titles laid out for the model", top[0].GetSource(), "where the journal says the model first saw it")
	require.Len(t, p.Rows[1].GetPicks(), 1)
	assert.Equal(t, "chosen from the row's candidates", p.Rows[1].Picks[0].GetSource(), "a row's line names the row before the source")
	assert.Equal(t, "2026-12-17", top[0].GetAddedAt().AsTime().Format("2006-01-02"))

	next := p.Rows[1].GetPicks()
	require.Len(t, next, 1)
	require.Len(t, next[0].GetBasis(), 1)
	assert.Equal(t, "pool", next[0].Basis[0].GetKind())
	assert.Equal(t, "Heat, Alien", next[0].Basis[0].GetText(), "a pool with no name: its two heaviest titles (the rated one, then the twice played)")

	far := p.Rows[2].GetPicks()
	require.Len(t, far, 1)
	assert.Equal(t, "the slow build of dread", far[0].GetShares())
	assert.Equal(t, "a woman at its centre, and a desert", far[0].GetDiffers())

	require.Len(t, p.GetNotes(), 1)
	assert.Equal(t, "prefers slow burns", p.Notes[0].GetText())
	assert.True(t, p.Notes[0].GetFirm())
	assert.EqualValues(t, 3, p.Notes[0].GetHits())
	assert.Equal(t, "neo-noir", p.Notes[0].GetPool())

	require.Len(t, p.GetTurns(), 1)
	assert.Equal(t, "+2 -1", p.Turns[0].GetOutcome())
	assert.Equal(t, datatest.WorldTop, p.Turns[0].GetCollection())
	assert.EqualValues(t, 3400, p.Turns[0].GetTokens())

	assert.EqualValues(t, 12, p.GetWantsTotal(), "the 7.5 is under the bar")
	require.Len(t, p.GetWants(), 10, "the first ten")
	assert.Equal(t, "Wanted 00", p.Wants[0].GetTitle())
	assert.Equal(t, []string{"Heat", "Alien"}, p.Wants[0].GetNearest())

	assert.NotContains(t, protojson.Format(ans), strconv.FormatInt(datatest.WorldAccount, 10), "an account id is never in an answer")
}

// A row's collection answers for the Top picks it belongs to; a collection
// nobody recommends answers empty; one that is not there is not found.
func TestWhyResolvesARowToItsTopPicksAndAnswersEmptyForTheRest(t *testing.T) {
	why := whyServer(t)
	row, err := why.Why(t.Context(), &pb.WhyRequest{Id: datatest.WorldNext})
	require.NoError(t, err)
	assert.Equal(t, datatest.WorldTop, row.GetCollection())
	require.Len(t, row.GetPeople(), 1)
	assert.Len(t, row.People[0].GetRows(), 3)

	plain, err := why.Why(t.Context(), &pb.WhyRequest{Id: datatest.WorldPlain})
	require.NoError(t, err)
	assert.False(t, plain.GetRecommended())
	assert.Empty(t, plain.GetPeople())

	_, err = why.Why(t.Context(), &pb.WhyRequest{Id: "nope"})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// A declaration that says everyone is explained by the collection made for
// each person; one whose person has no record yet is a section with one line
// to say so, not an error.
func TestWhyOfAnEveryoneDeclarationGivesEachPersonASection(t *testing.T) {
	meta := func(name, uid string, labels map[string]string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: datatest.WorldNamespace, Name: name, UID: types.UID(uid), Labels: labels}
	}
	spec := func(r catalogv1.PlexRecommended) catalogv1.PlexCollectionSpec {
		return catalogv1.PlexCollectionSpec{Library: "Movies", Title: "Top picks", ItemType: catalogv1.PlexItemMovie, Recommended: &r}
	}
	why := whyServer(t,
		&catalogv1.PlexCollection{ObjectMeta: meta("everyone", "uid-every", nil), Spec: spec(catalogv1.PlexRecommended{Everyone: true})},
		&catalogv1.PlexCollection{ObjectMeta: meta("everyone-777", "uid-777", map[string]string{
			"clustarr.io/recommend-everyone": "uid-every", "clustarr.io/recommend-person": "777",
		}), Spec: spec(catalogv1.PlexRecommended{Users: []string{"bob"}})},
	)
	ans, err := why.Why(t.Context(), &pb.WhyRequest{Id: "everyone"})
	require.NoError(t, err)
	require.Len(t, ans.GetPeople(), 1)
	p := ans.GetPeople()[0]
	assert.False(t, p.GetHasRecord())
	assert.Empty(t, p.GetRows())
	assert.NotContains(t, protojson.Format(ans), "777")
}

// Without the recommender's buckets the service says so; it does not answer
// empty as if it knew.
func TestWhyIsUnavailableWithoutTheRecommendersBuckets(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	dc := datatest.Serve(t, fake.NewClientBuilder().WithScheme(scheme).Build(), datatest.Options{Namespace: ns})
	_, err := dc.Recommend.Why(t.Context(), &pb.WhyRequest{Id: "x"})
	assert.Equal(t, codes.Unavailable, status.Code(err))
}

// wire is a basis without its message state, comparable with assert.Equal.
func wire(b *pb.WhyBasis) *pb.WhyBasis {
	return &pb.WhyBasis{Kind: b.GetKind(), Text: b.GetText(), Detail: b.GetDetail()}
}
