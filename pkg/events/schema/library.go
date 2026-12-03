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

package schema

// What a LibraryChange says happened.
const (
	// LibraryAdded is an object created, and changed by nothing since, as
	// far as the relayed window reached.
	LibraryAdded = "added"
	// LibraryModified is an object changed.
	LibraryModified = "modified"
	// LibraryDeleted is an object gone; Version is the delete's.
	LibraryDeleted = "deleted"
	// LibraryRelist says the relay lost changes of its kind: its feed was
	// trimmed past its position (the manager away longer than the feed's
	// retention). Every change up to Version may be missing from the
	// stream: a consumer lists the kind and follows on from there.
	LibraryRelist = "relist"
)

// LibraryChange is one library object's change, relayed by the manager's
// leader from the library store's feed to events.StreamLibrary on
// events.LibrarySubject(Kind) (the data service design's §5, phase 5). It
// is a signal: what changed and to what version, never the object; a
// consumer reads the object through the data service or the store. The
// feed answers at most one change per object per window it reads, the
// object's latest, so an object written twice in quick succession may be
// signalled once, at its later version.
type LibraryChange struct {
	// Kind is the library kind (MediaFile, Episode, Album, Book,
	// Audiobook, Issue).
	Kind string `json:"kind"`
	// Ref is the object; empty on a relist.
	Ref Ref `json:"ref,omitzero"`
	// Version is the kind's feed sequence at the change: the object's
	// resourceVersion after it, a delete's own sequence, or a relist's
	// head.
	Version int64 `json:"version"`
	// Op is LibraryAdded, LibraryModified, LibraryDeleted or LibraryRelist.
	Op string `json:"op"`
}

// Schema returns the Clustarr-Schema header value.
func (LibraryChange) Schema() string { return "library.Change.v1" }
