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

package recommend

import (
	"strconv"
	"strings"
	"time"
)

// RowKind is which of a person's rows a row is (the recommender design,
// 2026-12-16, §5).
type RowKind string

const (
	// RowTop is Top picks, the declared collection itself.
	RowTop RowKind = "top"
	// RowNext is Up next (§5.6).
	RowNext RowKind = "next"
	// RowSeed is "Because you liked X", one seed's panel (§5.7).
	RowSeed RowKind = "seed"
	// RowPool is a pool's own panel, "More like ..." (§5.7).
	RowPool RowKind = "pool"
	// RowFar is Something different, the complements (§5.8).
	RowFar RowKind = "far"
)

// Row is one of a family's rows beside Top picks: what the recommend agent
// answers and the manager's keeper makes a PlexCollection of.
type Row struct {
	Kind RowKind `json:"kind"`
	// Key names the row within its family and stays the same while the row
	// lasts: "next", "far", "seed-m603", "pool-p3". The keeper names the
	// row's collection by it.
	Key string `json:"key"`
	// Title is what Plex shows: "Up next", "Because you liked Uncut Gems".
	Title string `json:"title"`
	// Summary is the collection's summary; a pool's panel lists its seeds.
	Summary string `json:"summary,omitempty"`
	// Seed is a seed panel's seed and Pool the pool a panel reads, both
	// TitleID and pool id.
	Seed string `json:"seed,omitempty"`
	Pool string `json:"pool,omitempty"`
	// Picks are the row's titles in order.
	Picks []Pick `json:"picks"`
}

// MinRowPicks is the fewest titles a row is shown with (§5.10).
const MinRowPicks = 4

// MaxRows is the most rows a declared collection may ask for (§5.10).
const MaxRows = 10

// RowLabelPrefix starts every label RowLabel makes. Compare it without
// regard to case: a label made before 2026-12-16 began "clustarr-rec-".
const RowLabelPrefix = "Clustarr-rec-"

// RowLabel is the Plex label every row of account's carries, which every
// other person's share excludes (§5.10). It is written as Plex keeps a
// label, its first letter a capital (talos, 2026-12-16: "clustarr-rec-N"
// was put on a collection and Plex held "Clustarr-rec-N"), so the
// collection's label and a share's label! are one string, whatever Plex
// makes of case when it compares them.
func RowLabel(account int64) string {
	return RowLabelPrefix + strconv.FormatInt(account, 10)
}

// IsRowLabel is whether label is one RowLabel made, of any account.
func IsRowLabel(label string) bool {
	return len(label) > len(RowLabelPrefix) && strings.EqualFold(label[:len(RowLabelPrefix)], RowLabelPrefix)
}

// PersonName is the name a recommended collection names a person by
// (spec.recommended.users): their plex.tv username, or, for a member of the
// owner's Plex Home that has none -- a managed member -- the name the Home
// gives them. Names are compared without regard to case.
func PersonName(username, title string, home bool) string {
	if username == "" && home {
		return strings.TrimSpace(title)
	}
	return username
}

// Declared is one recommended PlexCollection as the recommend agent needs
// it. The manager reads the resource and names the people; an agent can do
// neither.
type Declared struct {
	// UID keys the collection's answer in clustarr-recommend; Namespace
	// and Name name it in logs.
	UID       string `json:"uid"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Section is the Plex library the collection is in (spec.library) and
	// Kind what it holds (spec.itemType).
	Section string `json:"section"`
	Kind    Kind   `json:"kind"`
	// Limit is the most titles on a row; Rows how many rows the person
	// gets, 1 being Top picks alone.
	Limit int `json:"limit"`
	Rows  int `json:"rows"`
	// Prompt is the owner's steer for the collection; URL and Model its
	// model, empty for the agent's.
	Prompt string `json:"prompt,omitempty"`
	URL    string `json:"url,omitempty"`
	Model  string `json:"model,omitempty"`
	// Accounts are the people it is for, plex.tv account ids, resolved
	// from spec.recommended.users.
	Accounts []int64 `json:"accounts"`
}

// Prompted says the collection carries a person's words about what it is for.
// The list task knows nothing of them, so the model's turn chooses and orders
// such a collection's titles (the recommendation engine design, section 7).
func (d Declared) Prompted() bool { return strings.TrimSpace(d.Prompt) != "" }

// The kinds of turn (§7.4).
const (
	TurnUpdate  = "update"
	TurnRebuild = "rebuild"
)

// Turn is one person's turn with the model: the manager's task to the
// recommend agent (§7.3, §8).
type Turn struct {
	Account int64 `json:"account"`
	// Kind is TurnUpdate or TurnRebuild.
	Kind string `json:"kind"`
	// Collections are the recommended collections that name the person.
	Collections []Declared `json:"collections"`
	// Reasons are what made the person due, oldest first, each a line for
	// the journal: "finished m603", "rated s1396 8", "weekly".
	Reasons []string `json:"reasons,omitempty"`
	// Packet makes the turn the packet ask alone (the recommendation engine
	// design, section 8), for the collections a person's lists may order: the
	// manager's due pass publishes it after a settle.
	Packet bool `json:"packet,omitempty"`
	// Settled is when the settle a packet's turn follows went out: the turn
	// waits for a list no older.
	Settled time.Time `json:"settled,omitzero"`
}

// Settle is one person's pools, Up next and panels formed again with no
// model (§5.9, §8).
type Settle struct {
	Account     int64      `json:"account"`
	Collections []Declared `json:"collections"`
}
