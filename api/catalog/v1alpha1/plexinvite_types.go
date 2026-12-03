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

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// PlexInviteState is an invite's state: its spec read against its uses
// and the clock. Nothing stores it; PlexInvite has no status.
type PlexInviteState string

const (
	PlexInviteActive  PlexInviteState = "Active"
	PlexInviteExpired PlexInviteState = "Expired"
	PlexInviteUsedUp  PlexInviteState = "UsedUp"
)

// PlexInviteSpec is an invitation link: whoever opens /join/<code> and
// names a Plex account gets a PlexUser with the share.
type PlexInviteSpec struct {
	// Code is the last part of the link.
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9]{8,64}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="code is immutable"
	Code string `json:"code"`

	// Share is what a person who joins gets.
	// +optional
	Share PlexShare `json:"share,omitempty"`

	// Expires closes the link. Absent: never.
	// +optional
	Expires *metav1.Time `json:"expires,omitempty"`

	// MaxUses is how many people may join by the link; 0 or absent is
	// unlimited.
	// +optional
	// +kubebuilder:validation:Minimum=0
	MaxUses int32 `json:"maxUses,omitempty"`

	// AccessDuration is how long each joined user's share lasts: their
	// PlexUser's spec.expires is the join time plus this. Absent: no end.
	// +optional
	AccessDuration *metav1.Duration `json:"accessDuration,omitempty"`
}

// State is the invite's state at now with uses people joined by it.
func (s PlexInviteSpec) State(now time.Time, uses int) PlexInviteState {
	switch {
	case s.Expires != nil && !now.Before(s.Expires.Time):
		return PlexInviteExpired
	case s.MaxUses > 0 && uses >= int(s.MaxUses):
		return PlexInviteUsedUp
	}
	return PlexInviteActive
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,shortName=pinv,categories=clustarr;catalog
// +kubebuilder:printcolumn:name="Code",type=string,JSONPath=`.spec.code`
// +kubebuilder:printcolumn:name="Max uses",type=integer,JSONPath=`.spec.maxUses`
// +kubebuilder:printcolumn:name="Expires",type=date,JSONPath=`.spec.expires`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// PlexInvite is an invitation link to the Plex server. It has no status
// and no controller: its uses are the PlexUsers that name it
// (PlexUserSpec.Invite).
type PlexInvite struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec PlexInviteSpec `json:"spec,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true

// PlexInviteList contains a list of PlexInvite.
type PlexInviteList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PlexInvite `json:"items"`
}

func init() {
	SchemeBuilder.Register(&PlexInvite{}, &PlexInviteList{})
}
