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

package v1alpha1

import commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"

// These accessors read the scalar fields that are pointers only so a Go
// client can send an explicit zero, with each field's +kubebuilder:default
// applied. An object built in Go and never round-tripped through the
// apiserver holds nil, which must still read as the default. Every consumer
// reads these fields through here, so the default is restated once, next to
// the marker it mirrors (api/subtitle/v1alpha1/defaults.go is the same
// convention). They are plain Go methods and generate nothing.

// DefaultMinimumSeeders mirrors IndexerSpec.minimumSeeders'
// +kubebuilder:default.
const DefaultMinimumSeeders int32 = 1

// MinimumSeedersOrDefault is spec.minimumSeeders; unset means
// DefaultMinimumSeeders, and an explicit 0 admits seederless releases.
func (s IndexerSpec) MinimumSeedersOrDefault() int32 {
	if s.MinimumSeeders == nil {
		return DefaultMinimumSeeders
	}
	return *s.MinimumSeeders
}

// PollsFeed reports whether the indexer is polled for new releases: enabled,
// spec.enableRss not false, and a source that has a feed to poll. Library
// Genesis (spec.libgen) has none: it lists nothing but what a search asks
// for.
func (s IndexerSpec) PollsFeed() bool {
	if s.Enabled != nil && !*s.Enabled {
		return false
	}
	if s.EnableRss != nil && !*s.EnableRss {
		return false
	}
	return s.Libgen == nil
}

// DeclaredProtocol is the transfer protocol the spec itself states: a
// generic upstream's spec.generic.protocol, and direct for spec.libgen,
// whose releases are all files fetched over HTTP. "" for a definition-backed
// indexer, whose protocol is its definition's and reaches status.protocol
// with the first reconcile.
func (s IndexerSpec) DeclaredProtocol() commonv1alpha1.Protocol {
	switch {
	case s.Generic != nil:
		return s.Generic.Protocol
	case s.Libgen != nil:
		return commonv1alpha1.ProtocolDirect
	}
	return ""
}
