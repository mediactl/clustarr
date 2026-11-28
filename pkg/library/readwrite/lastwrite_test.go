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

package readwrite_test

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// A writer's last write waits for LastWrite: what it is told while the
// loop's last passes end is in that write. And a writer whose LastWrite
// says the write is no longer this process's to make writes nothing more.
func TestTheLastWriteWaitsForWhatTellsTheWriter(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	stored := func(name string) bool {
		var n int
		require.NoError(t, st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM library.progress WHERE name = $1`, name).Scan(&n))
		return n == 1
	}
	applied := func(uid string) bool {
		var n int
		require.NoError(t, st.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM library.applied WHERE uid = $1 AND manager = 'catalog'`, uid).Scan(&n))
		return n == 1
	}
	d := sha256.Sum256([]byte("one"))
	for _, tc := range []struct {
		name  string
		leads bool
	}{{"a manager asked to stop", true}, {"a manager that lost its lease", false}} {
		t.Run(tc.name, func(t *testing.T) {
			asked, passesEnded := make(chan struct{}, 2), make(chan struct{})
			last := func() bool {
				asked <- struct{}{}
				<-passesEnded
				return tc.leads
			}
			// A long FlushEvery: nothing but the last write can have
			// written what is told after the first flush.
			p := &readwrite.Progress{DB: st.DB(), FlushEvery: time.Hour, LastWrite: last}
			a := &readwrite.Applied{DB: st.DB(), Manager: "catalog", Schemas: "s1", FlushEvery: time.Hour, LastWrite: last}
			require.NoError(t, a.Open(t.Context()))
			ctx, stop := context.WithCancel(t.Context())
			pDone, aDone := make(chan error, 1), make(chan error, 1)
			go func() { pDone <- p.Run(ctx) }()
			go func() { aDone <- a.Run(ctx) }()
			stop()
			for range 2 {
				select {
				case <-asked:
				case <-time.After(5 * time.Second):
					t.Fatal("a stopping writer never asked whether its last write is to be made")
				}
			}
			// The loop's last pass ends after the writers' context has.
			late := "late-" + t.Name()
			p.Passed(key("MediaFile", late), 0, readwrite.PassRecord{})
			a.Applied(types.UID(late), "1", d)
			select {
			case <-pDone:
				t.Fatal("the progress writer made its last write before the passes had ended")
			case <-aDone:
				t.Fatal("the apply memory made its last write before the passes had ended")
			case <-time.After(100 * time.Millisecond):
			}
			assert.False(t, stored(late))
			assert.False(t, applied(late))
			close(passesEnded)
			require.NoError(t, <-pDone)
			require.NoError(t, <-aDone)
			assert.Equal(t, tc.leads, stored(late), "the last pass's progress: written by a manager that leads, and by no other")
			assert.Equal(t, tc.leads, applied(late), "the last pass's apply: written by a manager that leads, and by no other")
		})
	}
}
