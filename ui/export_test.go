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

package ui

import "time"

// SetSSEKeepaliveForTest shortens the idle interval of the event streams and
// returns what restores it.
func SetSSEKeepaliveForTest(d time.Duration) func() {
	old := sseKeepaliveEvery
	sseKeepaliveEvery = d
	return func() { sseKeepaliveEvery = old }
}

// SetNowForTest sets the clock the Live TV pages read.
func SetNowForTest(s *Server, now func() time.Time) { s.now = now }

// SetAddSearchTimeoutForTest shortens Add New's search deadline so a test
// of the "not responding" answer does not wait the real 10 s.
func SetAddSearchTimeoutForTest(s *Server, d time.Duration) { s.addSearchTimeout = d }

// SetArtReadTimeoutForTest shortens /art's whole-object read deadline for
// the test's lifetime, so the overwritten-mid-read case (research E14)
// stalls for seconds rather than the real ten.
func SetArtReadTimeoutForTest(t interface{ Cleanup(func()) }, d time.Duration) {
	prev := artReadTimeout
	artReadTimeout = d
	t.Cleanup(func() { artReadTimeout = prev })
}

// SetAvatarWaitForTest shortens how long a profile image's upload waits
// for the manager to have read the image's new address.
func SetAvatarWaitForTest(s *Server, d time.Duration) { s.avatarWait = d }
