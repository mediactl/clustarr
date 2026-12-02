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

package admission

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestAdmissionHasNoTimedResync (the ADR-0025 batch, E5; the architect, on
// C7): the admission pass's due names only its backstop (the pass's own
// RequeueAfter), the task sweep, the throttle and the live video count's
// recheck -- no timed re-read of the files. Once the library is queried, a
// resync would be a timed whole-kind read of the store; the pacer's audit
// lane passes every file once an audit period, and each pass hands the
// ledger its view. The ledger has no Resync to call.
func TestAdmissionHasNoTimedResync(t *testing.T) {
	var dues []string
	rt := reflect.TypeFor[Reconciler]()
	for i := range rt.NumField() {
		if f := rt.Field(i); f.Type == reflect.TypeFor[time.Time]() {
			dues = append(dues, f.Name)
		}
	}
	assert.ElementsMatch(t, []string{"videoRecheck", "nextPassAt", "nextSweep"}, dues,
		"a due time on the pass beside the sweep, the throttle and the video recheck")
	_, resync := reflect.TypeFor[*Ledger]().MethodByName("Resync")
	assert.False(t, resync, "the ledger re-reads the files on a timer")
}
