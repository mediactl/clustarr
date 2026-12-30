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

// Plex users, shares and invites
// (docs/superpowers/specs/2026-12-02-plex-users-design.md, as amended
// 2026-12-03 and 2026-12-08): a PlexUser is one person's share of the Plex
// server, a PlexInvite a link that makes PlexUsers, a PlexSharing the
// server's library catalog. The manager reconciles PlexUser and PlexSharing
// into plex.tv (app/catalog/controller/plex/users), calling plex.tv with the
// plex-token Secret's account token, and is
// the only writer of their status and of PlexUser's finalizer; their spec
// is the UI's, kubectl's or Terraform's.

const (
	// PlexUserConditionSynced is True once plex.tv holds the share the
	// spec states, or holds none for an expired user.
	PlexUserConditionSynced = "Synced"

	// PlexUserFinalizer is the manager's: it removes the share, or cancels
	// the pending invite, before the resource goes (k8s.FinalizerName of
	// the kind).
	PlexUserFinalizer = "catalog.clustarr.io/plexuser"
)

// PlexUserState is where a PlexUser's share stands on plex.tv.
// +kubebuilder:validation:Enum=Invited;Active;Expired;Declined;Removed;Failed;Unshared
type PlexUserState string

const (
	// PlexUserInvited: the invite is sent and not yet accepted.
	PlexUserInvited PlexUserState = "Invited"
	// PlexUserActive: the share is accepted and holds the spec.
	PlexUserActive PlexUserState = "Active"
	// PlexUserExpired: spec.expires passed and the share is removed.
	PlexUserExpired PlexUserState = "Expired"
	// PlexUserDeclined: an invite this generation sent is gone without a
	// share; none is sent again until the spec changes.
	PlexUserDeclined PlexUserState = "Declined"
	// PlexUserRemoved: an accepted share is gone (the user left, or it was
	// removed in Plex Web); none is sent again until the spec changes.
	PlexUserRemoved PlexUserState = "Removed"
	// PlexUserFailed: plex.tv refused; the Synced condition says why.
	PlexUserFailed PlexUserState = "Failed"
	// PlexUserUnshared: a member of the owner's Plex Home that holds no
	// share of the server, so the Plex apps show it no library. It is a
	// PlexSharing's word for a member no PlexUser declares (status.unmanaged);
	// a PlexUser with spec.home that names one is given a share.
	PlexUserUnshared PlexUserState = "Unshared"
)

// The Synced condition's reasons. Synced, Invited and Expired read True;
// the rest False.
const (
	PlexUserReasonSynced          = "Synced"
	PlexUserReasonInvited         = "Invited"
	PlexUserReasonExpired         = "Expired"
	PlexUserReasonDeclined        = "Declined"
	PlexUserReasonRemoved         = "Removed"
	PlexUserReasonLibraryNotFound = "LibraryNotFound"
	PlexUserReasonRefused         = "Refused"
	PlexUserReasonPlexUnavailable = "PlexUnavailable"
	// PlexUserReasonNotKept: plex.tv took the update of an accepted share
	// and kept something other than the spec states (Live TV for a friend
	// outside the owner's Plex Home stays off). The update is not sent
	// again until the spec, or the share, changes.
	PlexUserReasonNotKept = "NotKept"
)

// PlexContentFilter is Plex's filter of one library type for a share:
// items shown only with one of the allowed values, items hidden with one
// of the excluded. A value holds no comma, bar or equals sign, which are
// Plex's separators.
type PlexContentFilter struct {
	// AllowRatings shows only the items with one of these content
	// ratings ("G", "PG-13", "TV-14"): Plex's contentRating.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=64
	// +kubebuilder:validation:items:Pattern=`^[^,|=]+$`
	AllowRatings []string `json:"allowRatings,omitempty"`

	// ExcludeRatings hides the items with one of these content ratings:
	// Plex's contentRating!.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=64
	// +kubebuilder:validation:items:Pattern=`^[^,|=]+$`
	ExcludeRatings []string `json:"excludeRatings,omitempty"`

	// AllowLabels shows only the items with one of these labels: Plex's
	// label.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=128
	// +kubebuilder:validation:items:Pattern=`^[^,|=]+$`
	AllowLabels []string `json:"allowLabels,omitempty"`

	// ExcludeLabels hides the items with one of these labels: Plex's
	// label!.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=128
	// +kubebuilder:validation:items:Pattern=`^[^,|=]+$`
	ExcludeLabels []string `json:"excludeLabels,omitempty"`
}

