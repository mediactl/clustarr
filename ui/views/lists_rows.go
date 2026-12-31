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

package views

import (
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/importlist/watch"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// The Unmatched and Import Lists pages' rows (the stateless ui design,
// 2026-12-03, phase 2): each is one message of the data service mapped to
// what a row shows.

// UnmatchedEntry is one row on the Unmatched page (amendment §A3.4): one
// file from one LibraryScan's status.unmatched list (A1.5's never-guess
// output), plus enough of the scan's own identity for the row to be useful
// without a second lookup: a file's manual-assign form (Task G3-4) needs no
// more, and a folder's Add buttons (the 2026-11-10 non-video libraries
// design's D20) read Folder, Tab and Kind.
type UnmatchedEntry struct {
	// ScanRef names the LibraryScan this file was reported by.
	ScanRef cards.Ref

	// RootFolder is the scan's spec.rootFolderRef: which RootFolder was
	// being walked when this file turned up unattributable.
	RootFolder string

	// Path is the file path relative to the root folder.
	Path string

	// Reason explains why the scanner could not attribute the file.
	Reason string

	// Candidates lists catalog items the scanner considered but could not
	// confidently match to; for a Folder entry, the provider's hits, each
	// "Name (disambiguation) [id]" (ParseFolderCandidate).
	Candidates []string

	// Folder marks an entry that is a folder the scan could not identify
	// as an Artist, Author or Audiobook (the 2026-11-10 non-video
	// libraries design's D16): Path is the folder, relative to the root.
	Folder bool

	// Tab and Kind are, for a Folder entry, the library tab whose Add New
	// the folder is added through and the kind it is added as
	// (FolderKind of its root folder's kind). Both are empty
	// for a file entry, and for a folder whose root holds another kind.
	Tab  cards.Tab
	Kind mediakind.Kind

	// SeenAt is when the scanner last observed this file.
	SeenAt time.Time
}

// UnmatchedEntryOf is an unmatched message as a row.
func UnmatchedEntryOf(ns string, m *pb.UnmatchedEntry) UnmatchedEntry {
	u := m.GetFile()
	e := UnmatchedEntry{
		ScanRef:    cards.Ref{Namespace: ns, Name: m.GetScan()},
		RootFolder: m.GetRootFolder(),
		Path:       u.GetPath(),
		Reason:     u.GetReason(),
		Candidates: u.GetCandidates(),
		Folder:     u.GetFolder(),
	}
	if t := u.GetSeenAt(); t != nil {
		e.SeenAt = t.AsTime()
	}
	if u.GetFolder() {
		e.Kind, e.Tab = FolderKind(m.GetRootKind())
	}
	return e
}

// ImportListEntry is one row on the Import Lists page (amendment §A3.4,
// Task G3-4): "each list, its schedule, last sync, item counts, and the
// Trakt device-code flow when authorization is pending". The page is
// read-only, so this type carries only what the page displays.
type ImportListEntry struct {
	// Ref identifies the ImportList.
	Ref cards.Ref

	// Kinds is spec.kinds: the catalog kinds this list may add.
	Kinds []string

	// Enabled is spec.enabled, true when unset (the CRD's default).
	Enabled bool

	// SourceType names which of the spec's one-of source fields is set
	// (trakt, plex, tmdb, mdblist, stevenLu, imdbCSV, custom, arr,
	// letterboxd or llm), or "" when none is.
	SourceType string

	// SyncLevel is spec.syncLevel: what happens to items that fell off the
	// list.
	SyncLevel string

	// LastSyncAt is status.lastSyncAt, nil until the first sync completes.
	LastSyncAt *time.Time

	// NextSyncAt is status.nextSyncAt, nil until the list is scheduled.
	// The whole list is synced then, changed or not.
	NextSyncAt *time.Time

	// CheckedEvery is how often the import agent asks the list's source
	// whether it changed, syncing it when it did; 0 for a list that is off
	// or that only NextSyncAt polls.
	CheckedEvery time.Duration

	// ItemCount, AddedCount, ExcludedCount and RemovedCount are how many
	// entries the last sync saw, added, excluded and removed.
	ItemCount     int32
	AddedCount    int32
	ExcludedCount int32
	RemovedCount  int32

	// Auth is the in-flight device-code authorization flow (Trakt, Plex),
	// nil when none is pending.
	Auth *AuthView

	// LastError is status.lastError: the most recent sync failure, if any.
	LastError string
}

// AuthView is the device-code flow fields the Import Lists page shows while
// authorization is pending (§A3.4).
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

// ImportListEntryOf is an import list message as a row.
func ImportListEntryOf(ns string, l *pb.ImportList) ImportListEntry {
	st := l.GetState()
	entry := ImportListEntry{
		Ref:           cards.Ref{Namespace: ns, Name: l.GetId()},
		Kinds:         l.GetKinds(),
		Enabled:       l.Enabled == nil || l.GetEnabled(),
		SourceType:    importListSourceType(l),
		SyncLevel:     lowerFirst(cards.Word(l.GetSyncLevel())),
		LastSyncAt:    timeOf(st.GetLastSyncAt()),
		NextSyncAt:    timeOf(st.GetNextSyncAt()),
		ItemCount:     st.GetItemCount(),
		AddedCount:    st.GetAddedCount(),
		ExcludedCount: st.GetExcludedCount(),
		RemovedCount:  st.GetRemovedCount(),
		LastError:     st.GetLastError(),
	}
	if entry.Enabled {
		asked := l.GetRefreshInterval().AsDuration()
		switch {
		case l.GetPlex() != nil:
			entry.CheckedEvery = watch.PlexInterval(asked)
		case l.GetCustom() != nil:
			entry.CheckedEvery = watch.CustomInterval(l.GetCustom().GetUrl(), asked)
		}
	}
	if a := st.GetAuth(); a != nil {
		entry.Auth = &AuthView{
			State:           strings.ToLower(cards.Word(a.GetState())),
			UserCode:        a.GetUserCode(),
			VerificationURL: a.GetVerificationUrl(),
			ExpiresAt:       timeOf(a.GetExpiresAt()),
		}
	}
	return entry
}

func lowerFirst(w string) string {
	if w == "" {
		return ""
	}
	return strings.ToLower(w[:1]) + w[1:]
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
	case l.GetLetterboxd() != nil:
		return "letterboxd"
	case l.GetLlm() != nil:
		return "llm"
	case l.GetRecommended() != nil:
		return "recommended"
	default:
		return ""
	}
}
