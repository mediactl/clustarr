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

// Plex library post telemetry (ADR-0027), manager only.
var (
	// PlexLibraryPostsTotal counts the posts to Plex's library routes, by
	// scope (file, delete, item, sync) and outcome: ok; rejected (a
	// document the receiver will never apply as it is, most often a file no
	// library of Plex's covers); notTaken (the receiver takes no pushed
	// library as configured, or refused a sync as removing too much);
	// unauthorized; error (the receiver did not answer). Posts far above
	// the files and items that changed mean a document that is not stable.
	PlexLibraryPostsTotal = newCounterVec("clustarr_plex_library_posts_total",
		"Posts to Plex's library routes, by scope and outcome.", "scope", "outcome")

	// PlexLibraryQueueDepth is the refs waiting for the Plex poster's worker
	// (it replaces workqueue_depth{controller="plexlibrary"}: the poster's
	// queue is unnamed so client-go keeps no per-ref timing maps).
	PlexLibraryQueueDepth = newGaugeVec("clustarr_plex_library_queue_depth",
		"Refs waiting for the Plex poster.")
)
