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

package importlist

import "errors"

// TraktListType is the kind of Trakt list being followed.
type TraktListType string

// Trakt list types.
const (
	TraktListTypeWatchlist  TraktListType = "watchlist"
	TraktListTypeList       TraktListType = "list"
	TraktListTypeCollection TraktListType = "collection"
	TraktListTypePopular    TraktListType = "popular"
	TraktListTypeTrending   TraktListType = "trending"
)

// TraktConfig configures a pkg/importlist/trakt.List.
type TraktConfig struct {
	ListType TraktListType
	Username string

	// ListSlug matches api/catalog/v1alpha1.TraktList.ListSlug.
	ListSlug string
	Limit    int32
}

// PlexConfig configures a pkg/importlist/plex list: the CRD's PlexWatchlist.
// Credentials come from the ImportList's secretRef.
type PlexConfig struct {
	// Managed follows the watchlists of the managed members of the token's
	// Plex Home (pkg/importlist/plex.Home), not the token's own
	// (plex.Watchlist).
	Managed bool
	// Members names the managed members followed, by the Home's name for
	// each, matched without regard to case; empty is every one.
	Members []string
	// PINs are the profile PINs of the members behind one, by the Home's
	// name for each (plex.ParsePINs reads them from the list's Secret). A
	// member behind a PIN that has none here stops the fetch.
	PINs map[string]string
}

// TmdbConfig configures a pkg/importlist/tmdb.List.
type TmdbConfig struct {
	ListID   *string
	Discover map[string]string
}

// MdblistConfig configures a pkg/importlist/mdblist.List.
type MdblistConfig struct {
	URL string
}

// StevenLuConfig configures a pkg/importlist/stevenlu.List. It has no
// settings of its own.
type StevenLuConfig struct{}

// ImdbCSVConfig configures a pkg/importlist/imdbcsv.List. URL is fetched
// directly by this package; the ImportList controller resolves the CRD's
// ConfigMapRef to a URL (or serves it locally) before constructing this
// config.
type ImdbCSVConfig struct {
	URL string
}

// CustomListFormat is the wire format a custom list is served in.
type CustomListFormat string

// Custom list formats.
const (
	CustomListFormatJSON CustomListFormat = "json"
	CustomListFormatRSS  CustomListFormat = "rss"
)

// CustomConfig configures a pkg/importlist/custom.List.
type CustomConfig struct {
	URL    string
	Format CustomListFormat
}

// LetterboxdConfig configures a pkg/importlist/letterboxd.List.
type LetterboxdConfig struct {
	// URL is the list's or watchlist's address on letterboxd.com.
	URL string
}

// ArrKind is the *arr flavour an ArrConfig points at.
type ArrKind string

// Arr kinds.
const (
	ArrKindRadarr   ArrKind = "radarr"
	ArrKindSonarr   ArrKind = "sonarr"
	ArrKindLidarr   ArrKind = "lidarr"
	ArrKindReadarr  ArrKind = "readarr"
	ArrKindClustarr ArrKind = "clustarr"
)

// ArrConfig configures a pkg/importlist/arr.List.
type ArrConfig struct {
	BaseURL string
	Kind    ArrKind
}

// LLMConfig configures a pkg/importlist/llm.List: the CRD's LLMList, with
// the model the agent resolved for it.
type LLMConfig struct {
	Prompt string
	// Users are the plex.tv usernames whose history the model is shown;
	// empty is the server owner's.
	Users         []string
	Freeform      bool
	IgnoreHistory bool
	// Limit is how many titles of a kind it adds.
	Limit int
	// URL and Model name who answers: the list's own or the agent's
	// defaults.
	URL, Model string
}

// RecommendedConfig configures a pkg/importlist/recommended.List: the CRD's
// RecommendedList.
type RecommendedConfig struct {
	// User is the person's name (recommend.PersonName), matched without
	// regard to case.
	User string
	// MinScore is the lowest steadied score a title is added at, in tenths
	// of a point; 0 is 80.
	MinScore int
}

// Config is a plain-Go mirror of api/catalog/v1alpha1.ImportListSpec's
// provider union. Exactly one field must be set; Validate enforces that,
// mirroring the CRD's XValidation CEL rule.
//
// One Config produces one ImportList per Kind in the CRD's spec.kinds; a
// list that declares kinds:[movie,series] becomes two ImportList instances
// (e.g. two trakt.List values, one per Kind), because Trakt, Plex, MDBList
// and IMDb CSV each expose separate movie and show endpoints or filters.
// Wiring a Config to a concrete provider constructor (reading
// SecretRef/ConfigMapRef) is the import ImportList controller's job
// (Phase G/M6), not this package's — this package has no Kubernetes
// dependency.
type Config struct {
	Trakt       *TraktConfig
	Plex        *PlexConfig
	Tmdb        *TmdbConfig
	Mdblist     *MdblistConfig
	StevenLu    *StevenLuConfig
	ImdbCSV     *ImdbCSVConfig
	Custom      *CustomConfig
	Arr         *ArrConfig
	Letterboxd  *LetterboxdConfig
	LLM         *LLMConfig
	Recommended *RecommendedConfig
}

// ErrConfigExactlyOne is returned by Config.Validate when zero or more than
// one provider field is set.
var ErrConfigExactlyOne = errors.New("importlist: exactly one provider must be set")

// Validate checks that exactly one provider field is set.
func (c Config) Validate() error {
	n := 0
	for _, set := range []bool{
		c.Trakt != nil, c.Plex != nil, c.Tmdb != nil, c.Mdblist != nil,
		c.StevenLu != nil, c.ImdbCSV != nil, c.Custom != nil, c.Arr != nil,
		c.Letterboxd != nil, c.LLM != nil, c.Recommended != nil,
	} {
		if set {
			n++
		}
	}
	if n != 1 {
		return ErrConfigExactlyOne
	}
	return nil
}
