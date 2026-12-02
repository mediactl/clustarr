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

// Package iptvprovider reconciles IPTVProvider (Live TV spec 2026-10-07
// §6, amended by 2026-10-20-iptv-xtream-ranges-design.md): it packs each
// provider's active channels into blocks (spec §3.1), gives each block a
// device ID, a port (§5.0) and its device's endpoint, enforces the rules
// across providers (unique device IDs, disjoint number spans), reads each
// block's owner from its Lease, reads the provider's server and credentials
// Secret and hands the tuner a resolved configuration; and writes the
// provider's status, the sole writer under k8s.ManagerLiveTV, from the
// tuner's snapshot. It does no fetching: that is the tuner's. It creates no
// Service: the one livetv Service is the installers'.
//
// +kubebuilder:rbac:groups=clustarr.io,resources=iptvproviders,verbs=get;list;watch
// +kubebuilder:rbac:groups=clustarr.io,resources=iptvproviders/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=clustarr.io,resources=iptvchannels,verbs=get;list;watch
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
package iptvprovider
