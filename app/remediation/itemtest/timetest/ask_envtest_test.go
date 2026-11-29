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

package timetest_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/app/remediation"
	metadatastage "github.com/mediactl/clustarr/app/remediation/metadata"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/metadata"
)

// TestTheAskForADocumentIsOnRecordUntilItLands: an item awaiting its
// document asks once and records it (status.metadataDispatch); the next
// pass publishes nothing and writes nothing; once the document has landed
// the block goes, on a pass that returns early as on one that does not.
// Kept by an early return, a block outlived its document.
func TestTheAskForADocumentIsOnRecordUntilItLands(t *testing.T) {
	const ns = "ask-on-record"
	l := start(t, ns)
	asked := func(t *testing.T, m *catalogv1alpha1.Movie) *catalogv1alpha1.MetadataDispatch {
		t.Helper()
		var got catalogv1alpha1.Movie
		require.NoError(t, l.API.Get(l.Ctx, client.ObjectKeyFromObject(m), &got))
		return got.Status.MetadataDispatch
	}
	for _, tc := range []struct{ name, rootFolder string }{
		{"a pass that runs through", "movies"},
		{"a pass that returns early: its root folder is missing", "gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &catalogv1alpha1.Movie{
				ObjectMeta: metav1.ObjectMeta{Name: "ask-" + tc.rootFolder, Namespace: ns},
				Spec:       catalogv1alpha1.MovieSpec{TmdbID: 949, QualityProfileRef: profile, RootFolderRef: tc.rootFolder},
			}
			require.NoError(t, l.API.Create(l.Ctx, m))
			l.Synced(t, m)

			_, first := l.PassReported(t, remediation.KindMovie, ns, m.Name)
			require.True(t, first.Wrote, "the first pass of an item with no document asked nothing")
			l.Synced(t, m)
			d := asked(t, m)
			require.NotNil(t, d, "the ask is not on record")
			assert.NotEmpty(t, d.Inputs)

			// A new leader's ledger holds the ask, rebuilt from status.
			next := dispatch.New(dispatch.Options{Topology: events.Default(), Reader: l.C, Now: l.Clock.Now})
			next.Register(metadatastage.LedgerSource{})
			runCtx, stop := context.WithCancel(l.Ctx)
			done := make(chan error, 1)
			go func() { done <- next.Start(runCtx) }()
			require.Eventually(t, next.Rebuilt, 10*time.Second, 10*time.Millisecond, "the new leader's ledger never rebuilt")
			assert.True(t, next.Holds(metadatainputs.Durable, remediation.ItemLedgerKey(remediation.Key{Kind: remediation.KindMovie, Namespace: ns, Name: m.Name}), d.Seq),
				"a new leader's ledger does not hold the ask on record")
			stop()
			require.NoError(t, <-done)

			l.Clock.Advance(time.Minute)
			res, again := l.PassReported(t, remediation.KindMovie, ns, m.Name)
			assert.False(t, again.Wrote, "a pass inside the ask's retry wrote (%s)", again.By)
			assert.WithinDuration(t, d.DispatchedAt.Add(metadata.RefreshRetry), l.Clock.Now().Add(res.RequeueAfter), time.Second,
				"the pass is not owed again at the ask's retry")

			seed(t, l, m, k8s.ManagerCatalogMetadata, map[string]any{"metadata": map[string]any{
				"title": "Heat", "year": 1995, "status": "released", "refreshedAt": stamp(l.Clock.Now()),
				"schemaVersion": metadata.SchemaVersion(commonv1.MediaKindMovie),
			}})
			l.PassReported(t, remediation.KindMovie, ns, m.Name)
			l.Synced(t, m)
			assert.Nil(t, asked(t, m), "the ask outlived the document that answered it")
		})
	}
}
