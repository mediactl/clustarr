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

package plexpush

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
)

// ConfigPath is the route a Plex server's declaration is put to
// (ADR-0032): PUT, the whole declaration; ?dryRun=true answers its plan.
const ConfigPath = "/api/v1/config"

// Preference is one of Plex's settings by its own id, as the receiver
// writes it. Plex's ids are case sensitive.
type Preference struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Provider is a metadata provider to register with Plex, by its root's
// address.
type Provider struct {
	URI string `json:"uri"`
}

// The library types the declaration spells: Plex's own.
const (
	LibraryMovie  = "movie"
	LibraryShow   = "show"
	LibraryArtist = "artist"
)

// Library is one Plex library as the receiver provisions it.
type Library struct {
	Name        string   `json:"name"`
	FormerNames []string `json:"formerNames,omitempty"`
	// Type is movie, show or artist.
	Type string `json:"type"`
	// Provider is the agent's identifier: a provider's, or one of Plex's
	// own (tv.plex.agents.*) for a native library.
	Provider string `json:"provider"`
	Language string `json:"language"`
	// Locations are the library's folders as the sender names them; the
	// receiver maps each to its own mount and refuses one it cannot.
	Locations   []string     `json:"locations"`
	SwitchAgent bool         `json:"switchAgent,omitempty"`
	Native      bool         `json:"native,omitempty"`
	Preferences []Preference `json:"preferences,omitempty"`
}

// Declaration is everything the sender declares of a Plex server: what it
// leaves out it no longer declares. Release hands the server back to its
// own configuration, and carries nothing else.
type Declaration struct {
	// Hash is the declaration's, set by PutConfig: a receiver answers one
	// it already applied from its last result.
	Hash        string       `json:"hash"`
	Release     bool         `json:"release,omitempty"`
	Preferences []Preference `json:"preferences"`
	Providers   []Provider   `json:"providers"`
	Libraries   []Library    `json:"libraries"`
}

// Sum is the declaration's hash: of its JSON without the hash.
func (d Declaration) Sum() string {
	d.Hash = ""
	b, _ := json.Marshal(d)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// The states of a provider in the answer.
const (
	ProviderRegistered = "registered"
	ProviderRefused    = "refused"
)

// ProviderResult is what became of a declared provider.
type ProviderResult struct {
	URI        string `json:"uri"`
	Identifier string `json:"identifier,omitempty"`
	State      string `json:"state"`
	Message    string `json:"message,omitempty"`
}

// LibraryResult is a declared library as Plex holds it after the apply.
type LibraryResult struct {
	Name       string `json:"name"`
	SectionKey string `json:"sectionKey,omitempty"`
	Agent      string `json:"agent,omitempty"`
	// Locations are the section's folders as Plex sees them.
	Locations []string `json:"locations,omitempty"`
	// Drifted is a section on another agent, left there.
	Drifted bool `json:"drifted,omitempty"`
	// Error is why the library was not applied.
	Error string `json:"error,omitempty"`
}

// The receiver's sources: what it applies.
const (
	SourceDeclared = "declared"
	SourceValues   = "values"
)

// ConfigResult is the receiver's answer to a declaration.
type ConfigResult struct {
	DryRun bool   `json:"dryRun,omitempty"`
	Source string `json:"source"`
	Hash   string `json:"hash,omitempty"`
	// Leader is the pod that applied it.
	Leader    string           `json:"leader,omitempty"`
	Providers []ProviderResult `json:"providers,omitempty"`
	Libraries []LibraryResult  `json:"libraries,omitempty"`
	// Undeclared are Plex's sections no library declares: kept.
	Undeclared []string `json:"undeclared,omitempty"`
	// Plan is what a dry run would change, one line each.
	Plan []string `json:"plan,omitempty"`
}

// PutConfig puts the declaration, its hash set, and answers what the
// receiver did, or on a dry run (dryRun, or a dry-run client) what it
// would do.
func (c *Client) PutConfig(ctx context.Context, d Declaration, dryRun bool) (ConfigResult, error) {
	var out ConfigResult
	if d.Preferences == nil {
		d.Preferences = []Preference{}
	}
	if d.Providers == nil {
		d.Providers = []Provider{}
	}
	if d.Libraries == nil {
		d.Libraries = []Library{}
	}
	d.Hash = d.Sum()
	dry := dryRun || c.DryRun
	p := ConfigPath
	if dry {
		p += "?dryRun=true"
	}
	if err := c.doAt(ctx, "plexpush.PutConfig", http.MethodPut, p, d, &out); err != nil {
		return out, err
	}
	if dry && !out.DryRun {
		return out, ErrNotDryRun
	}
	return out, nil
}
