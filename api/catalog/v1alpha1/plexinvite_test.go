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

package v1alpha1

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestPlexInviteState(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	past, future := &metav1.Time{Time: now.Add(-time.Hour)}, &metav1.Time{Time: now.Add(time.Hour)}
	for name, tc := range map[string]struct {
		spec PlexInviteSpec
		uses int
		want PlexInviteState
	}{
		"open":                     {PlexInviteSpec{}, 50, PlexInviteActive},
		"uses left":                {PlexInviteSpec{MaxUses: 2}, 1, PlexInviteActive},
		"used up":                  {PlexInviteSpec{MaxUses: 2}, 2, PlexInviteUsedUp},
		"not yet expired":          {PlexInviteSpec{Expires: future}, 0, PlexInviteActive},
		"expired":                  {PlexInviteSpec{Expires: past}, 0, PlexInviteExpired},
		"expired outranks used up": {PlexInviteSpec{Expires: past, MaxUses: 1}, 1, PlexInviteExpired},
		"expires at the instant":   {PlexInviteSpec{Expires: &metav1.Time{Time: now}}, 0, PlexInviteExpired},
	} {
		assert.Equal(t, tc.want, tc.spec.State(now, tc.uses), name)
	}
}
