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

package k8s

import (
	"context"
	"os"
	"strings"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// leaseReadWithin bounds the one read HoldsLease makes.
const leaseReadWithin = 5 * time.Second

// LeaseNamespace is the namespace of the manager's leader-election lease.
func (o Options) LeaseNamespace() string { return o.leaderElectionNamespace() }

// HoldsLease returns a check that this process holds the leader-election
// lease name in namespace, and will for another `within` unless it gives
// the lease up: the lease names this host as its holder and does not run
// out before then. It reads the Lease from the apiserver (r is the
// manager's API reader, never its cache); a read that fails answers false.
//
// It is for a write that must not be made by a process another may have
// replaced: the manager's last write of what the loop recorded. A manager
// stopping learns that it lost the lease from controller-runtime ending
// its runnables, which is what a clean stop looks like too, so the check
// asks the lease itself.
//
// controller-runtime names a holder "<hostname>_<uuid>" and keeps the uuid
// to itself. The hostname is the pod's name, which no other pod has, and a
// process restarted in the same pod is not this one still asking.
func HoldsLease(r client.Reader, namespace, name string, within time.Duration) func(context.Context) bool {
	return func(ctx context.Context) bool {
		host, err := os.Hostname()
		if err != nil {
			return false
		}
		ctx, cancel := context.WithTimeout(ctx, leaseReadWithin)
		defer cancel()
		lease := &coordinationv1.Lease{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, lease); err != nil {
			return false
		}
		return leaseHeldBy(lease, host, time.Now().Add(within))
	}
}

// leaseHeldBy reports that lease names host's process as its holder and
// does not run out before until.
func leaseHeldBy(lease *coordinationv1.Lease, host string, until time.Time) bool {
	spec := lease.Spec
	if spec.HolderIdentity == nil || !strings.HasPrefix(*spec.HolderIdentity, host+"_") {
		return false
	}
	if spec.RenewTime == nil || spec.LeaseDurationSeconds == nil {
		return false
	}
	ends := spec.RenewTime.Add(time.Duration(*spec.LeaseDurationSeconds) * time.Second)
	return ends.After(until)
}
