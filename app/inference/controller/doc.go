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

// Package controller is the manager's model controller (ADR-0035; design
// docs/superpowers/specs/2026-12-30-model-host-design.md): a Model is kept
// as a StatefulSet of one engine pod or none and, for an hf:// source, a
// volume claim for its weights, both applied whole under k8s.ManagerModel
// and owned by the Model. It is the sole writer of Model.status and of the
// model's state in events.BucketModels. BuildStatefulSet, BuildClaim and
// Args are its pure half.
//
// Phase 1 of the design: spec.mode is Awake or Asleep. Holds, and the Auto
// mode that follows them, are phase 2.
//
// The StatefulSet and claim verbs are the ones the DownloadClient
// controller already holds; pods are read, never written, and only by name
// through the uncached reader, for why a model's pod is not ready and the
// node it is on.
//
// +kubebuilder:rbac:groups=clustarr.io,resources=models,verbs=get;list;watch
// +kubebuilder:rbac:groups=clustarr.io,resources=models/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list
package controller