// PlexRestrictions are a share's filters by library type. Plex filters a
// type, not a library: the movies filter applies to every movie library
// shared.
// +kubebuilder:validation:XValidation:rule="!has(self.music) || (!has(self.music.allowRatings) && !has(self.music.excludeRatings))",message="Plex filters music by labels only"
type PlexRestrictions struct {
	// Movies is Plex's filterMovies.
	// +optional
	Movies *PlexContentFilter `json:"movies,omitempty"`
	// Television is Plex's filterTelevision.
	// +optional
	Television *PlexContentFilter `json:"television,omitempty"`
	// Music is Plex's filterMusic: labels only.
	// +optional
	Music *PlexContentFilter `json:"music,omitempty"`
}

// PlexShare is what a person sees of the server: its libraries, three
// features and the content restrictions.
type PlexShare struct {
	// Libraries are the Plex library sections shared, by title. Empty
	// shares every library.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=253
	Libraries []string `json:"libraries,omitempty"`

	// AllowDownloads lets the user download items to their devices:
	// Plex's allowSync.
	// +optional
	AllowDownloads bool `json:"allowDownloads,omitempty"`

	// AllowLiveTV lets the user watch Live TV and the DVR: plex.tv's
	// allowTuners. plex.tv gives it to members of the owner's Plex Home
	// alone: a friend's stays off, and the Synced condition says so.
	// +optional
	AllowLiveTV bool `json:"allowLiveTV,omitempty"`

	// AllowCameraUpload lets the user upload photos from a phone: Plex's
	// allowCameraUpload.
	// +optional
	AllowCameraUpload bool `json:"allowCameraUpload,omitempty"`

	// Restrictions filter what the user sees in each library type.
	// +optional
	Restrictions *PlexRestrictions `json:"restrictions,omitempty"`
}

// PlexUserSpec is one person's share of the Plex server.
type PlexUserSpec struct {
	// Account is the plex.tv account: its username or email, or, with
	// Home, the name the owner's Plex Home gives the member.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=254
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="account is immutable"
	Account string `json:"account"`

	// Home says the account is a member of the owner's Plex Home, which
	// Account names as the Home does: a managed member has no username and
	// no email. The member's share of the server is brought to Share like
	// anyone's, and a member that holds none is given one, once a
	// generation: a share that is later taken away in Plex Web is not made
	// again until the spec changes. That is all: a Home member is never
	// invited, so with no member of that name nothing is sent to plex.tv;
	// its share is never removed, by Expires or by deleting the PlexUser;
	// and whether it is in the Home is Plex's. Without Home an account that
	// is a member of the Home is refused and nothing about it is changed.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="home is immutable"
	Home bool `json:"home,omitempty"`

	// Share is what the user sees of the server.
	// +optional
	Share PlexShare `json:"share,omitempty"`

	// Expires ends the share: past it the manager removes it and the user
	// reads Expired. Absent: no end.
	// +optional
	Expires *metav1.Time `json:"expires,omitempty"`

	// Invite is the PlexInvite the user joined by, if any: an invite's uses
	// are the PlexUsers that name it here.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="invite is immutable"
	Invite string `json:"invite,omitempty"`

	// Admin lets the user sign in to clustarr with the owner's rights while
	// the share is Active (2026-12-15 Plex sign-in design §2.2). Without it
	// a user whose share allows downloads may read books and comics over
	// OPDS, and nothing else.
	// +optional
	Admin bool `json:"admin,omitempty"`

	// OPDSGeneration is the generation of the user's OPDS app password:
	// raising it revokes every password issued before (design §2.4).
	// +optional
	// +kubebuilder:validation:Minimum=0
	OPDSGeneration int64 `json:"opdsGeneration,omitempty"`

	// Profile is what the person declares about themselves for the
	// recommender.
	// +optional
	Profile *PlexPersonProfile `json:"profile,omitempty"`
}

