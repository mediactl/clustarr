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

package rename

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
)

// TestAWaitingRenameIsWokenWhenItsTargetFrees (the ADR-0025 batch, D9):
// a rename a collision holds waits on the path in its way; the file holding
// that path, when it moves or goes, wakes it (Vacated) -- woken, not timed
// -- and its collision is tried again at that wake, not after the interval.
// A dry run only looks; a file that stops waiting is no longer woken.
func TestAWaitingRenameIsWokenWhenItsTargetFrees(t *testing.T) {
	a := New(Options{})
	waiter := &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "waiter", UID: "u-waiter"},
		Spec:       catalogv1alpha1.MediaFileSpec{Path: "/data/tv/Show/Season 01/old.mkv"},
	}
	how := renameAs{}
	a.remember(waiter, how, time.Now())
	a.waitFor(waiter, "/data/tv/Show/Season 01/Show - S01E01.mkv")
	_, refused := a.refusedBefore(waiter, how)
	assert.True(t, refused, "setup: the collision holds it")

	key := remediation.Key{Kind: remediation.KindMediaFile, Namespace: "media", Name: "waiter"}
	assert.Equal(t, []remediation.Key{key}, a.Vacated("/data/tv/Show/Season 01/Show - S01E01.mkv", true), "a dry run sees it")
	assert.Empty(t, a.Vacated("/data/tv/Show/Season 01/other.mkv", false), "another path frees nothing")
	assert.Equal(t, []remediation.Key{key}, a.Vacated("/data/tv/Show/Season 01/./Show - S01E01.mkv", false), "the holder left: it is woken")
	_, refused = a.refusedBefore(waiter, how)
	assert.False(t, refused, "and tried again at once")
	assert.Empty(t, a.Vacated("/data/tv/Show/Season 01/Show - S01E01.mkv", false), "once")

	a.remember(waiter, how, time.Now())
	a.waitFor(waiter, "/data/tv/Show/Season 01/Show - S01E01.mkv")
	a.forget(waiter)
	assert.Empty(t, a.Vacated("/data/tv/Show/Season 01/Show - S01E01.mkv", false), "a file that stopped waiting is not woken")
}
