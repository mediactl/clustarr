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

// Package agent is the trailers domain of cmd/agent (ADR-0023): the one
// process that fetches a Movie's or Series' own trailer. It runs in the
// native image and is off unless the installer turns it on.
//
// Plex's metadata service has no trailer for about a third of a library
// (talos, 2026-11-17: 203 of 1,273 movies, 390 of 541 shows), while TMDB
// and TheTVDB name one for most -- by its page on YouTube, which Plex
// cannot play. The manager hands the domain one look at a time (Looker):
// for an item Plex has no trailer for it asks the metadata gateway which
// videos are named, fetches the pick (pkg/ytfetch, ADR-0026), joins its picture and
// sound (engine.MuxPair), all in process, places the MP4 under the item's
// root folder at .clustarr/trailers/, and records it in the
// clustarr-trailers bucket. The
// ui's Plex provider answers that file as the item's trailer
// (ui/plex/extras.go), and PMS plays it as a local part.
//
// The domain writes no Kubernetes object and reads none (ADR-0028, the
// data service design §7.2): the remediation loop's trailers stage decides
// which item is owed a look and publishes a task carrying what the look
// reads of it; the domain is that consumer's handler, and its record is
// its answer. It is one replica: its handler is the bucket's only writer.
package agent

// The role below is no longer read through: the domain reads its tasks. It
// stays until the installers render an identity with no role (each
// identity has a generated one today, test/guards'
// TestEachServiceAccountHoldsExactlyItsOwnRole), which is the step that
// removes it.
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=movies;series;rootfolders,verbs=get;list;watch