// PlexPersonProfile is what a person declares about themselves for the
// recommender (the personal collections design, 2026-12-30, §4.3). It is
// never logged, never a metric label, and leaves the cluster nowhere.
type PlexPersonProfile struct {
	// BirthYear lifts titles of their younger years a little.
	// +optional
	// +kubebuilder:validation:Minimum=1900
	// +kubebuilder:validation:Maximum=2100
	BirthYear int32 `json:"birthYear,omitempty"`
	// Sex, Region and Politics are context the model reads. They rule
	// nothing out and hide nothing.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	Sex string `json:"sex,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxLength=128
	Region string `json:"region,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxLength=128
	Politics string `json:"politics,omitempty"`
	// Likes are topics they are for: a lift in the score, evidence for a
	// library whose titles match, and what the model reads.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=64
	// +kubebuilder:validation:items:Pattern=`^[^,|=]*[\p{L}\p{N}][^,|=]*$`
	Likes []string `json:"likes,omitempty"`
	// Avoids are topics never recommended to them; a collection of a topic
	// they avoid is hidden from them (not from the owner, nor from a member
	// under a Plex restriction profile).
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=64
	// +kubebuilder:validation:items:Pattern=`^[^,|=]*[\p{L}\p{N}][^,|=]*$`
	Avoids []string `json:"avoids,omitempty"`
	// Notes are free text the model reads.
	// +optional
	// +kubebuilder:validation:MaxLength=1000
	Notes string `json:"notes,omitempty"`
}

// PlexUserLibrary is a library a share holds, with the content ratings the
// user can see in it: the library's own that pass the user's filter for
// its type.
type PlexUserLibrary struct {
	Title string `json:"title"`
	// Type is Plex's: movie, show, artist or photo.
	// +optional
	Type string `json:"type,omitempty"`
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=64
	Ratings []string `json:"ratings,omitempty"`
}

// PlexUserStatus is the manager's, alone.
type PlexUserStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// State is where the share stands on plex.tv.
	// +optional
	State PlexUserState `json:"state,omitempty"`

	// ID is the account's plex.tv user id.
	// +optional
	ID int64 `json:"id,omitempty"`
	// +optional
	Username string `json:"username,omitempty"`
	// Title is the account's display name.
	// +optional
	Title string `json:"title,omitempty"`
	// +optional
	Email string `json:"email,omitempty"`
	// Thumb is the account's avatar URL on plex.tv.
	// +optional
	Thumb string `json:"thumb,omitempty"`
	// Home is true for a member of the owner's Plex Home.
	// +optional
	Home bool `json:"home,omitempty"`

	// InvitedAt and InvitedGeneration are when, and for which generation,
	// the manager last sent an invite, or made the share of a member of
	// the owner's Plex Home that held none: at most one per generation.
	// +optional
	InvitedAt *metav1.Time `json:"invitedAt,omitempty"`
	// +optional
	InvitedGeneration int64 `json:"invitedGeneration,omitempty"`

	// LastSeenAt is when the user last used the server, as plex.tv says.
	// +optional
	LastSeenAt *metav1.Time `json:"lastSeenAt,omitempty"`

	// Libraries are what the share holds on Plex, each with the content
	// ratings the user can see in it.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=64
	Libraries []PlexUserLibrary `json:"libraries,omitempty"`

	// ExcludedLabels are the labels the controller added to the share's
	// label! beyond its spec: the row labels of the other people who have
	// recommended collections (the recommender design, 2026-12-16, §5.10).
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=128
	ExcludedLabels []string `json:"excludedLabels,omitempty"`

	// ShareHash is the digest of what an invite, or a Home member's share,
	// is sent for (account, home, share, expires, invite) at the last
	// sync: a new generation with the same digest (a profile, admin or
	// OPDS edit) sends nothing again.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	ShareHash string `json:"shareHash,omitempty"`

	// Observed is the share as Plex holds it after the last sync.
	// +optional
	Observed *PlexShare `json:"observed,omitempty"`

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
// +kubebuilder:resource:scope=Namespaced,shortName=puser,categories=clustarr;catalog
// +kubebuilder:printcolumn:name="Account",type=string,JSONPath=`.spec.account`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`
// +kubebuilder:printcolumn:name="Expires",type=date,JSONPath=`.spec.expires`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// PlexUser is one person's share of the Plex server -- its libraries,
// features and content restrictions -- declared as a resource;
// the manager reconciles it into plex.tv.
type PlexUser struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   PlexUserSpec   `json:"spec,omitempty"`
	Status PlexUserStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true

// PlexUserList contains a list of PlexUser.
type PlexUserList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PlexUser `json:"items"`
}

func init() {
	SchemeBuilder.Register(&PlexUser{}, &PlexUserList{})
}
