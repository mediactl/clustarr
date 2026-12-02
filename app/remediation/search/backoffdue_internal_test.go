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

package search

import (
	"context"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/seriessearch"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// TestAWantedItemIsSearchedAgainAtItsBackoffDue (the ADR-0025 batch, C6;
// the architect): with the twelve-hourly sweep gone, what searches a wanted
// item again is its own pass's due. An issue whose search found nothing
// (still wanted, one attempt an hour ago) plans no search and answers the
// backoff's end as the pass's Due -- the instant the loop records as the
// key's next due and the due loader releases with the trigger due -- the
// same instant at every pass before it; a pass at that instant searches it,
// against the release index. (The loop's halves: TestEveryReturnPathRecords
// ItsDue records a stage's Due, TestTheLoaderQueuesOnlyTheNextTwoMinutes and
// TestOverdueKeysAreReleasedAtTheDueRate release it with TriggerDue.)
func TestAWantedItemIsSearchedAgainAtItsBackoffDue(t *testing.T) {
	searched := time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	last := metav1.NewTime(searched)
	out := metav1.NewTime(searched.Add(-90 * 24 * time.Hour))
	co := &catalogv1alpha1.Comic{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "saga", UID: "uid-saga", CreationTimestamp: metav1.NewTime(searched.Add(-30 * 24 * time.Hour))},
		Spec: catalogv1alpha1.ComicSpec{
			Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-1", RootFolderRef: "comics", QualityProfileRef: "comic",
		},
	}
	co.Status.MissingChildCount = 1
	attempts := commonv1.Attempts{Count: 1, Initial: &last, Latest: &last}
	iss := &catalogv1alpha1.Issue{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "saga-001", UID: types.UID("uid-saga-001")},
		Spec:       catalogv1alpha1.IssueSpec{ComicRef: "saga", Number: "001", Monitored: ptr.To(true)},
		Status: catalogv1alpha1.IssueStatus{
			Phase: catalogv1alpha1.IssuePhaseWanted, Date: &out,
			LastSearchedAt: &last, SearchAttempts: attempts,
		},
	}
	r := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
		WithIndex(&catalogv1alpha1.Issue{}, comic.IssueByComicRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Issue).Spec.ComicRef}
		}).
		WithIndex(&catalogv1alpha1.Search{}, seriessearch.IndexSearchesBySeries, func(o client.Object) []string {
			if s := o.(*catalogv1alpha1.Search); s.Spec.PlannedBySeries() && s.Spec.MediaRef.Name != "" {
				return []string{s.Spec.MediaRef.Name}
			}
			return nil
		}).
		WithObjects(comicProfile(t), co, iss).Build()
	bus := membus.New(clockwork.NewFakeClockAt(searched))
	require.NoError(t, bus.Ensure(context.Background(), events.Default()))
	t.Cleanup(func() { _ = bus.Close() })
	st := New(Options{Reader: r, Bus: bus})
	plan := func(at time.Time) remediation.ItemResult {
		t.Helper()
		res, err := st.Plan(t.Context(), &remediation.Env{Reader: r, Bus: bus},
			&remediation.ItemView{Key: remediation.Key{Kind: remediation.KindIssue, Namespace: "media", Name: "saga-001"}, Item: iss, Now: metav1.NewTime(at)})
		require.NoError(t, err)
		return res
	}

	due := wantedcron.DueAt(attempts, string(iss.UID))
	require.True(t, due.After(searched.Add(wantedcron.MinimumGap-time.Second)), "setup: the backoff's end is at least the minimum gap on")
	for _, at := range []time.Duration{time.Hour, 3 * time.Hour, due.Sub(searched) - time.Second} {
		res := plan(searched.Add(at))
		task, _ := searchPublished(t, res)
		require.Nil(t, task, "a pass %s after the empty search searches nothing", at)
		require.Equal(t, due, res.Due, "a pass %s after it names the backoff's end as its due", at)
	}
	task, _ := searchPublished(t, plan(due))
	require.NotNil(t, task, "the pass at the due searches it again, with no sweep")
	require.True(t, task.IndexOnly, "an item searched before asks the release index")
}
