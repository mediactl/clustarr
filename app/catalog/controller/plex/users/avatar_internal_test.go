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

package users

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// The Users page draws the owner's row from the PlexSharing's status: the
// name the account shows and its image, as plex.tv has them. A pass in
// which plex.tv does not say who the owner is keeps what the last one
// read, as it keeps the owner's id: an apply is the whole status, and a
// field left out would be released.
func TestSharingCarriesTheOwnersNameAndImage(t *testing.T) {
	g := newRig(t)
	g.f.OwnerTitle, g.f.OwnerThumb = "The Owner", "https://plex.tv/users/abc/avatar?c=7"
	ps := &catalogv1alpha1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Name: "plex", Namespace: "ns", Generation: 1}}

	w := mustLoad(t, g)
	st, v := g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, nil), adoption{})
	require.Equal(t, catalogv1alpha1.PlexUserReasonSynced, v.Reason, v.Message)
	assert.Equal(t, "owner", st.Owner)
	assert.Equal(t, "The Owner", st.OwnerTitle)
	assert.Equal(t, "https://plex.tv/users/abc/avatar?c=7", st.OwnerThumb)

	ps.Status = st
	g.f.Lock()
	g.f.Fail["GET /api/v2/user"] = 500
	g.f.Unlock()
	st, v = g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, nil), adoption{})
	require.Equal(t, catalogv1alpha1.PlexUserReasonSynced, v.Reason, v.Message)
	assert.Equal(t, "The Owner", st.OwnerTitle)
	assert.Equal(t, "https://plex.tv/users/abc/avatar?c=7", st.OwnerThumb)
	assert.EqualValues(t, 1, st.OwnerID)
}

// A pass asked for out of turn never holds its asker: a reconciler no
// manager set up has nowhere to ask, and where nothing reads the asks (a
// replica without the lease) they fill and the rest are dropped. One that
// is read names the namespace's pass.
func TestAgainNeverWaits(t *testing.T) {
	(&Reconciler{}).Again("ns")

	r := &Reconciler{again: make(chan event.GenericEvent, againBuffer)}
	for range againBuffer + 5 {
		r.Again("ns")
	}
	require.Len(t, r.again, againBuffer)
	got := <-r.again
	assert.Equal(t, "ns", got.Object.GetNamespace())
	assert.Equal(t, passName, got.Object.GetName())
}
