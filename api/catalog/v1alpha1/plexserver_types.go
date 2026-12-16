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

// PlexServerName is the one PlexServer's name: a cluster-plex deployment
// is one Plex server, and its declaration is one document (ADR-0032).
const PlexServerName = "plex"

// The PlexServer's and PlexLibrary's conditions.
const (
	// PlexConditionApplied is True once cluster-plex applied the
	// declaration that holds the object's generation.
	PlexConditionApplied = "Applied"
	// PlexConditionPlanned is the PlexServer's while paused: True once
	// cluster-plex answered the plan of the declaration (status.plan).
	PlexConditionPlanned = "Planned"
	// PlexConditionDrifted is a PlexLibrary's: True when Plex's section is
	// on another agent and spec.switchAgent is off, so it is reported and
	// not moved.
	PlexConditionDrifted = "Drifted"
)

// PlexDeclarationSource is what cluster-plex applies: a declaration from
// clustarr, or its chart's values (ADR-0032 decision 5).
// +kubebuilder:validation:Enum=Declared;Values
type PlexDeclarationSource string

const (
	PlexSourceDeclared PlexDeclarationSource = "Declared"
	PlexSourceValues   PlexDeclarationSource = "Values"
)

// HourWindow is a window of the day in the server's time zone, from
// StartHour to EndHour, which may wrap past midnight.
// +kubebuilder:validation:XValidation:rule="self.startHour != self.endHour",message="a window starts and ends at different hours"
type HourWindow struct {
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=23
	StartHour int32 `json:"startHour"`
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=23
	EndHour int32 `json:"endHour"`
}

// PlexServerSpec is the Plex server's settings, each a field (ADR-0032:
// no name/value list). A field left unset is not declared, and Plex keeps
// its own default for it. The settings cluster-plex must own -- the
// Butler tasks, remote access, the transcoder's directory, the analysis
// behaviours -- are not fields: it writes them on every start.
type PlexServerSpec struct {
	// Paused sends the declaration as a dry run: cluster-plex answers what
	// it would change (status.plan) and changes nothing.
	// +optional
	Paused bool `json:"paused,omitempty"`

	// FriendlyName is the server's name in every Plex app
	// (FriendlyName).
	// +optional
	// +kubebuilder:validation:MaxLength=64
	FriendlyName string `json:"friendlyName,omitempty"`

	// DebugLogging writes Plex's debug lines (logDebug).
	// +optional
	DebugLogging *bool `json:"debugLogging,omitempty"`

	// MaintenanceWindow is when Plex runs its scheduled tasks
	// (ButlerStartHour, ButlerEndHour).
	// +optional
	MaintenanceWindow *HourWindow `json:"maintenanceWindow,omitempty"`

	// LANNetworks are the networks Plex treats as local, each a CIDR
	// (LanNetworksBandwidth).
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=43
	// +kubebuilder:validation:XValidation:rule="self.all(n, isCIDR(n))",message="each network is a CIDR"
	LANNetworks []string `json:"lanNetworks,omitempty"`
}

// PlexProviderState is whether Plex took a metadata provider.
// +kubebuilder:validation:Enum=Registered;Refused
type PlexProviderState string

const (
	PlexProviderRegistered PlexProviderState = "Registered"
	PlexProviderRefused    PlexProviderState = "Refused"
)

// PlexProviderStatus is one metadata provider the declaration names.
type PlexProviderStatus struct {
	URI string `json:"uri"`
	// +optional
	Identifier string            `json:"identifier,omitempty"`
	State      PlexProviderState `json:"state"`
	// Message is Plex's reason for a refusal.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	Message string `json:"message,omitempty"`
}

// PlexServerStatus is the manager's, written from cluster-plex's answer.
type PlexServerStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Source is what cluster-plex applies.
	// +optional
	Source PlexDeclarationSource `json:"source,omitempty"`

	// DeclarationHash is the hash of the declaration last sent.
	// +optional
	DeclarationHash string `json:"declarationHash,omitempty"`

	// Leader is the cluster-plex pod that applied it.
	// +optional
	Leader string `json:"leader,omitempty"`

	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=16
	Providers []PlexProviderStatus `json:"providers,omitempty"`

	// Plan is what cluster-plex would change, while paused.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=64
	Plan []string `json:"plan,omitempty"`

	// Undeclared are Plex's sections no PlexLibrary declares: kept, never
	// deleted (ADR-0032 decision 6).
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=64
	Undeclared []string `json:"undeclared,omitempty"`

	// +optional
	LastAppliedAt *metav1.Time `json:"lastAppliedAt,omitempty"`

	// +optional
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,shortName=pserver,categories=clustarr;catalog
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'plex'",message="there is one PlexServer, named plex"
// +kubebuilder:printcolumn:name="Name",type=string,JSONPath=`.spec.friendlyName`
// +kubebuilder:printcolumn:name="Paused",type=boolean,JSONPath=`.spec.paused`
// +kubebuilder:printcolumn:name="Source",type=string,JSONPath=`.status.source`
// +kubebuilder:printcolumn:name="Applied",type=string,JSONPath=`.status.conditions[?(@.type=="Applied")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// PlexServer is the Plex server's settings, declared in clustarr and
// applied by cluster-plex (ADR-0032). The manager writes its status.
type PlexServer struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   PlexServerSpec   `json:"spec,omitempty"`
	Status PlexServerStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true

// PlexServerList contains a list of PlexServer.
type PlexServerList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PlexServer `json:"items"`
}

func init() {
	SchemeBuilder.Register(&PlexServer{}, &PlexServerList{})
}
