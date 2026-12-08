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
)

// LeaderGauge is an EveryReplica runnable that reports this replica's
// leadership through set: 0 at start, 1 once elected closes (the manager's
// clustarr_manager_leader). A replica that loses the lease exits, so the
// gauge never goes back to 0 in one process.
func LeaderGauge(elected <-chan struct{}, set func(float64)) EveryReplica {
	return func(ctx context.Context) error {
		set(0)
		select {
		case <-ctx.Done():
			return nil
		case <-elected:
			set(1)
		}
		<-ctx.Done()
		return nil
	}
}
