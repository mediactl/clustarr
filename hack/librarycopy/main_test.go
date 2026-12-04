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

package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/mediactl/clustarr/pkg/library"
)

func TestKindsDefaultToTheFiveAndATypoIsAnError(t *testing.T) {
	all, err := library.Embedded()
	require.NoError(t, err)

	got, err := parseKinds("Movie,Series,Artist,Author,Comic", all)
	require.NoError(t, err)
	var names []string
	for _, s := range got {
		names = append(names, s.GVK.Kind)
	}
	require.ElementsMatch(t, declaredKinds, names)

	one, err := parseKinds(" movie ", all)
	require.NoError(t, err)
	require.Len(t, one, 1)

	for _, bad := range []string{"Moive", "Movie,Nope", ""} {
		_, err := parseKinds(bad, all)
		require.Errorf(t, err, "%q must not copy nothing", bad)
	}
}

func TestTheCopyRefusesWhileTheManagersLeaseIsHeld(t *testing.T) {
	now := time.Now()
	lease := func(holder string, renewed time.Time, seconds int32) *coordinationv1.Lease {
		l := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: "manager.clustarr.io", Namespace: "clustarr-system"}}
		l.Spec.LeaseDurationSeconds = &seconds
		rt := metav1.NewMicroTime(renewed)
		l.Spec.RenewTime = &rt
		if holder != "" {
			l.Spec.HolderIdentity = &holder
		}
		return l
	}
	for _, tc := range []struct {
		name  string
		lease *coordinationv1.Lease
		held  bool
	}{
		{"no lease at all", nil, false},
		{"held and renewed a second ago", lease("clustarr-manager-0_x", now.Add(-time.Second), 15), true},
		{"lapsed: renewed a minute ago", lease("clustarr-manager-0_x", now.Add(-time.Minute), 15), false},
		{"released: no holder", lease("", now, 15), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kc := fake.NewClientset()
			if tc.lease != nil {
				_, err := kc.CoordinationV1().Leases("clustarr-system").Create(t.Context(), tc.lease, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			_, held, err := managerRunning(t.Context(), kc, "clustarr-system", "manager.clustarr.io", now)
			require.NoError(t, err)
			require.Equal(t, tc.held, held)
		})
	}
}

// TestWhichRunsMustFindTheLeaseLapsed: the reparent that writes and the
// marker deletion are held to the manager's lease as the copy is; a dry run
// of either only reads.
func TestWhichRunsMustFindTheLeaseLapsed(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		dryRun, reparent, write, forget bool
		want                            bool
	}{
		{"real copy", false, false, false, false, true},
		{"copy dry run", true, false, false, false, false},
		{"reparent dry run", false, true, false, false, false},
		{"reparent write", false, true, true, false, true},
		{"forget copy", false, false, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, writesRows(tc.dryRun, tc.reparent, tc.write, tc.forget))
		})
	}
}
