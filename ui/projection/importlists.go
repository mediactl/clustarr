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

package projection

import (
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/mirror"
)

// ImportListEntry is one row on the Import Lists page (amendment §A3.4,
// Task G3-4): "each list, its schedule, last sync, item counts, and the
// Trakt device-code flow when authorization is pending". The page is
// read-only -- the spec fields an operator would edit (enabled, sync level,
// refresh interval) live in the Settings page's editable set once that
// grows to cover import lists, not here -- so this type carries only what
// the page displays.
type ImportListEntry struct {
	// Ref identifies the ImportList.
	Ref Ref

	// Kinds is spec.kinds: the catalog kinds this list may add.
	Kinds []string

	// Enabled is spec.enabled, defaulting to true for a nil pointer -- every
	// ImportList's CRD default is enabled=true, so a hand-built fixture with
	// the field left nil renders the same as the CRD default.
	Enabled bool

	// SourceType names which of ImportListSpec's one-of source fields is set
	// (trakt, plex, tmdb, mdblist, stevenLu, imdbCSV, custom or arr), or ""
	// for a hand-built fixture that sets none of them -- the CRD's own
	// XValidation rule keeps a real object from ever reaching that state.
	SourceType string

	// SyncLevel is spec.syncLevel: what happens to items that fell off the
	// list.
	SyncLevel string

	// LastSyncAt is status.lastSyncAt, nil until the first sync completes.
	LastSyncAt *time.Time

	// NextSyncAt is status.nextSyncAt, nil until the list is scheduled.
	NextSyncAt *time.Time

	// ItemCount, AddedCount, ExcludedCount and RemovedCount mirror
	// ImportListStatus's own fields: how many entries the last sync saw,
	// added, excluded and removed.
	ItemCount     int32
	AddedCount    int32
	ExcludedCount int32
	RemovedCount  int32

	// Auth mirrors status.auth: the in-flight device-code authorization flow
	// (Trakt, Plex), nil when none is pending. AuthView is this package's own
	// copy of the fields the page shows -- the user code, the verification
	// URL and when the code expires -- so the page never has to reach past
	// this projection into catalogv1.DeviceAuth itself.
	Auth *AuthView

	// LastError is status.lastError: the most recent sync failure, if any.
	LastError string
}

// AuthView is the device-code flow fields the Import Lists page shows while
// authorization is pending (§A3.4: "the Trakt device-code flow when
// authorization is pending").
type AuthView struct {
	// State is status.auth.state (none, pending, authorized, expired).
	State string

	// UserCode is the code the user types at VerificationURL.
	UserCode string

	// VerificationURL is where the user goes to approve the flow.
	VerificationURL string

	// ExpiresAt is when UserCode stops being accepted.
	ExpiresAt *time.Time
}

// importListsOf is every import list the mirror holds, in namespace ns,
// by name.
func importListsOf(m *mirror.Mirror, ns string) []ImportListEntry {
	lists := mirror.All[*pb.ImportList](m, mirror.ImportLists)
	out := make([]ImportListEntry, 0, len(lists))
	for _, l := range lists {
		out = append(out, describeImportList(ns, l))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Ref.Name < out[j].Ref.Name })
	return out
}

func describeImportList(ns string, l *pb.ImportList) ImportListEntry {
	st := l.GetState()
	entry := ImportListEntry{
		Ref:           Ref{Namespace: ns, Name: l.GetId()},
		Kinds:         l.GetKinds(),
		Enabled:       l.Enabled == nil || l.GetEnabled(),
		SourceType:    importListSourceType(l),
		SyncLevel:     lowerWord(l.GetSyncLevel()),
		LastSyncAt:    timeOf(st.GetLastSyncAt()),
		NextSyncAt:    timeOf(st.GetNextSyncAt()),
		ItemCount:     st.GetItemCount(),
		AddedCount:    st.GetAddedCount(),
		ExcludedCount: st.GetExcludedCount(),
		RemovedCount:  st.GetRemovedCount(),
		LastError:     st.GetLastError(),
	}
	if a := st.GetAuth(); a != nil {
		entry.Auth = &AuthView{
			State:           strings.ToLower(Word(a.GetState())),
			UserCode:        a.GetUserCode(),
			VerificationURL: a.GetVerificationUrl(),
			ExpiresAt:       timeOf(a.GetExpiresAt()),
		}
	}
	return entry
}

// timeOf is t's time, nil for none.
func timeOf(t *timestamppb.Timestamp) *time.Time {
	if t == nil {
		return nil
	}
	at := t.AsTime()
	return &at
}

// importListSourceType is the word of the provider a list reads.
func importListSourceType(l *pb.ImportList) string {
	switch {
	case l.GetTrakt() != nil:
		return "trakt"
	case l.GetPlex() != nil:
		return "plex"
	case l.GetTmdb() != nil:
		return "tmdb"
	case l.GetMdblist() != nil:
		return "mdblist"
	case l.GetStevenLu() != nil:
		return "stevenLu"
	case l.GetImdbCsv() != nil:
		return "imdbCSV"
	case l.GetCustom() != nil:
		return "custom"
	case l.GetArr() != nil:
		return "arr"
	default:
		return ""
	}
}
