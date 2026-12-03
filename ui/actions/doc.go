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

// Package actions is the only package under ui/ that asks for a write, and
// it asks every one of the manager's data service (ADR-0028): the ui holds
// no client of the cluster or of the database, and its role grants no write
// verb (config/rbac/ui_role.yaml).
//
// Each action is one call of a typed service the data service serves --
// a search, a rescan or a manual assignment, an item's add, edit, monitored
// switch, artwork and image set, its download intents, a season's search,
// the Settings page's kinds (config.go: their messages, checked before the
// Secrets a form fills are written, and the Secrets themselves), the Plex
// collections and hubs, Live TV's channels -- through [ask], under a span
// named for the action. A refusal is the service's code as one of the
// sentinels a handler maps to its answer ([ErrInvalid], [ErrNotFound],
// [ErrConflict], [ErrForbidden], [ErrNoWriter]).
//
// What the manager makes for the ui it labels [LabelOrigin]=[OriginUI], so
// `kubectl get searches,libraryscans -l clustarr.io/origin=ui` separates
// user-requested work from the controllers'; and a Secret not so labelled
// is one the ui will not write into ([ErrSecretNotFromUI]).
//
// ui/guard_test.go's TestUINeverWrites bans a client's Create, Patch,
// Delete, Update, Apply and every status write everywhere under ui/, this
// package included; test/guards/ui_rbac_test.go holds the ui's role to
// reads.
package actions
