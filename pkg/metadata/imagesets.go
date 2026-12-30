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

package metadata

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// ImageSetQuery names an item to an image-set provider: a movie or series
// by its TMDB id, a series alternatively by its TheTVDB id (the provider
// maps it), with what the series has so the provider can judge a set's
// completeness.
type ImageSetQuery struct {
	Kind   commonv1.MediaKind
	TMDBID string
	TVDBID string
	// Seasons are the series' season numbers, specials left out.
	Seasons []int32
	// Episodes is, by season, how many episodes the series has.
	Episodes map[int32]int32
	// SetID, when set, names the set to anchor on instead of choosing one;
	// the item's other sets still fill what it lacks.
	SetID string
}

// Image scopes: what an ImageSetImage is an image of.
const (
	ImageScopeItem    = ""        // the item's own poster, background or logo
	ImageScopeSeason  = "season"  // a season's poster, specials (0) included
	ImageScopeEpisode = "episode" // an episode's thumbnail
)

// ImageSetImage is one image of an item's composed sets: the item's own,
// a season's (Season) or an episode's (Season and Episode), by Scope --
// a specials poster is season 0's, never the item's.
type ImageSetImage struct {
	// Type is the catalog image type: poster, fanart, logo or screenshot.
	Type    string
	Scope   string
	Season  int32
	Episode int32
	URL     string
	// SetID is the set the image came from.
	SetID string
}

// ImageSetSource is a set an item's images came from.
type ImageSetSource struct {
	SetID   string
	Title   string
	Creator string
	// Kind is what the set was made for: show, movie or collection.
	Kind   string
	URL    string
	Images int
}

// ImageSet is a provider's images for an item, composed from its sets
// (the design's "Composed sets"): SetID, Title, Creator and URL name the
// anchor, the set the look is built around, and Sets every set that
// supplied an image, the anchor first.
type ImageSet struct {
	Provider  string
	SetID     string
	Title     string
	Creator   string
	URL       string
	UpdatedAt time.Time
	// Reason says why the anchor was chosen and what filled the rest, for
	// the log.
	Reason string
	Images []ImageSetImage
	Sets   []ImageSetSource
}

// MediUXSetURL is a set's page on MediUX, https://mediux.io/sets/<id>, the
// same path for a show, movie or collection set (AURA's SetPageURL, read
// 2026-12-30). It lives here, not in the mediux client, so the ui can build
// an item page's link from the set id without linking the client
// (test/guards' R6: cmd/ui links no provider client). The page has moved
// twice: AURA's https://mediux.io/<kind>-set/<id> until 2026-11-04, then
// https://mediux.pro/sets/<id>, which since MediUX's move to mediux.io
// redirects to the site's front page (checked 2026-12-30). So a reader
// builds the link from the id rather than trusting a stored one.
func MediUXSetURL(id string) string {
	return "https://mediux.io/sets/" + id
}

// MediUXImageHost is the host MediUX serves every image from since its
// move to mediux.io (docs.mediux.io/api/guides/image-urls, read
// 2026-12-30): images.mediux.io, which the provider's chosen sets linked,
// no longer resolves, and api.mediux.pro, which the YAML export linked,
// answers 502.
const MediUXImageHost = "img.mediux.io"

// mediuxAsset is the path an asset had on the two hosts MediUX retired,
// /assets/<id>, the id a UUID that the move kept.
var mediuxAsset = regexp.MustCompile(`^/assets/([0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12})/?$`)

// MediUXAssetURL is where the MediUX image raw names is served now, and
// whether raw named one at an address that is not: a link to
// images.mediux.io/assets/<id> or api.mediux.pro/assets/<id>, whatever its
// query, or that path on the new host (what changing only the host name
// gives, which the new host refuses), is the asset's JPG copy,
// https://img.mediux.io/assets/jpg/<id>.jpg. Any other URL is returned as
// it was, with false.
//
// The JPG copy is the one rendition whose address needs nothing but the id:
// an original's has its file extension, which only the API tells
// (https://img.mediux.io/assets/original/<id>.<extension>). It is what the
// old links' key=jpg asked for; a link that asked for the original gets the
// copy too, which is what MediUX's own YAML export links now.
//
// Links are not rewritten where they are stored: every reader that fetches
// one (the artwork fetcher, the ui's image proxy) asks this first, so a
// link kept in a spec, a status or a URL Plex stored keeps working.
func MediUXAssetURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return raw, false
	}
	switch strings.ToLower(u.Hostname()) {
	case "images.mediux.io", "api.mediux.pro", MediUXImageHost:
	default:
		return raw, false
	}
	m := mediuxAsset.FindStringSubmatch(u.Path)
	if m == nil {
		return raw, false
	}
	return "https://" + MediUXImageHost + "/assets/jpg/" + strings.ToLower(m[1]) + ".jpg", true
}

// ImageSetProvider composes an item's images from its image sets
// (MediUX). It returns ErrNotFound when it has no set for the item.
type ImageSetProvider interface {
	Provider
	ImageSet(ctx context.Context, q ImageSetQuery) (*ImageSet, error)
}
