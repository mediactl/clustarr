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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// PlexSharingConditionSynced is True once a pass read the server's
// catalog and users.
const PlexSharingConditionSynced = "Synced"

// PlexSharingSpec is the sharing defaults.
type PlexSharingSpec struct {
	// Defaults are what a new user or invite starts with in the UI.
	// +optional
	Defaults PlexShare `json:"defaults,omitempty"`

	// Adopt has every accepted share of the server that no PlexUser
	// declares given one: a PlexUser stating the share as plex.tv holds
	// it -- its libraries, none named for a share of every library; its
	// features; the content ratings and labels it is held to -- and home
	// for a member of the owner's Plex Home. Nothing about the share
	// changes by that; it is then kept as any PlexUser's is, which is what
	// hides other people's recommended rows from it and gives the person
	// rows of their own. A pending invite is not adopted, nor a share
	// whose filters the spec cannot state whole (the status says which).
	// +optional
	Adopt bool `json:"adopt,omitempty"`

	// ShareHome has every member of the owner's Plex Home that holds no
	// share of the server, and that no PlexUser declares, given one: a
	// PlexUser with home that names the member and shares Defaults, whose
	// share is then made as any such PlexUser's is, once. A member whose
	// share is taken away in Plex Web afterwards keeps its PlexUser, which
	// reads Removed, and is given none again; deleting that PlexUser has
	// the member declared, and so shared with, again. A member whose name
	// in the Home is not its alone is left, and the status says so.
	// Without it such a member is only listed (status.unmanaged, state
	// Unshared).
	// +optional
	ShareHome bool `json:"shareHome,omitempty"`

	// OwnerProfile is the server owner's profile, as a PlexUser's
	// spec.profile.
	// +optional
	OwnerProfile *PlexPersonProfile `json:"ownerProfile,omitempty"`

	// OPDSGeneration is the generation of the server owner's OPDS app
	// password: raising it revokes every password issued before
	// (2026-12-15 Plex sign-in design §2.4).
	// +optional
	// +kubebuilder:validation:Minimum=0
	OPDSGeneration int64 `json:"opdsGeneration,omitempty"`
}

// PlexServerIdentity is the Plex server shared.
type PlexServerIdentity struct {
	// +optional
	Name string `json:"name,omitempty"`
	// +optional
	MachineIdentifier string `json:"machineIdentifier,omitempty"`
}

// PlexSharedLibrary is one of the server's library sections, with the content
// ratings and labels its items carry.
type PlexSharedLibrary struct {
	// Key is the section's key on the server.
	Key string `json:"key"`
	// ID is the section's id on plex.tv, which a share names.
	// +optional
	ID    int64  `json:"id,omitempty"`
	Title string `json:"title"`
	// Type is Plex's: movie, show, artist or photo.
	Type string `json:"type"`
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=64
	Ratings []string `json:"ratings,omitempty"`
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=128
	Labels []string `json:"labels,omitempty"`
}

// PlexUnmanagedUser is a share or pending invite of the server that no
// PlexUser declares, or a member of the owner's Plex Home that holds no
// share of it and that no PlexUser declares either.
type PlexUnmanagedUser struct {
	// +optional
	ID int64 `json:"id,omitempty"`
	// +optional
	Username string `json:"username,omitempty"`
	// +optional
	Title string `json:"title,omitempty"`
	// +optional
	Email string `json:"email,omitempty"`
	// +optional
	Thumb string `json:"thumb,omitempty"`
	// +optional
	Home bool `json:"home,omitempty"`
	// State is Invited or Active, or Unshared for a Home member with no
	// share of the server.
	State PlexUserState `json:"state"`
	// Share is the share Plex holds for the user; empty when Unshared.
	// +optional
	Share PlexShare `json:"share,omitempty"`
}

// PlexSharingStatus is the manager's, alone.
type PlexSharingStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +optional
	Server *PlexServerIdentity `json:"server,omitempty"`

	// Owner is the plex.tv account that owns the server, by username.
	// +optional
	Owner string `json:"owner,omitempty"`

	// OwnerID is the plex.tv account id of the server's owner: who signs
	// in to clustarr as its admin (2026-12-15 Plex sign-in design §2.2).
	// +optional
	OwnerID int64 `json:"ownerID,omitempty"`

	// OwnerTitle is the name the owner's account shows on plex.tv, and
	// OwnerThumb its profile image's address there.
	// +optional
	OwnerTitle string `json:"ownerTitle,omitempty"`
	// +optional
	OwnerThumb string `json:"ownerThumb,omitempty"`

	// Libraries are the server's library sections.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=64
	Libraries []PlexSharedLibrary `json:"libraries,omitempty"`

	// Unmanaged are the server's shares and pending invites no PlexUser
	// declares, and the members of the owner's Plex Home that hold no
	// share of it (state Unshared) and are declared by none.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=200
	Unmanaged []PlexUnmanagedUser `json:"unmanaged,omitempty"`

	// +optional
	LastSyncedAt *metav1.Time `json:"lastSyncedAt,omitempty"`

	// +optional
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,shortName=pshare,categories=clustarr;catalog
// +kubebuilder:printcolumn:name="Server",type=string,JSONPath=`.status.server.name`
// +kubebuilder:printcolumn:name="Synced",type=string,JSONPath=`.status.conditions[?(@.type=="Synced")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// PlexSharing is the server's side of sharing: the defaults a new share
// starts with, and in status the library catalog -- each library with the
// content ratings in it -- and the Plex users no PlexUser declares.
// The manager writes its status.
type PlexSharing struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   PlexSharingSpec   `json:"spec,omitempty"`
	Status PlexSharingStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true

// PlexSharingList contains a list of PlexSharing.
type PlexSharingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PlexSharing `json:"items"`
}

func init() {
	SchemeBuilder.Register(&PlexSharing{}, &PlexSharingList{})
}
