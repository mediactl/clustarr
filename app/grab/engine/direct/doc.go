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

// Package direct is grab's direct engine (ADR-0031): the engine.Transfers
// over its embedded client (pkg/download/direct), which the shared command
// handler (app/grab/engine) drives with the manager's seq-fenced
// desired-state commands, as it drives the torrent and usenet engines.
//
// A direct transfer is one file fetched over HTTP(S). Its payload is a
// manifest (pkg/download/direct/manifest) the index agent answers
// rpc.index.download with: the file's name, size and checksum and the
// sources that serve it, in order. The engine knows no site; an indexer
// whose releases are direct builds the manifest from what it knows.
//
// It holds each transfer's journal beside the client's own state, reads no
// catalog object and writes no Kubernetes object.
//
// # RBAC
//
// The engine reads its DownloadClient by name at start; it writes nothing.
//
// +kubebuilder:rbac:groups=download.clustarr.io,resources=downloadclients,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
package direct
