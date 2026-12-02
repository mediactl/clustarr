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

// The trailer tasks (ADR-0028, the data service design §7.2): the
// remediation loop's trailers stage decides which Movie or Series is owed
// a look at its trailer and hands the trailers agent one task for it,
// carrying exactly what the look reads of the item. The agent reads no
// custom resource: it looks, answers in the clustarr-trailers record
// (pkg/trailers), and acks.

// TrailerLookTask is one item's look.
type TrailerLookTask struct {
	// Item is the Movie or Series, UID included: its kind and uid are its
	// record's key and its trailer file's name, and the record the agent
	// answers with names it, so the manager is woken by the answer.
	Item ItemRef `json:"item"`
	// IDs are the ids the item is known by (tmdb, tvdb, imdb, ...): what
	// the trailer providers are asked by.
	IDs map[string]string `json:"ids,omitempty"`
	// PlexIDs are the Plex ids whose own extras are asked for first: the
	// item's, then a Series' seasons' in their order.
	PlexIDs []string `json:"plexIDs,omitempty"`
	// Root is the path of the item's root folder on the media volume: a
	// trailer is placed under it.
	Root string `json:"root"`
}

// Schema implements Payload.
func (TrailerLookTask) Schema() string { return "catalog.TrailerLookTask.v1" }

// TrailerForgetTask is the removal of a gone item's trailer.
type TrailerForgetTask struct {
	// Key is the record's key in clustarr-trailers.
	Key string `json:"key"`
	// Roots are the paths of every root folder: a record's file is removed
	// only when it lies in one of their trailers directories.
	Roots []string `json:"roots"`
}

// Schema implements Payload.
func (TrailerForgetTask) Schema() string { return "catalog.TrailerForgetTask.v1" }
