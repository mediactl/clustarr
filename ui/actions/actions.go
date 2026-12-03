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

package actions

import (
	"errors"
	"slices"

	"github.com/mediactl/clustarr/pkg/mediakind"
)

// LabelOrigin marks an object made for a caller of the data service, and
// OriginUI is its value for the ui: the manager labels what it makes for
// the ui so (ADR-0028), and a Secret the ui did not make is one it will
// not write into. TestTheOriginLabelIsTheManagers pins both to the API's.
const (
	LabelOrigin = "clustarr.io/origin"
	OriginUI    = "ui"
)

// Sentinel errors. A handler maps [ErrInvalid] to 400 and [ErrNoWriter] to
// 503; the data service's other refusals are data.go's.
var (
	// ErrInvalid is returned for a request the data service, or the action
	// before it, refuses as malformed.
	ErrInvalid = errors.New("actions: invalid request")

	// ErrNoWriter is returned by an [Actions] with no data service of the
	// action's kind, or whose data service is away: a ui with none renders
	// its pages and refuses its actions.
	ErrNoWriter = errors.New("actions: no data service configured")
)

// MediaKinds returns, sorted, every kind of item an action names.
func MediaKinds() []mediakind.Kind {
	kinds := []mediakind.Kind{
		mediakind.Movie, mediakind.Series, mediakind.Episode, mediakind.Artist, mediakind.Album,
		mediakind.Author, mediakind.Book, mediakind.Audiobook, mediakind.Comic, mediakind.Issue,
	}
	slices.Sort(kinds)
	return kinds
}

// Actions is how the rest of ui/ reaches this package: every action as a
// method, each one call of the manager's data service (ADR-0028), whose
// clients it holds unexported. The ui writes nothing else: it holds no
// client of the cluster or of the database.
//
// A nil *Actions, or one with no service of an action's kind, is valid and
// returns [ErrNoWriter] from that action.
type Actions struct {
	data Data
	// formerLibraries are the Plex libraries' former titles, lowercased,
	// each to the title it became ([Actions.WithFormerLibraries]).
	formerLibraries map[string]string
}

// New returns the [Actions] over the data service's clients d; cmd/ui
// (internal/cli/ui) builds d from its connection (DataOf), tests from a
// served data service.
func New(d Data) *Actions {
	return &Actions{data: d}
}
