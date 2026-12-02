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

package metrics

// Plex item push telemetry (ADR-0027), manager only.
var (
	// PlexItemPushesTotal counts the pushes of item documents to Plex's
	// items route, by scope (item: one changed or deleted item; full: every
	// item with a replace, at a start and when the receiver's store was
	// found changed) and outcome (ok, error, unauthorized, rejected). A
	// full push that keeps failing is the receiver down or the token
	// wrong; item pushes far above the items that changed mean a document
	// that is not stable.
	PlexItemPushesTotal = newCounterVec("clustarr_plex_item_pushes_total",
		"Pushes of item documents to Plex's items route, by scope and outcome.", "scope", "outcome")
)
